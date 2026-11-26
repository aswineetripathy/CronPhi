package floor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/audit"
	"github.com/aswineetripathy/cronphi/internal/events"
	"github.com/aswineetripathy/cronphi/internal/platform/crypto"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
	"github.com/aswineetripathy/cronphi/internal/platform/outlet"
)

// Table states and session statuses (PRD section 4).
const (
	StateEmpty    = "empty"
	StateReserved = "reserved"
	StateBooked   = "booked"

	SessionActive        = "active"
	SessionBillRequested = "bill_requested"
	SessionClosed        = "closed"
)

// Settings loads the outlet's validated settings.
func Settings(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID) (outlet.Settings, error) {
	o, err := q.GetOutlet(ctx, outletID)
	if err != nil {
		return outlet.Settings{}, err
	}
	return outlet.ParseSettings(o.Settings)
}

// ---------------------------------------------------------------- PINs (9.6)

// weakSessionPIN excludes 0000, 1234, 4321 and four identical digits.
func weakSessionPIN(p string) bool {
	return p == "1234" || p == "4321" || strings.Count(p, p[:1]) == 4
}

func pinAAD(sessionID uuid.UUID) []byte { return []byte("pin:" + sessionID.String()) }

func (s *Service) pinLookup(outletID uuid.UUID, pin string) []byte {
	return crypto.Lookup(s.lookupKey, outletID.String(), pin)
}

// newPIN picks a 4-digit PIN (crypto/rand) that no other open session of the outlet uses, so a
// PIN entered at the wrong table always fails. The partial unique index on pin_lookup guards the
// race between two sessions opening at once; callers retry the transaction (withPINRetry).
func (s *Service) newPIN(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID) (string, []byte, error) {
	taken, err := q.ListOpenPinLookups(ctx, outletID)
	if err != nil {
		return "", nil, err
	}
	used := make(map[string]bool, len(taken))
	for _, t := range taken {
		used[string(t)] = true
	}
	for range 10_000 {
		pin, err := crypto.RandomDigits(4)
		if err != nil {
			return "", nil, err
		}
		if weakSessionPIN(pin) {
			continue
		}
		lk := s.pinLookup(outletID, pin)
		if !used[string(lk)] {
			return pin, lk, nil
		}
	}
	return "", nil, errors.New("no free session PIN")
}

const pinIndex = "table_sessions_unique_open_pin"

// withPINRetry reruns a transaction that lost a race for the same PIN.
func (s *Service) withPINRetry(ctx context.Context, fn func(q *dbgen.Queries) error) error {
	var err error
	for range 3 {
		err = s.db.Tx(ctx, fn)
		if !db.IsUniqueViolation(err, pinIndex) {
			return err
		}
	}
	return err
}

// SessionPIN decrypts a session's PIN (staff views only; never sent to guests).
func (s *Service) SessionPIN(sess dbgen.TableSession) (string, error) {
	b, err := s.sealer.Open(sess.PinEncrypted, pinAAD(sess.ID))
	return string(b), err
}

// CheckPIN compares pin with the session's PIN in constant time.
func (s *Service) CheckPIN(sess dbgen.TableSession, pin string) (bool, error) {
	want, err := s.SessionPIN(sess)
	if err != nil {
		return false, err
	}
	return len(pin) == 4 && crypto.EqualConstantTime(pin, want), nil
}

// ---------------------------------------------------------------- views

type Allergies struct {
	Text      string     `json:"text"`
	UpdatedAt time.Time  `json:"updated_at"`
	ByDevice  *uuid.UUID `json:"by_device,omitempty"`
	ByStaff   *uuid.UUID `json:"by_staff,omitempty"`
}

// AllergyText returns the declared allergies, or "" when none.
func AllergyText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var a Allergies
	if json.Unmarshal(raw, &a) != nil {
		return ""
	}
	return a.Text
}

type SessionView struct {
	ID          uuid.UUID `json:"id"`
	TableID     uuid.UUID `json:"table_id"`
	TableNumber string    `json:"table_number"`
	PartySize   int32     `json:"party_size"`
	Status      string    `json:"status"`
	OpenedAt    time.Time `json:"opened_at"`
	Allergies   *string   `json:"allergies"`
	// Staff only.
	PIN        string       `json:"pin,omitempty"`
	PINVersion int32        `json:"pin_version,omitempty"`
	Devices    []DeviceView `json:"devices,omitempty"`
}

type DeviceView struct {
	DeviceID    uuid.UUID  `json:"device_id"`
	Verified    bool       `json:"verified"`
	VerifiedAt  *time.Time `json:"verified_at"`
	FailedPINs  int32      `json:"failed_pins"`
	LockedUntil *time.Time `json:"locked_until"`
	JoinedAt    time.Time  `json:"joined_at"`
}

func sessionView(sess dbgen.TableSession, tableNumber string) SessionView {
	v := SessionView{ID: sess.ID, TableID: sess.TableID, TableNumber: tableNumber, PartySize: sess.PartySize, Status: sess.Status, OpenedAt: sess.CreatedAt}
	if t := AllergyText(sess.Allergies); t != "" {
		v.Allergies = &t
	}
	return v
}

