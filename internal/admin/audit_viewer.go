package admin

// A-08: the audit log viewer, filtered by table, staff, action and date (outlet time zone), newest
// first, 100 entries per page. Read-only: nobody can edit the audit log (section 2).

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

const auditPage = 100

type AuditFilter struct {
	From, To string // YYYY-MM-DD, inclusive, outlet time zone; default today
	TableID  *uuid.UUID
	StaffID  *uuid.UUID
	// Action is an exact action ("order_item.voided") or a prefix ending in "." ("order_item.").
	Action string
	// Before is the cursor from the previous page.
	Before string
}

type AuditActor struct {
	Type string     `json:"type"` // staff | device | guest | system
	ID   *uuid.UUID `json:"id"`
	Name string     `json:"name"`
}

type AuditEntry struct {
	ID          uuid.UUID       `json:"id"`
	At          time.Time       `json:"at"`
	Actor       AuditActor      `json:"actor"`
	Device      *AuditDevice    `json:"device"`
	Action      string          `json:"action"`
	Entity      string          `json:"entity"`
	EntityID    *uuid.UUID      `json:"entity_id"`
	TableID     *uuid.UUID      `json:"table_id"`
	TableNumber *string         `json:"table_number"`
	Before      json.RawMessage `json:"before"`
	After       json.RawMessage `json:"after"`
	IP          string          `json:"ip,omitempty"`
}

type AuditDevice struct {
	ID   uuid.UUID `json:"id"`
	Kind string    `json:"kind"` // waiter | kds | admin | guest
	Name string    `json:"name"`
}

type AuditPage struct {
	Timezone string       `json:"timezone"`
	From     string       `json:"from"`
	To       string       `json:"to"`
	Entries  []AuditEntry `json:"entries"`
	// Next is the cursor for the following (older) page; empty on the last page.
	Next string `json:"next,omitempty"`
}

func rawOrNull(b []byte) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage("null")
	}
	return b
}

// cursor: "<RFC3339Nano>_<uuid>" of the last entry shown.
func parseCursor(c string) (*time.Time, *uuid.UUID, error) {
	if c == "" {
		return nil, nil, nil
	}
	if len(c) < 38 || c[len(c)-37] != '_' {
		return nil, nil, httpx.FieldError("before", "is not a valid cursor")
	}
	t, err := time.Parse(time.RFC3339Nano, c[:len(c)-37])
	if err != nil {
		return nil, nil, httpx.FieldError("before", "is not a valid cursor")
	}
	id, err := uuid.Parse(c[len(c)-36:])
	if err != nil {
		return nil, nil, httpx.FieldError("before", "is not a valid cursor")
	}
	return &t, &id, nil
}

