// Package floor owns areas, dining tables and their QR codes, table state, seat requests,
// table sessions, guest device membership and PINs.
package floor

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/audit"
	"github.com/aswineetripathy/cronphi/internal/events"
	"github.com/aswineetripathy/cronphi/internal/platform/crypto"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
)

// QRCodeLength is the random table code length (C-01): 62^8 ≈ 2·10^14 codes, not guessable.
const QRCodeLength = 8

type Service struct {
	db        *db.DB
	baseURL   string
	sealer    *crypto.Sealer // session PINs at rest (AES-GCM)
	lookupKey []byte         // HMAC key for PIN uniqueness lookups
	// GamesConfigured: a game server is set up (GAME_TICKET_KEY), so PLAY GAME can be offered.
	GamesConfigured bool
}

func NewService(d *db.DB, publicBaseURL string, sealer *crypto.Sealer, lookupKey []byte) *Service {
	return &Service{db: d, baseURL: publicBaseURL, sealer: sealer, lookupKey: lookupKey}
}

// ---------------------------------------------------------------- views & inputs

type Area struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	Sort int32     `json:"sort"`
}

type Table struct {
	ID          uuid.UUID       `json:"id"`
	Number      string          `json:"number"`
	AreaID      uuid.UUID       `json:"area_id"`
	AreaName    string          `json:"area_name,omitempty"`
	Capacity    int32           `json:"capacity"`
	QRCode      string          `json:"qr_code"`
	QRURL       string          `json:"qr_url"`
	State       string          `json:"state"`
	Version     int32           `json:"version"`
	Reservation json.RawMessage `json:"reservation"`
}

type AreaInput struct {
	Name string `json:"name" validate:"required,max=60"`
	Sort int32  `json:"sort"`
}

type AreaPatch struct {
	Name httpx.Opt[string] `json:"name"`
	Sort httpx.Opt[int32]  `json:"sort"`
}

type TableInput struct {
	Number   string    `json:"number" validate:"required,max=16"`
	AreaID   uuid.UUID `json:"area_id" validate:"required"`
	Capacity int32     `json:"capacity" validate:"min=1,max=50"`
}

type TablePatch struct {
	Number   httpx.Opt[string]    `json:"number"`
	AreaID   httpx.Opt[uuid.UUID] `json:"area_id"`
	Capacity httpx.Opt[int32]     `json:"capacity"`
}

var tableNumberRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 -]{0,15}$`)

func validateTable(in *TableInput) error {
	in.Number = strings.TrimSpace(in.Number)
	if err := httpx.Validate(in); err != nil {
		return err
	}
	if !tableNumberRe.MatchString(in.Number) {
		return httpx.FieldError("number", "may contain only letters, digits, spaces and dashes")
	}
	return nil
}

func areaView(a dbgen.Area) Area { return Area{ID: a.ID, Name: a.Name, Sort: a.Sort} }

func (s *Service) tableView(t dbgen.DiningTable, areaName, domain string) Table {
	res := t.Reservation
	if len(res) == 0 {
		res = json.RawMessage("null")
	}
	return Table{
		ID: t.ID, Number: t.Number, AreaID: t.AreaID, AreaName: areaName, Capacity: t.Capacity,
		QRCode: t.QrCode, QRURL: s.QRURL(domain, t.QrCode), State: t.State, Version: t.Version, Reservation: res,
	}
}

// QRURL is the link encoded in a table's QR code: https://<outlet-domain>/t/<table_code> (C-01).
// It carries only the random table code, never a session id or PIN.
func (s *Service) QRURL(outletDomain, code string) string {
	if outletDomain != "" {
		return "https://" + outletDomain + "/t/" + code
	}
	return s.baseURL + "/t/" + code
}

func outletDomain(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID) (dbgen.Outlet, string, error) {
	o, err := q.GetOutlet(ctx, outletID)
	if err != nil {
		return o, "", err
	}
	d := ""
	if o.Domain != nil {
		d = *o.Domain
	}
	return o, d, nil
}

func notFound(what string, err error) error {
	if db.IsNotFound(err) {
		return httpx.NotFound(what)
	}
	return err
}

// Admin floor edits are announced to staff so open floor views refresh.
func emitFloorUpdated(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID, entity string, id uuid.UUID, action string) error {
	return events.Emit(ctx, q, outletID, "floor.updated",
		map[string]any{"entity": entity, "id": id, "action": action}, events.StaffTopic(outletID))
}

// ---------------------------------------------------------------- areas

func (s *Service) ListAreas(ctx context.Context, outletID uuid.UUID) ([]Area, error) {
	rows, err := s.db.Q().ListAreas(ctx, outletID)
	if err != nil {
		return nil, err
	}
	out := make([]Area, len(rows))
	for i, r := range rows {
		out[i] = areaView(r)
	}
	return out, nil
}

func (s *Service) CreateArea(ctx context.Context, outletID uuid.UUID, in AreaInput) (Area, error) {
	var out dbgen.Area
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		var err error
		out, err = q.CreateArea(ctx, dbgen.CreateAreaParams{OutletID: outletID, Name: in.Name, Sort: in.Sort})
		if db.IsUniqueViolation(err) {
			return httpx.Conflict("name_taken", "An area with this name already exists")
		}
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "area.created", Entity: "area", EntityID: out.ID, After: areaView(out)}); err != nil {
			return err
		}
		return emitFloorUpdated(ctx, q, outletID, "area", out.ID, "created")
	})
	return areaView(out), err
}

func (s *Service) UpdateArea(ctx context.Context, outletID, id uuid.UUID, p AreaPatch) (Area, error) {
	var out dbgen.Area
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetArea(ctx, dbgen.GetAreaParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("area", err)
		}
		in := AreaInput{Name: cur.Name, Sort: cur.Sort}
		if err := p.Name.Apply("name", &in.Name); err != nil {
			return err
		}
		if err := p.Sort.Apply("sort", &in.Sort); err != nil {
			return err
		}
		if err := httpx.Validate(&in); err != nil {
			return err
		}
		out, err = q.UpdateArea(ctx, dbgen.UpdateAreaParams{OutletID: outletID, ID: id, Name: in.Name, Sort: in.Sort})
		if db.IsUniqueViolation(err) {
			return httpx.Conflict("name_taken", "An area with this name already exists")
		}
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "area.updated", Entity: "area", EntityID: id, Before: areaView(cur), After: areaView(out)}); err != nil {
			return err
		}
		return emitFloorUpdated(ctx, q, outletID, "area", id, "updated")
	})
	return areaView(out), err
}

func (s *Service) ArchiveArea(ctx context.Context, outletID, id uuid.UUID) error {
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetArea(ctx, dbgen.GetAreaParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("area", err)
		}
		n, err := q.CountTablesInArea(ctx, id)
		if err != nil {
			return err
		}
		if n > 0 {
			return httpx.Conflict("area_not_empty", "Move or delete the tables in this area first").WithDetails(map[string]any{"tables": n})
		}
		if _, err := q.ArchiveArea(ctx, dbgen.ArchiveAreaParams{OutletID: outletID, ID: id}); err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "area.archived", Entity: "area", EntityID: id, Before: areaView(cur)}); err != nil {
			return err
		}
		return emitFloorUpdated(ctx, q, outletID, "area", id, "archived")
	})
}

// ---------------------------------------------------------------- tables

func (s *Service) ListTables(ctx context.Context, outletID uuid.UUID) ([]Table, error) {
	q := s.db.Q()
	_, domain, err := outletDomain(ctx, q, outletID)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListTables(ctx, outletID)
	if err != nil {
		return nil, err
	}
	out := make([]Table, len(rows))
	for i, r := range rows {
		out[i] = s.tableView(dbgen.DiningTable{
			ID: r.ID, OutletID: r.OutletID, Number: r.Number, AreaID: r.AreaID, Capacity: r.Capacity, QrCode: r.QrCode,
			State: r.State, Version: r.Version, Reservation: r.Reservation,
		}, r.AreaName, domain)
	}
	return out, nil
}

func (s *Service) GetTable(ctx context.Context, outletID, id uuid.UUID) (Table, error) {
	q := s.db.Q()
	_, domain, err := outletDomain(ctx, q, outletID)
	if err != nil {
		return Table{}, err
	}
	t, err := q.GetTable(ctx, dbgen.GetTableParams{OutletID: outletID, ID: id})
	if err != nil {
		return Table{}, notFound("table", err)
	}
	a, err := q.GetArea(ctx, dbgen.GetAreaParams{OutletID: outletID, ID: t.AreaID})
	if err != nil {
		return Table{}, err
	}
	return s.tableView(t, a.Name, domain), nil
}

func newQRCode() (string, error) { return crypto.RandomAlnum(QRCodeLength) }

func checkArea(ctx context.Context, q *dbgen.Queries, outletID, areaID uuid.UUID) (dbgen.Area, error) {
	a, err := q.GetArea(ctx, dbgen.GetAreaParams{OutletID: outletID, ID: areaID})
	if db.IsNotFound(err) {
		return a, httpx.Unprocessable("invalid_reference", "Area does not exist").WithDetails(map[string]any{"field": "area_id"})
	}
	return a, err
}

func (s *Service) CreateTable(ctx context.Context, outletID uuid.UUID, in TableInput) (Table, error) {
	if err := validateTable(&in); err != nil {
		return Table{}, err
	}
	var out Table
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		_, domain, err := outletDomain(ctx, q, outletID)
		if err != nil {
			return err
		}
		a, err := checkArea(ctx, q, outletID, in.AreaID)
		if err != nil {
			return err
		}
		code, err := newQRCode()
		if err != nil {
			return err
		}
		t, err := q.CreateTable(ctx, dbgen.CreateTableParams{OutletID: outletID, Number: in.Number, AreaID: in.AreaID, Capacity: in.Capacity, QrCode: code})
		switch {
		case db.IsUniqueViolation(err, "dining_tables_outlet_number"):
			return httpx.Conflict("number_taken", "A table with this number already exists")
		case db.IsUniqueViolation(err, "dining_tables_qr_code_key"):
			// 1 in ~10^14 per existing table; let the client retry with the same request.
			return httpx.Conflict("retry", "Please retry")
		case err != nil:
			return err
		}
		out = s.tableView(t, a.Name, domain)
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "table.created", Entity: "dining_table", EntityID: t.ID, After: out}); err != nil {
			return err
		}
		return emitFloorUpdated(ctx, q, outletID, "table", t.ID, "created")
	})
	return out, err
}

func (s *Service) UpdateTable(ctx context.Context, outletID, id uuid.UUID, p TablePatch) (Table, error) {
	var out Table
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		_, domain, err := outletDomain(ctx, q, outletID)
		if err != nil {
			return err
		}
		cur, err := q.GetTableForUpdate(ctx, dbgen.GetTableForUpdateParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("table", err)
		}
		in := TableInput{Number: cur.Number, AreaID: cur.AreaID, Capacity: cur.Capacity}
		if err := p.Number.Apply("number", &in.Number); err != nil {
			return err
		}
		if err := p.AreaID.Apply("area_id", &in.AreaID); err != nil {
			return err
		}
		if err := p.Capacity.Apply("capacity", &in.Capacity); err != nil {
			return err
		}
		if err := validateTable(&in); err != nil {
			return err
		}
		a, err := checkArea(ctx, q, outletID, in.AreaID)
		if err != nil {
			return err
		}
		t, err := q.UpdateTable(ctx, dbgen.UpdateTableParams{OutletID: outletID, ID: id, Number: in.Number, AreaID: in.AreaID, Capacity: in.Capacity})
		if db.IsUniqueViolation(err, "dining_tables_outlet_number") {
			return httpx.Conflict("number_taken", "A table with this number already exists")
		}
		if err != nil {
			return err
		}
		out = s.tableView(t, a.Name, domain)
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "table.updated", Entity: "dining_table", EntityID: id,
			Before: map[string]any{"number": cur.Number, "area_id": cur.AreaID, "capacity": cur.Capacity},
			After:  map[string]any{"number": t.Number, "area_id": t.AreaID, "capacity": t.Capacity}}); err != nil {
			return err
		}
		return emitFloorUpdated(ctx, q, outletID, "table", id, "updated")
	})
	return out, err
}

// RegenerateQR issues a new table code; the old QR code stops working immediately (A-03).
func (s *Service) RegenerateQR(ctx context.Context, outletID, id uuid.UUID) (Table, error) {
	var out Table
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		_, domain, err := outletDomain(ctx, q, outletID)
		if err != nil {
			return err
		}
		cur, err := q.GetTableForUpdate(ctx, dbgen.GetTableForUpdateParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("table", err)
		}
		a, err := q.GetArea(ctx, dbgen.GetAreaParams{OutletID: outletID, ID: cur.AreaID})
		if err != nil {
			return err
		}
		code, err := newQRCode()
		if err != nil {
			return err
		}
		t, err := q.SetTableQRCode(ctx, dbgen.SetTableQRCodeParams{OutletID: outletID, ID: id, QrCode: code})
		if db.IsUniqueViolation(err) {
			return httpx.Conflict("retry", "Please retry")
		}
		if err != nil {
			return err
		}
		out = s.tableView(t, a.Name, domain)
		// Codes themselves are not secrets worth hiding from admins, but keep them out of the log anyway.
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "table.qr_regenerated", Entity: "dining_table", EntityID: id}); err != nil {
			return err
		}
		return emitFloorUpdated(ctx, q, outletID, "table", id, "qr_regenerated")
	})
	return out, err
}

// ArchiveTable removes a table from the floor. Only an Empty table with no open session or
// pending seat request can go; history keeps referencing the archived row.
func (s *Service) ArchiveTable(ctx context.Context, outletID, id uuid.UUID) error {
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetTableForUpdate(ctx, dbgen.GetTableForUpdateParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("table", err)
		}
		if cur.State != "empty" {
			return httpx.Conflict("table_in_use", "Only an Empty table can be deleted")
		}
		open, err := q.HasOpenSession(ctx, id)
		if err != nil {
			return err
		}
		pending, err := q.HasPendingSeatRequest(ctx, id)
		if err != nil {
			return err
		}
		if open || pending {
			return httpx.Conflict("table_in_use", "The table has an open session or a pending seat request")
		}
		if _, err := q.ArchiveTable(ctx, dbgen.ArchiveTableParams{OutletID: outletID, ID: id}); err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "table.archived", Entity: "dining_table", EntityID: id,
			Before: map[string]any{"number": cur.Number, "area_id": cur.AreaID, "capacity": cur.Capacity}}); err != nil {
			return err
		}
		return emitFloorUpdated(ctx, q, outletID, "table", id, "archived")
	})
}

// ---------------------------------------------------------------- guest lookup

// GuestTable is what a guest sees after scanning a QR code: GET /guest/tables/{qr_code}.
type GuestTable struct {
	ID            uuid.UUID `json:"id"`
	Number        string    `json:"number"`
	Area          string    `json:"area"`
	State         string    `json:"state"`
	SessionActive bool      `json:"session_active"`
	// SessionID lets a guest at a table that already has a session join it (C-05).
	SessionID *uuid.UUID `json:"session_id"`
	// Games: PLAY GAME is offered on the table page too, so another person at the table can join
	// and play (after the table PIN). Same rule as the My orders button (Play Game G-01, G-04):
	// games on, and a dish on its way. It says nothing else about the table's orders.
	Games bool `json:"games"`
}

func (s *Service) GuestTableByCode(ctx context.Context, outletID uuid.UUID, code string) (GuestTable, error) {
	q := s.db.Q()
	t, err := q.GetTableByQRCode(ctx, code)
	if err != nil {
		return GuestTable{}, notFound("table", err)
	}
	if t.OutletID != outletID {
		return GuestTable{}, httpx.NotFound("table")
	}
	out := GuestTable{ID: t.ID, Number: t.Number, Area: t.AreaName, State: t.State}
	sess, err := q.GetOpenSessionByTable(ctx, t.ID)
	switch {
	case err == nil:
		out.SessionActive, out.SessionID = true, &sess.ID
	case !db.IsNotFound(err):
		return GuestTable{}, err
	}
	if out.SessionActive && s.GamesConfigured {
		st, err := Settings(ctx, q, outletID)
		if err != nil {
			return GuestTable{}, err
		}
		if st.GamesEnabled {
			if out.Games, err = q.SessionHasFoodWaiting(ctx, sess.ID); err != nil {
				return GuestTable{}, err
			}
		}
	}
	return out, nil
}