// LoadSession returns a session view; staff views include the PIN and devices.
func (s *Service) LoadSession(ctx context.Context, q *dbgen.Queries, outletID, sessionID uuid.UUID, staff bool) (SessionView, dbgen.TableSession, error) {
	sess, err := q.GetSession(ctx, dbgen.GetSessionParams{OutletID: outletID, ID: sessionID})
	if err != nil {
		return SessionView{}, sess, notFound("session", err)
	}
	t, err := q.GetTable(ctx, dbgen.GetTableParams{OutletID: outletID, ID: sess.TableID})
	if err != nil && !db.IsNotFound(err) {
		return SessionView{}, sess, err
	}
	v := sessionView(sess, t.Number)
	if staff {
		if sess.Status != SessionClosed {
			if v.PIN, err = s.SessionPIN(sess); err != nil {
				return v, sess, err
			}
		}
		v.PINVersion = sess.PinVersion
		devs, err := q.ListSessionDevices(ctx, sess.ID)
		if err != nil {
			return v, sess, err
		}
		v.Devices = make([]DeviceView, len(devs))
		for i, d := range devs {
			v.Devices[i] = DeviceView{DeviceID: d.GuestDeviceID, Verified: d.VerifiedAt != nil, VerifiedAt: d.VerifiedAt,
				FailedPINs: d.FailedPinCount, LockedUntil: d.LockedUntil, JoinedAt: d.CreatedAt}
		}
	}
	return v, sess, nil
}

type SeatRequestView struct {
	ID            uuid.UUID  `json:"id"`
	TableID       uuid.UUID  `json:"table_id"`
	TableNumber   string     `json:"table_number,omitempty"`
	PartySize     int32      `json:"party_size"`
	GuestName     *string    `json:"guest_name"`
	Status        string     `json:"status"`
	Reason        *string    `json:"reason"`
	MovedToTable  *uuid.UUID `json:"moved_to_table_id"`
	SessionID     *uuid.UUID `json:"session_id"`
	ExpiresAt     time.Time  `json:"expires_at"`
	CreatedAt     time.Time  `json:"created_at"`
	ResolvedAt    *time.Time `json:"resolved_at"`
	GuestDeviceID uuid.UUID  `json:"-"`
}

func seatRequestView(r dbgen.SeatRequest, now time.Time) SeatRequestView {
	v := SeatRequestView{ID: r.ID, TableID: r.TableID, PartySize: r.PartySize, GuestName: r.GuestName, Status: r.Status, Reason: r.Reason,
		MovedToTable: r.MovedToTableID, SessionID: r.SessionID, ExpiresAt: r.ExpiresAt, CreatedAt: r.CreatedAt, ResolvedAt: r.ResolvedAt, GuestDeviceID: r.GuestDeviceID}
	if v.Status == "pending" && !r.ExpiresAt.After(now) {
		v.Status = "expired" // the sweeper may not have run yet
	}
	return v
}

func tableNumber(ctx context.Context, q *dbgen.Queries, outletID, tableID uuid.UUID) string {
	t, err := q.GetTable(ctx, dbgen.GetTableParams{OutletID: outletID, ID: tableID})
	if err != nil {
		return ""
	}
	return t.Number
}

// ---------------------------------------------------------------- events

func emitSeatRequest(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID, typ string, v SeatRequestView, extra map[string]any) error {
	payload := map[string]any{"request": v}
	for k, val := range extra {
		payload[k] = val
	}
	return events.Emit(ctx, q, outletID, typ, payload,
		events.StaffTopic(outletID), events.SeatRequestTopic(v.ID), events.DeviceTopic(v.GuestDeviceID))
}

func emitTableState(ctx context.Context, q *dbgen.Queries, t dbgen.DiningTable) error {
	return events.Emit(ctx, q, t.OutletID, "table.state_changed",
		map[string]any{"table_id": t.ID, "state": t.State, "version": t.Version, "reservation": rawOrNull(t.Reservation)},
		events.StaffTopic(t.OutletID))
}

func rawOrNull(r json.RawMessage) json.RawMessage {
	if len(r) == 0 {
		return json.RawMessage("null")
	}
	return r
}

// emitSessionOpened sends the PIN only on the staff topic (9.5).
func emitSessionOpened(ctx context.Context, q *dbgen.Queries, sess dbgen.TableSession, number, pin string) error {
	staff := events.StaffTopic(sess.OutletID)
	guests := events.SessionTopic(sess.ID)
	base := map[string]any{"session_id": sess.ID, "table_id": sess.TableID, "table_number": number, "party_size": sess.PartySize, "opened_at": sess.CreatedAt}
	withPIN := map[string]any{"pin": pin, "pin_version": sess.PinVersion}
	for k, v := range base {
		withPIN[k] = v
	}
	return events.EmitPerTopic(ctx, q, sess.OutletID, "session.opened", map[string]any{staff: withPIN, guests: base}, staff, guests)
}

// ---------------------------------------------------------------- opening a session

