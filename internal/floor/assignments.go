package floor

// W-36: tables are assigned to waiters at shift start; the floor's "My tables" filter (W-04) uses
// it. A manager assigns any table to any waiter or manager; a waiter can take tables for
// themselves and give up their own.

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/audit"
	"github.com/aswineetripathy/cronphi/internal/events"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

type FloorStaff struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Roles []string  `json:"roles"`
}

// FloorStaffList is who tables can be assigned to.
func (s *Service) FloorStaffList(ctx context.Context, outletID uuid.UUID) ([]FloorStaff, error) {
	rows, err := s.db.Q().ListFloorStaff(ctx, outletID)
	if err != nil {
		return nil, err
	}
	out := make([]FloorStaff, len(rows))
	for i, r := range rows {
		out[i] = FloorStaff{ID: r.ID, Name: r.Name, Roles: r.Roles}
	}
	return out, nil
}

type AssignInput struct {
	TableIDs []uuid.UUID `json:"table_ids" validate:"required,min=1,max=500,unique"`
	// StaffID nil unassigns.
	StaffID *uuid.UUID `json:"staff_id"`
}

// Assign sets (or clears) the waiter for the given tables.
func (s *Service) Assign(ctx context.Context, p *identity.Principal, in AssignInput) error {
	manager := p.HasRole(identity.RoleManager)
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		n, err := q.CountOutletTables(ctx, dbgen.CountOutletTablesParams{OutletID: p.OutletID, TableIds: in.TableIDs})
		if err != nil {
			return err
		}
		if int(n) != len(in.TableIDs) {
			return httpx.NotFound("table")
		}
		var name string
		if in.StaffID != nil {
			if !manager && *in.StaffID != p.StaffID {
				return httpx.Forbidden("Only a manager can assign tables to someone else")
			}
			st, err := q.GetFloorStaff(ctx, dbgen.GetFloorStaffParams{OutletID: p.OutletID, ID: *in.StaffID})
			if err != nil {
				return httpx.FieldError("staff_id", "must be an active waiter or manager")
			}
			name = st.Name
		}
		cur, err := q.ListAssignmentsForUpdate(ctx, dbgen.ListAssignmentsForUpdateParams{OutletID: p.OutletID, TableIds: in.TableIDs})
		if err != nil {
			return err
		}
		if !manager {
			// A waiter can't take a table from a colleague or give up someone else's.
			for _, c := range cur {
				if c.StaffID != p.StaffID {
					return httpx.Conflict("assigned_to_other", "One of these tables is assigned to someone else; ask a manager")
				}
			}
		}
		prev := map[uuid.UUID]uuid.UUID{}
		for _, c := range cur {
			prev[c.TableID] = c.StaffID
		}
		for _, t := range in.TableIDs {
			if in.StaffID == nil {
				if err := q.DeleteAssignment(ctx, dbgen.DeleteAssignmentParams{OutletID: p.OutletID, TableID: t}); err != nil {
					return err
				}
			} else if err := q.UpsertAssignment(ctx, dbgen.UpsertAssignmentParams{OutletID: p.OutletID, TableID: t, StaffID: *in.StaffID, AssignedBy: &p.StaffID}); err != nil {
				return err
			}
			// One entry per table, so the audit log's table filter finds it (A-08).
			var before any
			if old, ok := prev[t]; ok {
				before = map[string]any{"staff_id": old}
			}
			if err := audit.Record(ctx, q, audit.Entry{OutletID: p.OutletID, Action: "table.assigned", Entity: "dining_table", EntityID: t,
				Before: before, After: map[string]any{"staff_id": in.StaffID, "staff_name": name}}); err != nil {
				return err
			}
		}
		return events.Emit(ctx, q, p.OutletID, "tables.assigned",
			map[string]any{"table_ids": in.TableIDs, "staff_id": in.StaffID, "staff_name": name}, events.StaffTopic(p.OutletID))
	})
}

// ClearAssignments starts a new shift: every table unassigned (managers only).
func (s *Service) ClearAssignments(ctx context.Context, p *identity.Principal) (int64, error) {
	var n int64
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		var err error
		if n, err = q.DeleteAllAssignments(ctx, p.OutletID); err != nil {
			return err
		}
		if err := events.Emit(ctx, q, p.OutletID, "tables.assigned", map[string]any{"cleared": true}, events.StaffTopic(p.OutletID)); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: p.OutletID, Action: "tables.assignments_cleared", Entity: "outlet", EntityID: p.OutletID,
			After: map[string]any{"tables": n}})
	})
	return n, err
}

// ---------------------------------------------------------------- HTTP

func (h *Handlers) registerAssignments(mux *http.ServeMux) {
	floorStaff := identity.Staff(identity.RoleWaiter, identity.RoleManager)
	mux.Handle("GET /api/v1/staff/floor-staff", identity.Guard(floorStaff, h.floorStaff))
	mux.Handle("POST /api/v1/staff/assignments", identity.Guard(floorStaff, h.assign))
	mux.Handle("POST /api/v1/staff/assignments/clear", identity.Guard(identity.Staff(identity.RoleManager), h.clearAssignments))
}

func (h *Handlers) floorStaff(w http.ResponseWriter, r *http.Request) error {
	out, err := h.svc.FloorStaffList(r.Context(), outletID(r))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"staff": out})
	return nil
}

func (h *Handlers) assign(w http.ResponseWriter, r *http.Request) error {
	var in AssignInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if err := h.svc.Assign(r.Context(), identity.FromContext(r.Context()), in); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handlers) clearAssignments(w http.ResponseWriter, r *http.Request) error {
	n, err := h.svc.ClearAssignments(r.Context(), identity.FromContext(r.Context()))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"cleared": n})
	return nil
}