func (s *Service) AuditLog(ctx context.Context, outletID uuid.UUID, f AuditFilter) (AuditPage, error) {
	q := s.db.Q()
	o, err := q.GetOutlet(ctx, outletID)
	if err != nil {
		return AuditPage{}, err
	}
	loc, err := time.LoadLocation(o.Timezone)
	if err != nil {
		loc = time.UTC
	}
	today := time.Now().In(loc).Format(time.DateOnly)
	if f.From == "" {
		f.From = today
	}
	if f.To == "" {
		f.To = f.From
	}
	from, err := time.ParseInLocation(time.DateOnly, f.From, loc)
	if err != nil {
		return AuditPage{}, httpx.FieldError("from", "must be a date like 2026-11-26")
	}
	to, err := time.ParseInLocation(time.DateOnly, f.To, loc)
	if err != nil {
		return AuditPage{}, httpx.FieldError("to", "must be a date like 2026-11-26")
	}
	if to.Before(from) {
		return AuditPage{}, httpx.FieldError("to", "must not be before from")
	}
	if to.Sub(from) > 366*24*time.Hour {
		return AuditPage{}, httpx.FieldError("to", "the range is at most a year")
	}
	beforeAt, beforeID, err := parseCursor(f.Before)
	if err != nil {
		return AuditPage{}, err
	}
	p := dbgen.ListAuditLogParams{
		OutletID: outletID, FromTs: from, ToTs: to.AddDate(0, 0, 1), TableID: f.TableID, StaffID: f.StaffID,
		BeforeAt: beforeAt, BeforeID: beforeID, Lim: auditPage + 1,
	}
	if f.Action != "" {
		p.Action = &f.Action
	}
	rows, err := q.ListAuditLog(ctx, p)
	if err != nil {
		return AuditPage{}, err
	}
	out := AuditPage{Timezone: o.Timezone, From: f.From, To: f.To, Entries: []AuditEntry{}}
	if len(rows) > auditPage {
		rows = rows[:auditPage]
		last := rows[len(rows)-1]
		out.Next = last.CreatedAt.UTC().Format(time.RFC3339Nano) + "_" + last.ID.String()
	}
	for _, r := range rows {
		e := AuditEntry{ID: r.ID, At: r.CreatedAt, Action: r.Action, Entity: r.Entity, EntityID: r.EntityID, TableNumber: r.TableNumber,
			Before: rawOrNull(r.Before), After: rawOrNull(r.After), IP: r.Ip, Actor: AuditActor{Type: r.ActorType, ID: r.ActorID}}
		if r.TableID != uuid.Nil {
			id := r.TableID
			e.TableID = &id
		}
		switch r.ActorType {
		case "staff":
			if r.ActorName != nil {
				e.Actor.Name = *r.ActorName
			}
		case "guest":
			e.Actor.Name = "Guest"
		case "system":
			e.Actor.Name = "System"
		}
		if r.DeviceID != nil {
			d := &AuditDevice{ID: *r.DeviceID, Kind: "guest", Name: "Guest phone"}
			if r.DeviceKind != nil {
				d.Kind, d.Name = *r.DeviceKind, *r.DeviceName
			}
			e.Device = d
			if r.ActorType == "device" {
				e.Actor.Name = d.Name
			}
		}
		out.Entries = append(out.Entries, e)
	}
	return out, nil
}

func (s *Service) AuditActions(ctx context.Context, outletID uuid.UUID) ([]string, error) {
	a, err := s.db.Q().ListAuditActions(ctx, outletID)
	if a == nil {
		a = []string{}
	}
	return a, err
}

// ---------------------------------------------------------------- HTTP

func (h *Handlers) registerAudit(mux *http.ServeMux) {
	admin := identity.Admin()
	mux.Handle("GET /api/v1/admin/audit", identity.Guard(admin, h.auditLog))
	mux.Handle("GET /api/v1/admin/audit/actions", identity.Guard(admin, h.auditActions))
}

func optUUID(r *http.Request, name string) (*uuid.UUID, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return nil, nil
	}
	id, err := uuid.Parse(v)
	if err != nil {
		return nil, httpx.FieldError(name, "must be an id")
	}
	return &id, nil
}

// auditLog: GET /admin/audit?from=&to=&table_id=&staff_id=&action=&before=
func (h *Handlers) auditLog(w http.ResponseWriter, r *http.Request) error {
	qp := r.URL.Query()
	f := AuditFilter{From: qp.Get("from"), To: qp.Get("to"), Action: qp.Get("action"), Before: qp.Get("before")}
	var err error
	if f.TableID, err = optUUID(r, "table_id"); err != nil {
		return err
	}
	if f.StaffID, err = optUUID(r, "staff_id"); err != nil {
		return err
	}
	if len(f.Action) > 100 {
		return httpx.FieldError("action", "is too long")
	}
	out, err := h.svc.AuditLog(r.Context(), outletID(r), f)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) auditActions(w http.ResponseWriter, r *http.Request) error {
	out, err := h.svc.AuditActions(r.Context(), outletID(r))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"actions": out})
	return nil
}