// openSession books a locked table: new session with a fresh PIN, table → booked, version + 1.
func (s *Service) openSession(ctx context.Context, q *dbgen.Queries, t dbgen.DiningTable, partySize int32, openedBy, seatingRequest uuid.UUID) (dbgen.TableSession, dbgen.DiningTable, string, error) {
	pin, lookup, err := s.newPIN(ctx, q, t.OutletID)
	if err != nil {
		return dbgen.TableSession{}, t, "", err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return dbgen.TableSession{}, t, "", err
	}
	sealed, err := s.sealer.Seal([]byte(pin), pinAAD(id))
	if err != nil {
		return dbgen.TableSession{}, t, "", err
	}
	sess, err := q.CreateSession(ctx, dbgen.CreateSessionParams{
		ID: id, OutletID: t.OutletID, TableID: t.ID, PartySize: partySize, PinEncrypted: sealed, PinLookup: lookup, OpenedBy: &openedBy,
	})
	if db.IsUniqueViolation(err, "table_sessions_one_open_per_table") {
		return sess, t, "", httpx.Conflict("table_booked", "The table already has an open session")
	}
	if err != nil {
		return sess, t, "", err
	}
	t, err = q.SetTableState(ctx, dbgen.SetTableStateParams{OutletID: t.OutletID, ID: t.ID, State: StateBooked, Reservation: nil, StateChangedBy: &openedBy})
	if err != nil {
		return sess, t, "", err
	}
	if err := emitTableState(ctx, q, t); err != nil {
		return sess, t, "", err
	}
	if err := emitSessionOpened(ctx, q, sess, t.Number, pin); err != nil {
		return sess, t, "", err
	}
	if err := audit.Record(ctx, q, audit.Entry{OutletID: t.OutletID, Action: "session.opened", Entity: "table_session", EntityID: sess.ID,
		After: map[string]any{"table_id": t.ID, "party_size": partySize}}); err != nil {
		return sess, t, "", err
	}
	// Anyone else waiting for this table is told to see staff (10.5); the waiter can still move them.
	others, err := q.ListOtherPendingSeatRequestsForTable(ctx, dbgen.ListOtherPendingSeatRequestsForTableParams{TableID: t.ID, ID: seatingRequest})
	if err != nil {
		return sess, t, "", err
	}
	for _, o := range others {
		if err := emitSeatRequest(ctx, q, t.OutletID, "seat_request.table_taken", seatRequestView(o, time.Now()),
			map[string]any{"message": "Please see staff"}); err != nil {
			return sess, t, "", err
		}
	}
	return sess, t, pin, nil
}

func staffID(ctx context.Context) uuid.UUID {
	if p := identity.FromContext(ctx); p != nil && p.Kind == identity.KindStaff {
		return p.StaffID
	}
	return uuid.Nil
}

// ---------------------------------------------------------------- table state (W-11, W-12, W-13)

type Reservation struct {
	Name      string     `json:"name,omitempty" validate:"max=60"`
	PartySize int32      `json:"party_size,omitempty" validate:"omitempty,min=1,max=50"`
	Time      *time.Time `json:"time,omitempty"`
}

type StateInput struct {
	State       string       `json:"state" validate:"required,oneof=empty reserved booked"`
	Version     int32        `json:"version" validate:"required,min=1"`
	PartySize   int32        `json:"party_size" validate:"omitempty,min=1,max=20"`
	Reservation *Reservation `json:"reservation"`
}

type StateResult struct {
	Table   Table        `json:"table"`
	Session *SessionView `json:"session,omitempty"`
}

// versionConflict is the W-13 response: "Table was updated by Ravi just now".
func (s *Service) versionConflict(ctx context.Context, q *dbgen.Queries, t dbgen.DiningTable, domain string) error {
	who := "someone"
	if t.StateChangedBy != nil {
		if n, err := q.GetStaffName(ctx, *t.StateChangedBy); err == nil {
			who = n
		}
	}
	return httpx.Conflict("table_version_conflict", fmt.Sprintf("Table was updated by %s just now", who)).
		WithDetails(map[string]any{"updated_by": who, "updated_at": t.StateChangedAt, "table": s.tableView(t, "", domain)})
}

