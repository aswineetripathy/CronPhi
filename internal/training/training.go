// Package training is staff training mode (PRD 11.1 phase 3). Practice happens in a separate
// training outlet that mirrors a live outlet's menu and floor. Every table in the system is
// outlet-scoped, so practice orders, tickets and bills can never reach the live kitchen, floor or
// bill numbers. A reset archives the previous training outlet (its trainee logins and devices stop
// working) and creates a fresh one.
package training

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/audit"
	"github.com/aswineetripathy/cronphi/internal/auth"
	"github.com/aswineetripathy/cronphi/internal/floor"
	"github.com/aswineetripathy/cronphi/internal/platform/crypto"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
	"github.com/aswineetripathy/cronphi/internal/platform/outlet"
)

// Trainee logins (phone + PIN), scoped to the training outlet.
const (
	TraineeWaiterPhone  = "0000000001"
	TraineeManagerPhone = "0000000002"
)

type Service struct {
	db    *db.DB
	floor *floor.Service
}

func NewService(d *db.DB, f *floor.Service) *Service { return &Service{db: d, floor: f} }

type Login struct {
	Phone string `json:"phone"`
	PIN   string `json:"pin,omitempty"`
}

type TableLink struct {
	Number string `json:"number"`
	QRURL  string `json:"qr_url"`
}

// Info describes the current training outlet. Secrets are only present right after a reset.
type Info struct {
	OutletID  uuid.UUID   `json:"outlet_id"`
	Name      string      `json:"name"`
	CreatedAt time.Time   `json:"created_at"`
	Waiter    Login       `json:"waiter"`
	Manager   Login       `json:"manager"`
	KDSToken  string      `json:"kds_token,omitempty"`
	Tables    []TableLink `json:"tables"`
}

func (s *Service) tables(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID) ([]TableLink, error) {
	rows, err := q.ListTables(ctx, outletID)
	if err != nil {
		return nil, err
	}
	out := make([]TableLink, len(rows))
	for i, t := range rows {
		out[i] = TableLink{Number: t.Number, QRURL: s.floor.QRURL("", t.QrCode)}
	}
	return out, nil
}

func liveOutlet(ctx context.Context, q *dbgen.Queries, id uuid.UUID) (dbgen.Outlet, error) {
	o, err := q.GetOutlet(ctx, id)
	if err != nil {
		return o, err
	}
	if o.Kind != "live" {
		return o, httpx.Conflict("training_outlet", "This is already the training outlet; reset it from the live outlet")
	}
	return o, nil
}

// Current returns the live outlet's training outlet, without secrets.
func (s *Service) Current(ctx context.Context, liveID uuid.UUID) (Info, error) {
	q := s.db.Q()
	if _, err := liveOutlet(ctx, q, liveID); err != nil {
		return Info{}, err
	}
	t, err := q.GetActiveTrainingOutlet(ctx, &liveID)
	if db.IsNotFound(err) {
		return Info{}, httpx.NotFound("training outlet")
	}
	if err != nil {
		return Info{}, err
	}
	tables, err := s.tables(ctx, q, t.ID)
	if err != nil {
		return Info{}, err
	}
	return Info{OutletID: t.ID, Name: t.Name, CreatedAt: t.CreatedAt, Waiter: Login{Phone: TraineeWaiterPhone},
		Manager: Login{Phone: TraineeManagerPhone}, Tables: tables}, nil
}

// TrainingFor resolves the training outlet of a live outlet (for the "practice" login switch).
func (s *Service) TrainingFor(ctx context.Context, liveID uuid.UUID) (dbgen.Outlet, error) {
	t, err := s.db.Q().GetActiveTrainingOutlet(ctx, &liveID)
	if db.IsNotFound(err) {
		return t, httpx.NotFound("training outlet")
	}
	return t, err
}

