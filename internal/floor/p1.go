package floor

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/audit"
	"github.com/aswineetripathy/cronphi/internal/events"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
)

// ---------------------------------------------------------------- move a session (W-35, 10.5)

type MoveSessionInput struct {
	TableID       uuid.UUID `json:"table_id" validate:"required"`
	ReservedParty bool      `json:"reserved_party"`
}

// lockTables locks tables in a stable order so two moves can't deadlock.
func lockTables(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID, ids ...uuid.UUID) (map[uuid.UUID]dbgen.DiningTable, error) {
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	out := map[uuid.UUID]dbgen.DiningTable{}
	for _, id := range ids {
		t, err := q.GetTableForUpdate(ctx, dbgen.GetTableForUpdateParams{OutletID: outletID, ID: id})
		if err != nil {
			return nil, notFound("table", err)
		}
		out[id] = t
	}
	return out, nil
}

// MoveSession moves a party to another table mid-meal: orders, bill, phones and PIN belong to the
// session and follow it; the old table becomes Empty (10.5).
func (s *Service) MoveSession(ctx context.Context, outletID, sessionID uuid.UUID, in MoveSessionInput) (SessionView, error) {
	actor := staffID(ctx)
	var out SessionView
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		sess, err := q.GetSessionForUpdate(ctx, dbgen.GetSessionForUpdateParams{OutletID: outletID, ID: sessionID})
		if err != nil {
			return notFound("session", err)
		}
		if sess.Status == SessionClosed {
			return httpx.Conflict("session_closed", "The session is closed")
		}
		if sess.TableID == in.TableID {
			return httpx.Conflict("same_table", "The party is already at this table")
		}
		tables, err := lockTables(ctx, q, outletID, sess.TableID, in.TableID)
		if err != nil {
			return err
		}
		from, to := tables[sess.TableID], tables[in.TableID]
		switch to.State {
		case StateBooked:
			return httpx.Conflict("table_booked", "Table "+to.Number+" already has guests")
		case StateReserved:
			if !in.ReservedParty {
				return httpx.Conflict("reserved_table", "Table "+to.Number+" is reserved. Move this party there anyway?").
					WithDetails(map[string]any{"reservation": rawOrNull(to.Reservation)})
			}
		}
		if sess, err = q.SetSessionTable(ctx, dbgen.SetSessionTableParams{ID: sessionID, TableID: to.ID}); err != nil {
			return err
		}
		if from, err = q.SetTableState(ctx, dbgen.SetTableStateParams{OutletID: outletID, ID: from.ID, State: StateEmpty, StateChangedBy: &actor}); err != nil {
			return err
		}
		if to, err = q.SetTableState(ctx, dbgen.SetTableStateParams{OutletID: outletID, ID: to.ID, State: StateBooked, StateChangedBy: &actor}); err != nil {
			return err
		}
		for _, t := range []dbgen.DiningTable{from, to} {
			if err := emitTableState(ctx, q, t); err != nil {
				return err
			}
		}
		if err := events.Emit(ctx, q, outletID, "session.moved",
			map[string]any{"session_id": sessionID, "from_table_id": from.ID, "from_table_number": from.Number, "table_id": to.ID, "table_number": to.Number},
			events.StaffTopic(outletID), events.KitchenTopic(outletID), events.SessionTopic(sessionID)); err != nil {
			return err
		}
		out = sessionView(sess, to.Number)
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "session.moved", Entity: "table_session", EntityID: sessionID,
			Before: map[string]any{"table_id": from.ID}, After: map[string]any{"table_id": to.ID}})
	})
	return out, err
}

// ---------------------------------------------------------------- merge two sessions (W-35)

type MergeInput struct {
	FromSessionID uuid.UUID `json:"from_session_id" validate:"required"`
}