// ChangeState applies a manual state change. Booked → Empty is only possible by closing the session.
func (s *Service) ChangeState(ctx context.Context, outletID, tableID uuid.UUID, in StateInput) (StateResult, error) {
	var out StateResult
	actor := staffID(ctx)
	err := s.withPINRetry(ctx, func(q *dbgen.Queries) error {
		_, domain, err := outletDomain(ctx, q, outletID)
		if err != nil {
			return err
		}
		t, err := q.GetTableForUpdate(ctx, dbgen.GetTableForUpdateParams{OutletID: outletID, ID: tableID})
		if err != nil {
			return notFound("table", err)
		}
		if t.Version != in.Version {
			return s.versionConflict(ctx, q, t, domain)
		}
		before := map[string]any{"state": t.State, "version": t.Version}
		switch {
		case t.State == StateEmpty && in.State == StateReserved:
			var res []byte
			if in.Reservation != nil {
				if err := httpx.Validate(in.Reservation); err != nil {
					return err
				}
				if res, err = json.Marshal(in.Reservation); err != nil {
					return err
				}
			}
			if t, err = q.SetTableState(ctx, dbgen.SetTableStateParams{OutletID: outletID, ID: tableID, State: StateReserved, Reservation: res, StateChangedBy: &actor}); err != nil {
				return err
			}
			if err := emitTableState(ctx, q, t); err != nil {
				return err
			}
		case t.State == StateReserved && in.State == StateEmpty:
			if t, err = q.SetTableState(ctx, dbgen.SetTableStateParams{OutletID: outletID, ID: tableID, State: StateEmpty, Reservation: nil, StateChangedBy: &actor}); err != nil {
				return err
			}
			if err := emitTableState(ctx, q, t); err != nil {
				return err
			}
		case (t.State == StateEmpty || t.State == StateReserved) && in.State == StateBooked:
			// Walk-in without a phone, or the reserved party arriving (section 4).
			if in.PartySize == 0 {
				return httpx.FieldError("party_size", "is required to seat a party")
			}
			// A guest at this table is already waiting on their phone: seating a walk-in here would
			// open a session their phone isn't part of and leave them on the waiting screen.
			pending, err := q.HasPendingSeatRequest(ctx, tableID)
			if err != nil {
				return err
			}
			if pending {
				return httpx.Conflict("seat_request_pending", fmt.Sprintf(
					"A guest at %s has asked for this table from their phone. Confirm their request, or reject it first to seat someone else.", t.Number))
			}
			sess, nt, pin, err := s.openSession(ctx, q, t, in.PartySize, actor, uuid.Nil)
			if err != nil {
				return err
			}
			t = nt
			v := sessionView(sess, t.Number)
			v.PIN, v.PINVersion = pin, sess.PinVersion
			out.Session = &v
		case t.State == StateBooked:
			return httpx.Conflict("invalid_transition", "A booked table becomes Empty only when its session is closed")
		default:
			return httpx.Conflict("invalid_transition", fmt.Sprintf("Cannot change a table from %s to %s", t.State, in.State))
		}
		a, err := q.GetArea(ctx, dbgen.GetAreaParams{OutletID: outletID, ID: t.AreaID})
		if err != nil && !db.IsNotFound(err) {
			return err
		}
		out.Table = s.tableView(t, a.Name, domain)
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "table.state_changed", Entity: "dining_table", EntityID: tableID,
			Before: before, After: map[string]any{"state": t.State, "version": t.Version}})
	})
	return out, err
}

// ---------------------------------------------------------------- seat requests (C-03..C-06, W-10, W-11)

type SeatRequestInput struct {
	QRCode    string     `json:"qr_code" validate:"omitempty,len=8,alphanum"`
	TableID   *uuid.UUID `json:"table_id"`
	PartySize int32      `json:"party_size" validate:"min=1,max=20"`
	GuestName string     `json:"guest_name" validate:"max=60"`
}

// CreateSeatRequest is a guest asking for a table. A device holds at most one pending request.
func (s *Service) CreateSeatRequest(ctx context.Context, outletID, deviceID uuid.UUID, in SeatRequestInput) (SeatRequestView, error) {
	if (in.QRCode == "") == (in.TableID == nil) {
		return SeatRequestView{}, httpx.FieldError("table_id", "send exactly one of qr_code or table_id")
	}
	var out SeatRequestView
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		var t dbgen.DiningTable
		var err error
		if in.QRCode != "" {
			row, err := q.GetTableByQRCode(ctx, in.QRCode)
			if err != nil || row.OutletID != outletID {
				return httpx.NotFound("table")
			}
			t.ID = row.ID
		} else {
			t.ID = *in.TableID
		}
		t, err = q.GetTableForUpdate(ctx, dbgen.GetTableForUpdateParams{OutletID: outletID, ID: t.ID})
		if err != nil {
			return notFound("table", err)
		}
		if open, err := q.GetOpenSessionByTable(ctx, t.ID); err == nil {
			return httpx.Conflict("session_active", "This table already has guests; join their table instead").
				WithDetails(map[string]any{"session_id": open.ID})
		} else if !db.IsNotFound(err) {
			return err
		}
		st, err := Settings(ctx, q, outletID)
		if err != nil {
			return err
		}
		old, err := q.SupersedeDeviceSeatRequests(ctx, deviceID)
		if err != nil {
			return err
		}
		now := time.Now()
		for _, o := range old {
			if err := emitSeatRequest(ctx, q, outletID, "seat_request.resolved", seatRequestView(o, now), map[string]any{"result": "expired"}); err != nil {
				return err
			}
		}
		var name *string
		if n := strings.TrimSpace(in.GuestName); n != "" {
			name = &n
		}
		r, err := q.CreateSeatRequest(ctx, dbgen.CreateSeatRequestParams{
			OutletID: outletID, TableID: t.ID, GuestDeviceID: deviceID, PartySize: in.PartySize, GuestName: name,
			ExpiresAt: now.Add(time.Duration(st.SeatRequestExpiryMinutes) * time.Minute),
		})
		if err != nil {
			return err
		}
		out = seatRequestView(r, now)
		out.TableNumber = t.Number
		if err := emitSeatRequest(ctx, q, outletID, "seat_request.created", out, nil); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "seat_request.created", Entity: "seat_request", EntityID: r.ID,
			After: map[string]any{"table_id": t.ID, "party_size": in.PartySize}})
	})
	return out, err
}