// Reset archives the current training outlet and creates a fresh copy of the live menu and floor,
// with trainee waiter and manager logins and a training KDS token (shown once).
func (s *Service) Reset(ctx context.Context, liveID uuid.UUID) (Info, error) {
	var out Info
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		live, err := q.GetOutletForUpdate(ctx, liveID) // serialises concurrent resets
		if err != nil {
			return err
		}
		if live.Kind != "live" {
			return httpx.Conflict("training_outlet", "This is already the training outlet; reset it from the live outlet")
		}
		old, err := q.ArchiveTrainingOutlets(ctx, &liveID)
		if err != nil {
			return err
		}
		for _, id := range old {
			// The old trainees and devices stop working at once.
			if err := q.DeactivateOutletStaff(ctx, id); err != nil {
				return err
			}
			if err := q.RevokeOutletDevices(ctx, id); err != nil {
				return err
			}
			if err := q.RevokeOutletRefreshTokens(ctx, id); err != nil {
				return err
			}
		}
		t, err := q.CreateTrainingOutlet(ctx, dbgen.CreateTrainingOutletParams{
			Name: live.Name + " (Training)", Currency: live.Currency, Timezone: live.Timezone, Settings: live.Settings, ParentID: &liveID,
		})
		if err != nil {
			return err
		}
		if err := copyMenu(ctx, q, liveID, t.ID); err != nil {
			return err
		}
		if err := copyFloor(ctx, q, liveID, t.ID); err != nil {
			return err
		}

		out = Info{OutletID: t.ID, Name: t.Name, CreatedAt: t.CreatedAt}
		for _, who := range []struct {
			name, phone string
			roles       []string
			dst         *Login
		}{
			{"Trainee waiter", TraineeWaiterPhone, []string{identity.RoleWaiter}, &out.Waiter},
			{"Trainee manager", TraineeManagerPhone, []string{identity.RoleManager}, &out.Manager},
		} {
			pin, err := crypto.RandomDigits(6)
			if err != nil {
				return err
			}
			h, err := crypto.HashSecret(pin)
			if err != nil {
				return err
			}
			phone := who.phone
			if _, err := q.CreateStaff(ctx, dbgen.CreateStaffParams{OutletID: t.ID, Name: who.name, Phone: &phone, PinHash: &h, Roles: who.roles}); err != nil {
				return err
			}
			*who.dst = Login{Phone: phone, PIN: pin}
		}
		token, err := crypto.NewToken(auth.DeviceTokenPrefix)
		if err != nil {
			return err
		}
		if _, err := q.CreateDevice(ctx, dbgen.CreateDeviceParams{OutletID: t.ID, Kind: identity.DeviceKDS, Name: "Training kitchen screen", TokenHash: crypto.HashToken(token)}); err != nil {
			return err
		}
		out.KDSToken = token
		if out.Tables, err = s.tables(ctx, q, t.ID); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: liveID, Action: "training.reset", Entity: "outlet", EntityID: t.ID,
			After: map[string]any{"training_outlet_id": t.ID, "archived": old}})
	})
	return out, err
}

// copyMenu copies tax classes, categories, items, modifier groups and modifiers (live rows only).
func copyMenu(ctx context.Context, q *dbgen.Queries, from, to uuid.UUID) error {
	tax := map[uuid.UUID]uuid.UUID{}
	tcs, err := q.ListTaxClasses(ctx, from)
	if err != nil {
		return err
	}
	for _, x := range tcs {
		n, err := q.CreateTaxClass(ctx, dbgen.CreateTaxClassParams{OutletID: to, Name: x.Name, RateBp: x.RateBp})
		if err != nil {
			return err
		}
		tax[x.ID] = n.ID
	}
	cats := map[uuid.UUID]uuid.UUID{}
	cs, err := q.ListCategories(ctx, from)
	if err != nil {
		return err
	}
	for _, c := range cs {
		n, err := q.CreateCategory(ctx, dbgen.CreateCategoryParams{OutletID: to, Name: c.Name, Sort: c.Sort, AvailableFrom: c.AvailableFrom, AvailableTo: c.AvailableTo})
		if err != nil {
			return err
		}
		cats[c.ID] = n.ID
	}
	items := map[uuid.UUID]uuid.UUID{}
	its, err := q.ListItems(ctx, from)
	if err != nil {
		return err
	}
	for _, it := range its {
		n, err := q.CreateItem(ctx, dbgen.CreateItemParams{
			OutletID: to, CategoryID: cats[it.CategoryID], Name: it.Name, Description: it.Description, Price: it.Price,
			TaxClassID: tax[it.TaxClassID], Diet: it.Diet, SpiceLevel: it.SpiceLevel, PrepMinutes: it.PrepMinutes,
			ImageUrl: it.ImageUrl, Available: it.Available, Sort: it.Sort,
		})
		if err != nil {
			return fmt.Errorf("copy item %s: %w", it.Name, err)
		}
		items[it.ID] = n.ID
	}
	groups := map[uuid.UUID]uuid.UUID{}
	gs, err := q.ListModifierGroups(ctx, from)
	if err != nil {
		return err
	}
	for _, g := range gs {
		itemID, ok := items[g.ItemID]
		if !ok {
			continue // group of an archived item
		}
		n, err := q.CreateModifierGroup(ctx, dbgen.CreateModifierGroupParams{OutletID: to, ItemID: itemID, Name: g.Name, MinSelect: g.MinSelect, MaxSelect: g.MaxSelect, Sort: g.Sort})
		if err != nil {
			return err
		}
		groups[g.ID] = n.ID
	}
	ms, err := q.ListModifiers(ctx, from)
	if err != nil {
		return err
	}
	for _, m := range ms {
		gid, ok := groups[m.GroupID]
		if !ok {
			continue
		}
		if _, err := q.CreateModifier(ctx, dbgen.CreateModifierParams{OutletID: to, GroupID: gid, Name: m.Name, PriceDelta: m.PriceDelta, Available: m.Available, Sort: m.Sort}); err != nil {
			return err
		}
	}
	return nil
}