// MergeSessions folds another table's session into this one so they share one bill: its rounds
// (renumbered after this session's), phones, discounts and allergies move here, and it closes
// without a bill of its own, pointing at this session. Its table becomes Empty. A session that has
// already taken payments can't be merged (payments are append-only records of what was paid where).
func (s *Service) MergeSessions(ctx context.Context, outletID, intoID uuid.UUID, in MergeInput) (SessionView, error) {
	actor := staffID(ctx)
	var out SessionView
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		if in.FromSessionID == intoID {
			return httpx.Conflict("same_session", "Choose another table to merge")
		}
		ids := []uuid.UUID{intoID, in.FromSessionID}
		slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		locked := map[uuid.UUID]dbgen.TableSession{}
		for _, id := range ids {
			sess, err := q.GetSessionForUpdate(ctx, dbgen.GetSessionForUpdateParams{OutletID: outletID, ID: id})
			if err != nil {
				return notFound("session", err)
			}
			if sess.Status == SessionClosed {
				return httpx.Conflict("session_closed", "Both tables must still be open")
			}
			locked[id] = sess
		}
		into, from := locked[intoID], locked[in.FromSessionID]
		if n, err := q.CountSessionPayments(ctx, from.ID); err != nil {
			return err
		} else if n > 0 {
			return httpx.Conflict("has_payments", "That table has already paid part of its bill; settle it separately")
		}
		tables, err := lockTables(ctx, q, outletID, into.TableID, from.TableID)
		if err != nil {
			return err
		}
		intoTable, fromTable := tables[into.TableID], tables[from.TableID]

		offset, err := q.MaxRoundNo(ctx, into.ID)
		if err != nil {
			return err
		}
		if err := q.MoveOrdersToSession(ctx, dbgen.MoveOrdersToSessionParams{ToSession: into.ID, OffsetBy: offset, FromSession: from.ID}); err != nil {
			return err
		}
		moved, err := q.MoveDevicesToSession(ctx, dbgen.MoveDevicesToSessionParams{ToSession: into.ID, FromSession: from.ID})
		if err != nil {
			return err
		}
		if err := q.RemoveRemainingDevices(ctx, from.ID); err != nil {
			return err
		}
		if err := q.MoveDiscountsToSession(ctx, dbgen.MoveDiscountsToSessionParams{ToSession: into.ID, FromSession: from.ID}); err != nil {
			return err
		}
		if _, err := q.ResolveSessionServiceRequests(ctx, dbgen.ResolveSessionServiceRequestsParams{SessionID: from.ID, ResolvedBy: &actor}); err != nil {
			return err
		}
		if err := q.UpdateSessionPartySize(ctx, dbgen.UpdateSessionPartySizeParams{ID: into.ID, PartySize: min(20, into.PartySize+from.PartySize)}); err != nil {
			return err
		}
		// Both tables' declared allergies stay on the merged session, word for word.
		a, b := AllergyText(into.Allergies), AllergyText(from.Allergies)
		if b != "" && b != a {
			text := b
			if a != "" {
				text = a + "; " + b
			}
			raw, err := json.Marshal(Allergies{Text: text, UpdatedAt: time.Now().UTC(), ByStaff: &actor})
			if err != nil {
				return err
			}
			if into, err = q.SetSessionAllergies(ctx, dbgen.SetSessionAllergiesParams{ID: into.ID, Allergies: raw}); err != nil {
				return err
			}
		}
		reason := "merged into table " + intoTable.Number
		if _, err := q.CloseMergedSession(ctx, dbgen.CloseMergedSessionParams{ID: from.ID, ClosedBy: &actor, CloseReason: &reason, MergedInto: &into.ID}); err != nil {
			return err
		}
		if fromTable, err = q.SetTableState(ctx, dbgen.SetTableStateParams{OutletID: outletID, ID: fromTable.ID, State: StateEmpty, StateChangedBy: &actor}); err != nil {
			return err
		}
		if err := emitTableState(ctx, q, fromTable); err != nil {
			return err
		}
		payload := map[string]any{"session_id": into.ID, "from_session_id": from.ID, "table_id": intoTable.ID, "table_number": intoTable.Number,
			"from_table_id": fromTable.ID, "from_table_number": fromTable.Number}
		if err := events.Emit(ctx, q, outletID, "session.merged", payload,
			events.StaffTopic(outletID), events.KitchenTopic(outletID), events.SessionTopic(into.ID), events.SessionTopic(from.ID)); err != nil {
			return err
		}
		// The merged table's phones now belong to this session: tell each to resubscribe and follow.
		for _, d := range moved {
			if err := events.Emit(ctx, q, outletID, events.SubscriptionsChanged,
				map[string]any{"session_id": into.ID, "reason": "merged"}, events.DeviceTopic(d)); err != nil {
				return err
			}
		}
		out = sessionView(into, intoTable.Number)
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "session.merged", Entity: "table_session", EntityID: into.ID,
			After: map[string]any{"from_session_id": from.ID, "from_table_id": fromTable.ID, "round_offset": offset, "devices": len(moved)}})
	})
	return out, err
}

// ---------------------------------------------------------------- call waiter / request bill (C-42)