// GetSeatRequestForDevice lets a guest poll its own request.
func (s *Service) GetSeatRequestForDevice(ctx context.Context, outletID, deviceID, id uuid.UUID) (SeatRequestView, error) {
	q := s.db.Q()
	r, err := q.GetSeatRequest(ctx, dbgen.GetSeatRequestParams{OutletID: outletID, ID: id})
	if err != nil || r.GuestDeviceID != deviceID {
		return SeatRequestView{}, httpx.NotFound("seat request")
	}
	v := seatRequestView(r, time.Now())
	v.TableNumber = tableNumber(ctx, q, outletID, r.TableID)
	return v, nil
}

type ConfirmInput struct {
	// ReservedParty must be true to seat a request at a Reserved table ("Is this the reserved party?").
	ReservedParty bool `json:"reserved_party"`
}

type MoveInput struct {
	TableID       uuid.UUID `json:"table_id" validate:"required"`
	ReservedParty bool      `json:"reserved_party"`
}

type RejectInput struct {
	Reason string `json:"reason" validate:"required,max=200"`
}

type ResolveResult struct {
	Request SeatRequestView `json:"request"`
	Session *SessionView    `json:"session,omitempty"`
}

// lockPendingRequest returns the request if it can still be resolved, else the W-13 style conflict.
func lockPendingRequest(ctx context.Context, q *dbgen.Queries, outletID, id uuid.UUID) (dbgen.SeatRequest, error) {
	r, err := q.GetSeatRequestForUpdate(ctx, dbgen.GetSeatRequestForUpdateParams{OutletID: outletID, ID: id})
	if err != nil {
		return r, notFound("seat request", err)
	}
	if r.Status == "pending" && !r.ExpiresAt.After(time.Now()) {
		return r, httpx.Conflict("seat_request_expired", "The request expired; the guest can request again")
	}
	if r.Status != "pending" {
		who := ""
		if r.ResolvedBy != nil {
			who, _ = q.GetStaffName(ctx, *r.ResolvedBy)
		}
		msg := "The request was already " + r.Status
		if who != "" {
			msg += " by " + who
		}
		return r, httpx.Conflict("seat_request_resolved", msg).WithDetails(map[string]any{"status": r.Status, "resolved_by": who})
	}
	return r, nil
}

// seat confirms request r at table target (its own table, or another for "Seat at another table").
func (s *Service) seat(ctx context.Context, outletID, requestID uuid.UUID, target *uuid.UUID, reservedParty bool) (ResolveResult, error) {
	var out ResolveResult
	actor := staffID(ctx)
	err := s.withPINRetry(ctx, func(q *dbgen.Queries) error {
		r, err := lockPendingRequest(ctx, q, outletID, requestID)
		if err != nil {
			return err
		}
		tableID, status := r.TableID, "confirmed"
		if target != nil && *target != r.TableID {
			tableID, status = *target, "moved"
		}
		t, err := q.GetTableForUpdate(ctx, dbgen.GetTableForUpdateParams{OutletID: outletID, ID: tableID})
		if err != nil {
			return notFound("table", err)
		}
		switch t.State {
		case StateBooked:
			return httpx.Conflict("table_booked", "Table "+t.Number+" already has guests")
		case StateReserved:
			if !reservedParty {
				return httpx.Conflict("reserved_table", "Table "+t.Number+" is reserved. Is this the reserved party?").
					WithDetails(map[string]any{"reservation": rawOrNull(t.Reservation)})
			}
		}
		sess, t, pin, err := s.openSession(ctx, q, t, r.PartySize, actor, r.ID)
		if err != nil {
			return err
		}
		if _, err := q.AddSessionDevice(ctx, dbgen.AddSessionDeviceParams{OutletID: outletID, SessionID: sess.ID, GuestDeviceID: r.GuestDeviceID}); err != nil {
			return err
		}
		var moved *uuid.UUID
		if status == "moved" {
			moved = &t.ID
		}
		r, err = q.ResolveSeatRequest(ctx, dbgen.ResolveSeatRequestParams{ID: r.ID, Status: status, ResolvedBy: &actor, MovedToTableID: moved, SessionID: &sess.ID})
		if err != nil {
			return err
		}
		out.Request = seatRequestView(r, time.Now())
		out.Request.TableNumber = t.Number
		v := sessionView(sess, t.Number)
		v.PIN, v.PINVersion = pin, sess.PinVersion
		out.Session = &v
		if err := emitSeatRequest(ctx, q, outletID, "seat_request.resolved", out.Request,
			map[string]any{"result": status, "session_id": sess.ID, "table_id": t.ID, "table_number": t.Number}); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "seat_request." + status, Entity: "seat_request", EntityID: r.ID,
			After: map[string]any{"session_id": sess.ID, "table_id": t.ID}})
	})
	return out, err
}