// copyFloor copies areas and tables; training tables get their own QR codes.
func copyFloor(ctx context.Context, q *dbgen.Queries, from, to uuid.UUID) error {
	areas := map[uuid.UUID]uuid.UUID{}
	as, err := q.ListAreas(ctx, from)
	if err != nil {
		return err
	}
	for _, a := range as {
		n, err := q.CreateArea(ctx, dbgen.CreateAreaParams{OutletID: to, Name: a.Name, Sort: a.Sort})
		if err != nil {
			return err
		}
		areas[a.ID] = n.ID
	}
	ts, err := q.ListTables(ctx, from)
	if err != nil {
		return err
	}
	for _, t := range ts {
		code, err := crypto.RandomAlnum(floor.QRCodeLength)
		if err != nil {
			return err
		}
		if _, err := q.CreateTable(ctx, dbgen.CreateTableParams{OutletID: to, Number: t.Number, AreaID: areas[t.AreaID], Capacity: t.Capacity, QrCode: code}); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------- HTTP

type Handlers struct{ svc *Service }

func NewHandlers(s *Service) *Handlers { return &Handlers{svc: s} }

func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/admin/training", identity.Guard(identity.Admin(), h.current))
	mux.Handle("POST /api/v1/admin/training/reset", identity.Guard(identity.Admin(), h.reset))
	mux.Handle("GET /api/v1/staff/auth/training", httpx.HandlerFunc(h.forLogin))
	mux.Handle("GET /api/v1/outlet", identity.Guard(identity.AnyOf(identity.Staff(), identity.KDS(), identity.Guest()), h.outlet))
}

func (h *Handlers) current(w http.ResponseWriter, r *http.Request) error {
	info, err := h.svc.Current(r.Context(), identity.FromContext(r.Context()).OutletID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, info)
	return nil
}

func (h *Handlers) reset(w http.ResponseWriter, r *http.Request) error {
	info, err := h.svc.Reset(r.Context(), identity.FromContext(r.Context()).OutletID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, info)
	return nil
}

// forLogin lets the waiter app's "Practice in training mode" switch find the training outlet of the
// live outlet serving this host. It reveals only the outlet id and name.
func (h *Handlers) forLogin(w http.ResponseWriter, r *http.Request) error {
	live, err := outlet.Resolve(r.Context(), h.svc.db.Q(), r, nil)
	if err != nil {
		return err
	}
	t, err := h.svc.TrainingFor(r.Context(), live.ID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"outlet_id": t.ID, "name": t.Name})
	return nil
}

// outlet tells every app which outlet it is in, so training mode is always visible.
func (h *Handlers) outlet(w http.ResponseWriter, r *http.Request) error {
	o, err := h.svc.db.Q().GetOutlet(r.Context(), identity.FromContext(r.Context()).OutletID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": o.ID, "name": o.Name, "currency": o.Currency, "training": o.Kind == "training"})
	return nil
}