type ServiceRequestView struct {
	ID          uuid.UUID `json:"id"`
	Kind        string    `json:"kind"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
	SessionID   uuid.UUID `json:"session_id"`
	TableNumber string    `json:"table_number,omitempty"`
}

type ServiceRequestInput struct {
	Kind string `json:"kind" validate:"required,oneof=call_waiter bill"`
}

func serviceRequestView(r dbgen.ServiceRequest, table string) ServiceRequestView {
	return ServiceRequestView{ID: r.ID, Kind: r.Kind, Status: r.Status, CreatedAt: r.CreatedAt, SessionID: r.SessionID, TableNumber: table}
}

func emitSessionStatus(ctx context.Context, q *dbgen.Queries, sess dbgen.TableSession) error {
	return events.Emit(ctx, q, sess.OutletID, "session.status_changed",
		map[string]any{"session_id": sess.ID, "table_id": sess.TableID, "status": sess.Status},
		events.StaffTopic(sess.OutletID), events.SessionTopic(sess.ID))
}

// RequestService is a guest's Call waiter / Request bill (C-42). Taps within 60 s are merged into
// the open request (merged = true). Request bill also pauses guest ordering (section 4).
func (s *Service) RequestService(ctx context.Context, outletID, sessionID, deviceID uuid.UUID, in ServiceRequestInput) (ServiceRequestView, bool, error) {
	var out ServiceRequestView
	merged := false
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		sess, err := q.GetSessionForUpdate(ctx, dbgen.GetSessionForUpdateParams{OutletID: outletID, ID: sessionID})
		if err != nil {
			return notFound("session", err)
		}
		sd, err := Membership(ctx, q, sessionID, deviceID)
		if err != nil {
			return err
		}
		if sd.VerifiedAt == nil {
			return httpx.Forbidden("Enter the table PIN first")
		}
		if sess.Status == SessionClosed {
			return httpx.Conflict("session_closed", "This table's session has ended")
		}
		number := tableNumber(ctx, q, outletID, sess.TableID)
		if prev, err := q.RecentOpenServiceRequest(ctx, dbgen.RecentOpenServiceRequestParams{SessionID: sessionID, Kind: in.Kind}); err == nil {
			out, merged = serviceRequestView(prev, number), true
			return nil
		} else if !db.IsNotFound(err) {
			return err
		}
		r, err := q.InsertServiceRequest(ctx, dbgen.InsertServiceRequestParams{OutletID: outletID, SessionID: sessionID, Kind: in.Kind})
		if err != nil {
			return err
		}
		out = serviceRequestView(r, number)
		if in.Kind == "bill" && sess.Status == SessionActive {
			if sess, err = q.SetSessionStatus(ctx, dbgen.SetSessionStatusParams{ID: sessionID, Status: SessionBillRequested}); err != nil {
				return err
			}
			if err := emitSessionStatus(ctx, q, sess); err != nil {
				return err
			}
		}
		if err := events.Emit(ctx, q, outletID, "service_request.created",
			map[string]any{"request": out, "table_id": sess.TableID}, events.StaffTopic(outletID), events.SessionTopic(sessionID)); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "service_request.created", Entity: "service_request", EntityID: r.ID,
			After: map[string]any{"kind": in.Kind, "session_id": sessionID}})
	})
	return out, merged, err
}

// ResolveServiceRequest: the waiter attended to it.
func (s *Service) ResolveServiceRequest(ctx context.Context, outletID, id uuid.UUID) (ServiceRequestView, error) {
	actor := staffID(ctx)
	var out ServiceRequestView
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		r, err := q.GetServiceRequestForUpdate(ctx, dbgen.GetServiceRequestForUpdateParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("request", err)
		}
		if r.Status == "resolved" {
			out = serviceRequestView(r, "")
			return nil
		}
		if r, err = q.ResolveServiceRequest(ctx, dbgen.ResolveServiceRequestParams{ID: id, ResolvedBy: &actor}); err != nil {
			return err
		}
		out = serviceRequestView(r, "")
		if err := events.Emit(ctx, q, outletID, "service_request.resolved", map[string]any{"request": out},
			events.StaffTopic(outletID), events.SessionTopic(r.SessionID)); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "service_request.resolved", Entity: "service_request", EntityID: id})
	})
	return out, err
}

type BillRequestInput struct {
	Requested *bool `json:"requested" validate:"required"`
}

// SetBillRequested lets the waiter move a session active ↔ bill_requested (section 4). Resuming
// lets the guests order again and clears the open bill request.
func (s *Service) SetBillRequested(ctx context.Context, outletID, sessionID uuid.UUID, requested bool) (SessionView, error) {
	actor := staffID(ctx)
	var out SessionView
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		sess, err := q.GetSessionForUpdate(ctx, dbgen.GetSessionForUpdateParams{OutletID: outletID, ID: sessionID})
		if err != nil {
			return notFound("session", err)
		}
		want := SessionActive
		if requested {
			want = SessionBillRequested
		}
		switch {
		case sess.Status == SessionClosed:
			return httpx.Conflict("session_closed", "The session is closed")
		case sess.Status == want:
		default:
			if sess, err = q.SetSessionStatus(ctx, dbgen.SetSessionStatusParams{ID: sessionID, Status: want}); err != nil {
				return err
			}
			if !requested {
				kind := "bill"
				if _, err := q.ResolveSessionServiceRequests(ctx, dbgen.ResolveSessionServiceRequestsParams{SessionID: sessionID, ResolvedBy: &actor, Kind: &kind}); err != nil {
					return err
				}
			}
			if err := emitSessionStatus(ctx, q, sess); err != nil {
				return err
			}
			if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "session." + want, Entity: "table_session", EntityID: sessionID}); err != nil {
				return err
			}
		}
		out = sessionView(sess, tableNumber(ctx, q, outletID, sess.TableID))
		return nil
	})
	return out, err
}