func (s *Service) ConfirmSeatRequest(ctx context.Context, outletID, id uuid.UUID, in ConfirmInput) (ResolveResult, error) {
	return s.seat(ctx, outletID, id, nil, in.ReservedParty)
}

func (s *Service) MoveSeatRequest(ctx context.Context, outletID, id uuid.UUID, in MoveInput) (ResolveResult, error) {
	return s.seat(ctx, outletID, id, &in.TableID, in.ReservedParty)
}

func (s *Service) RejectSeatRequest(ctx context.Context, outletID, id uuid.UUID, in RejectInput) (ResolveResult, error) {
	var out ResolveResult
	actor := staffID(ctx)
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		r, err := lockPendingRequest(ctx, q, outletID, id)
		if err != nil {
			return err
		}
		reason := strings.TrimSpace(in.Reason)
		if r, err = q.ResolveSeatRequest(ctx, dbgen.ResolveSeatRequestParams{ID: r.ID, Status: "rejected", ResolvedBy: &actor, Reason: &reason}); err != nil {
			return err
		}
		out.Request = seatRequestView(r, time.Now())
		out.Request.TableNumber = tableNumber(ctx, q, outletID, r.TableID)
		if err := emitSeatRequest(ctx, q, outletID, "seat_request.resolved", out.Request, map[string]any{"result": "rejected", "reason": reason}); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "seat_request.rejected", Entity: "seat_request", EntityID: r.ID,
			After: map[string]any{"reason": reason}})
	})
	return out, err
}

// ExpireSeatRequests marks requests past expires_at as expired (C-06) and tells everyone.
func (s *Service) ExpireSeatRequests(ctx context.Context) (int, error) {
	n := 0
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		rows, err := q.ExpireSeatRequests(ctx)
		if err != nil {
			return err
		}
		n = len(rows)
		for _, r := range rows {
			if err := emitSeatRequest(ctx, q, r.OutletID, "seat_request.resolved", seatRequestView(r, time.Now()), map[string]any{"result": "expired"}); err != nil {
				return err
			}
		}
		return nil
	})
	return n, err
}

// ---------------------------------------------------------------- guest membership & allergies

// Membership returns the device's membership of an open session, or 403 if it has none.
func Membership(ctx context.Context, q *dbgen.Queries, sessionID, deviceID uuid.UUID) (dbgen.SessionDevice, error) {
	sd, err := q.GetSessionDevice(ctx, dbgen.GetSessionDeviceParams{SessionID: sessionID, GuestDeviceID: deviceID})
	if db.IsNotFound(err) || (err == nil && sd.RemovedAt != nil) {
		return sd, httpx.Forbidden("Join this table first")
	}
	return sd, err
}

type JoinResult struct {
	Session  SessionView `json:"session"`
	Verified bool        `json:"verified"`
}

// Join adds a guest device to an active session as unverified (C-05); it enters the PIN at its first order.
func (s *Service) Join(ctx context.Context, outletID, deviceID, sessionID uuid.UUID) (JoinResult, error) {
	var out JoinResult
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		sess, err := q.GetSessionForUpdate(ctx, dbgen.GetSessionForUpdateParams{OutletID: outletID, ID: sessionID})
		if err != nil {
			return notFound("session", err)
		}
		if sess.Status == SessionClosed {
			return httpx.Conflict("session_closed", "This table's session has ended")
		}
		prev, perr := q.GetSessionDevice(ctx, dbgen.GetSessionDeviceParams{SessionID: sessionID, GuestDeviceID: deviceID})
		sd, err := q.AddSessionDevice(ctx, dbgen.AddSessionDeviceParams{OutletID: outletID, SessionID: sessionID, GuestDeviceID: deviceID})
		if err != nil {
			return err
		}
		out.Session = sessionView(sess, tableNumber(ctx, q, outletID, sess.TableID))
		out.Verified = sd.VerifiedAt != nil
		if perr == nil && prev.RemovedAt == nil {
			return nil // already a member: idempotent
		}
		if err := events.Emit(ctx, q, outletID, "session.device_joined",
			map[string]any{"session_id": sessionID, "device_id": deviceID, "table_id": sess.TableID}, events.StaffTopic(outletID)); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "session.device_joined", Entity: "table_session", EntityID: sessionID,
			After: map[string]any{"device_id": deviceID}})
	})
	return out, err
}

type AllergiesInput struct {
	Allergies string `json:"allergies" validate:"max=200"`
}

// SetAllergies records the table's declared allergies, word for word (C-20..C-22). Later orders
// carry them to the kitchen; the kitchen is also told so open tickets can be flagged.
func (s *Service) SetAllergies(ctx context.Context, outletID, sessionID uuid.UUID, in AllergiesInput) (SessionView, error) {
	p := identity.FromContext(ctx)
	var out SessionView
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		sess, err := q.GetSessionForUpdate(ctx, dbgen.GetSessionForUpdateParams{OutletID: outletID, ID: sessionID})
		if err != nil {
			return notFound("session", err)
		}
		if sess.Status == SessionClosed {
			return httpx.Conflict("session_closed", "This table's session has ended")
		}
		if p != nil && p.Kind == identity.KindGuest {
			if _, err := Membership(ctx, q, sessionID, p.DeviceID); err != nil {
				return err
			}
		}
		before := AllergyText(sess.Allergies)
		text := strings.TrimSpace(in.Allergies)
		var raw []byte
		if text != "" {
			a := Allergies{Text: text, UpdatedAt: time.Now().UTC()}
			if p != nil && p.Kind == identity.KindGuest {
				a.ByDevice = &p.DeviceID
			} else if p != nil && p.Kind == identity.KindStaff {
				a.ByStaff = &p.StaffID
			}
			if raw, err = json.Marshal(a); err != nil {
				return err
			}
		}
		if sess, err = q.SetSessionAllergies(ctx, dbgen.SetSessionAllergiesParams{ID: sessionID, Allergies: raw}); err != nil {
			return err
		}
		out = sessionView(sess, tableNumber(ctx, q, outletID, sess.TableID))
		if before == text {
			return nil
		}
		if err := events.Emit(ctx, q, outletID, "session.allergies_updated",
			map[string]any{"session_id": sessionID, "table_id": sess.TableID, "allergies": out.Allergies},
			events.StaffTopic(outletID), events.KitchenTopic(outletID), events.SessionTopic(sessionID)); err != nil {
			return err
		}
		// Declared after rounds were sent: open tickets carry the new text as NEW ALLERGY and need a
		// fresh acknowledgement before cooking continues (10.5).
		if text != "" {
			reflagged, err := q.ReflagSessionAllergies(ctx, dbgen.ReflagSessionAllergiesParams{SessionID: sessionID, Allergies: raw})
			if err != nil {
				return err
			}
			if len(reflagged) > 0 {
				if err := events.Emit(ctx, q, outletID, "order.allergy_changed",
					map[string]any{"session_id": sessionID, "order_ids": reflagged, "allergies": text},
					events.StaffTopic(outletID), events.KitchenTopic(outletID)); err != nil {
					return err
				}
			}
		}
		// Allergy text is health data: the audit records that it changed, not what it says.
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "session.allergies_updated", Entity: "table_session", EntityID: sessionID,
			After: map[string]any{"declared": text != ""}})
	})
	return out, err
}

// ---------------------------------------------------------------- PIN management (W-20..W-22, 10.2)

func (s *Service) regeneratePIN(ctx context.Context, q *dbgen.Queries, sess dbgen.TableSession, auto bool) (dbgen.TableSession, string, error) {
	pin, lookup, err := s.newPIN(ctx, q, sess.OutletID)
	if err != nil {
		return sess, "", err
	}
	sealed, err := s.sealer.Seal([]byte(pin), pinAAD(sess.ID))
	if err != nil {
		return sess, "", err
	}
	if sess, err = q.UpdateSessionPin(ctx, dbgen.UpdateSessionPinParams{ID: sess.ID, PinEncrypted: sealed, PinLookup: lookup}); err != nil {
		return sess, "", err
	}
	staff, guests := events.StaffTopic(sess.OutletID), events.SessionTopic(sess.ID)
	base := map[string]any{"session_id": sess.ID, "table_id": sess.TableID, "pin_version": sess.PinVersion, "automatic": auto}
	withPIN := map[string]any{"pin": pin}
	for k, v := range base {
		withPIN[k] = v
	}
	if err := events.EmitPerTopic(ctx, q, sess.OutletID, "session.pin_regenerated", map[string]any{staff: withPIN, guests: base}, staff, guests); err != nil {
		return sess, "", err
	}
	action := "session.pin_regenerated"
	if auto {
		action = "session.pin_auto_regenerated"
	}
	return sess, pin, audit.Record(ctx, q, audit.Entry{OutletID: sess.OutletID, Action: action, Entity: "table_session", EntityID: sess.ID,
		After: map[string]any{"pin_version": sess.PinVersion}})
}

// RegeneratePIN issues a new PIN (W-21): verified devices stay verified; others need the new one.
func (s *Service) RegeneratePIN(ctx context.Context, outletID, sessionID uuid.UUID) (SessionView, error) {
	var out SessionView
	err := s.withPINRetry(ctx, func(q *dbgen.Queries) error {
		sess, err := q.GetSessionForUpdate(ctx, dbgen.GetSessionForUpdateParams{OutletID: outletID, ID: sessionID})
		if err != nil {
			return notFound("session", err)
		}
		if sess.Status == SessionClosed {
			return httpx.Conflict("session_closed", "The session is closed")
		}
		sess, pin, err := s.regeneratePIN(ctx, q, sess, false)
		if err != nil {
			return err
		}
		out = sessionView(sess, tableNumber(ctx, q, outletID, sess.TableID))
		out.PIN, out.PINVersion = pin, sess.PinVersion
		return nil
	})
	return out, err
}

// PinFailure is the outcome of a wrong PIN.
type PinFailure struct {
	AttemptsLeft int
	LockedUntil  *time.Time
}

// RecordPINFailure counts a wrong PIN in its own transaction (it must persist although the request
// fails): 5 per device → device locked 5 min and waiter alerted (C-33); 15 across the table →
// PIN regenerated automatically and waiter alerted (10.2).
func (s *Service) RecordPINFailure(ctx context.Context, outletID, sessionID, deviceID uuid.UUID) (PinFailure, error) {
	var out PinFailure
	err := s.withPINRetry(ctx, func(q *dbgen.Queries) error {
		st, err := Settings(ctx, q, outletID)
		if err != nil {
			return err
		}
		sess, err := q.GetSessionForUpdate(ctx, dbgen.GetSessionForUpdateParams{OutletID: outletID, ID: sessionID})
		if err != nil {
			return err
		}
		sd, err := q.GetSessionDeviceForUpdate(ctx, dbgen.GetSessionDeviceForUpdateParams{SessionID: sessionID, GuestDeviceID: deviceID})
		if err != nil {
			return err
		}
		res, err := q.RecordDevicePinFailure(ctx, dbgen.RecordDevicePinFailureParams{ID: sd.ID, MaxAttempts: int32(st.PinLockoutAttempts), LockSeconds: int32(st.PinLockoutMinutes * 60)})
		if err != nil {
			return err
		}
		out.AttemptsLeft = max(0, st.PinLockoutAttempts-int(res.FailedPinCount))
		if res.LockedUntil != nil && res.LockedUntil.After(time.Now()) {
			out.LockedUntil = res.LockedUntil
			out.AttemptsLeft = 0
			stats, err := q.ListActiveLockouts(ctx, outletID)
			if err != nil {
				return err
			}
			locked := 0
			for _, l := range stats {
				if l.SessionID == sessionID {
					locked++
				}
			}
			payload := map[string]any{"session_id": sessionID, "table_id": sess.TableID, "table_number": tableNumber(ctx, q, outletID, sess.TableID),
				"device_id": deviceID, "locked_until": res.LockedUntil, "locked_devices": locked}
			if err := events.Emit(ctx, q, outletID, "session.pin_locked", payload, events.StaffTopic(outletID), events.DeviceTopic(deviceID)); err != nil {
				return err
			}
			if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "session.pin_lockout", Entity: "table_session", EntityID: sessionID,
				After: map[string]any{"device_id": deviceID, "locked_until": res.LockedUntil}}); err != nil {
				return err
			}
		}
		total, err := q.IncrementSessionPinFailures(ctx, sessionID)
		if err != nil {
			return err
		}
		if int(total) >= st.TablePinRegenAttempts {
			sess.FailedPinTotal = total
			if _, _, err := s.regeneratePIN(ctx, q, sess, true); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// UnlockDevice clears a PIN lockout (W-22).
func (s *Service) UnlockDevice(ctx context.Context, outletID, sessionID, deviceID uuid.UUID) error {
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		if _, err := q.GetSession(ctx, dbgen.GetSessionParams{OutletID: outletID, ID: sessionID}); err != nil {
			return notFound("session", err)
		}
		if _, err := q.UnlockSessionDevice(ctx, dbgen.UnlockSessionDeviceParams{SessionID: sessionID, GuestDeviceID: deviceID}); err != nil {
			return notFound("device", err)
		}
		if err := events.Emit(ctx, q, outletID, "session.device_unlocked", map[string]any{"session_id": sessionID, "device_id": deviceID},
			events.StaffTopic(outletID), events.DeviceTopic(deviceID)); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "session.device_unlocked", Entity: "table_session", EntityID: sessionID,
			After: map[string]any{"device_id": deviceID}})
	})
}

// RemoveDevice signs a device out of the session (e.g. a neighbour who overheard the PIN, 10.5).
func (s *Service) RemoveDevice(ctx context.Context, outletID, sessionID, deviceID uuid.UUID) error {
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		if _, err := q.GetSession(ctx, dbgen.GetSessionParams{OutletID: outletID, ID: sessionID}); err != nil {
			return notFound("session", err)
		}
		if _, err := q.RemoveSessionDevice(ctx, dbgen.RemoveSessionDeviceParams{SessionID: sessionID, GuestDeviceID: deviceID}); err != nil {
			return notFound("device", err)
		}
		if _, err := q.ExpireSessionPendingOrdersForDevice(ctx, dbgen.ExpireSessionPendingOrdersForDeviceParams{SessionID: sessionID, PlacedByDevice: &deviceID}); err != nil {
			return err
		}
		if err := events.Emit(ctx, q, outletID, "session.device_removed", map[string]any{"session_id": sessionID, "device_id": deviceID},
			events.StaffTopic(outletID)); err != nil {
			return err
		}
		if err := events.Emit(ctx, q, outletID, events.SubscriptionsChanged, map[string]any{"session_id": sessionID, "reason": "removed"},
			events.DeviceTopic(deviceID)); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "session.device_removed", Entity: "table_session", EntityID: sessionID,
			After: map[string]any{"device_id": deviceID}})
	})
}
