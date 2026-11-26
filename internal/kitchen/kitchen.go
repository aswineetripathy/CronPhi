// Package kitchen serves the kitchen display (KDS): ticket queries, allergy acknowledgements,
// Start/Done and recall (PRD section 7). Item state rules live in the ordering module.
package kitchen

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/floor"
	"github.com/aswineetripathy/cronphi/internal/ordering"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

const (
	doneWindow  = 10 * time.Minute // Done column shows the last 10 minutes (K-09)
	voidWindow  = 60 * time.Second // a voided item stays struck through for 60 s (K-07)
	recallLimit = 20               // the last 20 done tickets can be reopened (K-08)
	lookback    = 24 * time.Hour
)

// Columns.
const (
	ColNew       = "new"
	ColPreparing = "preparing"
	ColDone      = "done"
	ColVoided    = "voided" // every item voided: shown for 60 s, then removed
)

type Modifier struct {
	Name string `json:"name"`
}

type Item struct {
	ID        uuid.UUID `json:"id"`
	Qty       int32     `json:"qty"`
	Name      string    `json:"name"`
	Modifiers []string  `json:"modifiers"`
	Note      string    `json:"note"`
	// Tags are the guest's dietary preferences for this line (C-24), e.g. "Jain".
	Tags        []string   `json:"tags"`
	Status      string     `json:"status"`
	PrepMinutes int32      `json:"prep_minutes"`
	VoidReason  *string    `json:"void_reason,omitempty"`
	VoidedAt    *time.Time `json:"voided_at,omitempty"`
	RecalledAt  *time.Time `json:"recalled_at,omitempty"`
}

type Ticket struct {
	OrderID     uuid.UUID `json:"order_id"`
	SessionID   uuid.UUID `json:"session_id"`
	TableNumber string    `json:"table_number"`
	RoundNo     int32     `json:"round_no"`
	PartySize   int32     `json:"party_size"`
	AddOn       bool      `json:"add_on"`
	// FollowsOrderID links an add-on to the table's earlier ticket still on screen (K-06).
	FollowsOrderID *uuid.UUID `json:"follows_order_id"`
	ConfirmedAt    time.Time  `json:"confirmed_at"`
	Column         string     `json:"column"`
	DoneAt         *time.Time `json:"done_at"`
	// TargetMinutes: the timer turns amber at this and red at 1.5× (K-05).
	TargetMinutes int32 `json:"target_minutes"`
	// Allergies exactly as the guest typed them (K-02); NeedsAck gates Start/Done (K-03).
	Allergies    *string    `json:"allergies"`
	NeedsAck     bool       `json:"needs_ack"`
	NewAllergy   bool       `json:"new_allergy"`
	AllergyAckAt *time.Time `json:"allergy_ack_at"`
	// Tags are dietary preferences for the whole round (C-24).
	Tags  []string `json:"tags"`
	Items []Item   `json:"items"`
}

type Board struct {
	Seq         int64     `json:"seq"`
	GeneratedAt time.Time `json:"generated_at"`
	Tickets     []Ticket  `json:"tickets"`
}

type Service struct {
	db     *db.DB
	orders *ordering.Service
}

func NewService(d *db.DB, o *ordering.Service) *Service { return &Service{db: d, orders: o} }

// Tickets returns the board (open tickets, the last 10 minutes of Done, fresh VOIDs) or, for
// recall, the last 20 done tickets, newest first. The cursor is read first so nothing is missed.
func (s *Service) Tickets(ctx context.Context, outletID uuid.UUID, recall bool) (Board, error) {
	q := s.db.Q()
	seq, err := q.MaxOutboxSeq(ctx)
	if err != nil {
		return Board{}, err
	}
	now := time.Now()
	rows, err := q.ListKitchenOrders(ctx, dbgen.ListKitchenOrdersParams{OutletID: outletID, Since: now.Add(-lookback)})
	if err != nil {
		return Board{}, err
	}
	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	items, err := q.ListItemsForOrders(ctx, ids)
	if err != nil {
		return Board{}, err
	}
	mods, err := q.ListModifiersForOrders(ctx, ids)
	if err != nil {
		return Board{}, err
	}
	modsByItem := map[uuid.UUID][]string{}
	for _, m := range mods {
		modsByItem[m.OrderItemID] = append(modsByItem[m.OrderItemID], m.NameSnapshot)
	}
	itemsByOrder := map[uuid.UUID][]dbgen.OrderItem{}
	for _, it := range items {
		itemsByOrder[it.OrderID] = append(itemsByOrder[it.OrderID], it)
	}

	all := make([]Ticket, 0, len(rows))
	for _, r := range rows {
		t := Ticket{OrderID: r.ID, SessionID: r.SessionID, TableNumber: r.TableNumber, PartySize: r.PartySize,
			ConfirmedAt: *r.ConfirmedAt, AllergyAckAt: r.AllergyAckAt, Items: []Item{}, Tags: orEmpty(r.Tags)}
		if r.RoundNo != nil {
			t.RoundNo = *r.RoundNo
			t.AddOn = *r.RoundNo > 1
		}
		if a := floor.AllergyText(r.AllergiesSnapshot); a != "" {
			t.Allergies = &a
			t.NeedsAck = r.AllergyAckAt == nil
			t.NewAllergy = r.AllergyChangedAt != nil && r.AllergyAckAt == nil
		}
		live, preparing, done := 0, 0, 0
		var doneAt, lastVoid time.Time
		for _, it := range itemsByOrder[r.ID] {
			if it.Status == ordering.ItemVoided {
				if it.VoidedAt != nil && it.VoidedAt.After(lastVoid) {
					lastVoid = *it.VoidedAt
				}
				if it.VoidedAt == nil || now.Sub(*it.VoidedAt) > voidWindow {
					continue // gone from the ticket after 60 s
				}
			} else {
				live++
				t.TargetMinutes = max(t.TargetMinutes, it.PrepMinutesSnapshot)
				switch it.Status {
				case ordering.ItemPreparing:
					preparing++
				case ordering.ItemReady, ordering.ItemServed:
					preparing++
					done++
					if it.ReadyAt != nil && it.ReadyAt.After(doneAt) {
						doneAt = *it.ReadyAt
					} else if it.ServedAt != nil && it.ServedAt.After(doneAt) {
						doneAt = *it.ServedAt
					}
				}
			}
			t.Items = append(t.Items, Item{ID: it.ID, Qty: it.Qty, Name: it.NameSnapshot, Modifiers: orEmpty(modsByItem[it.ID]), Note: it.Note, Tags: orEmpty(it.Tags),
				Status: it.Status, PrepMinutes: it.PrepMinutesSnapshot, VoidReason: it.VoidReason, VoidedAt: it.VoidedAt, RecalledAt: it.RecalledAt})
		}
		switch {
		case live == 0:
			t.Column = ColVoided
			if now.Sub(lastVoid) > voidWindow {
				continue // a fully voided ticket is removed after 60 s
			}
		case done == live:
			t.Column = ColDone
			if doneAt.IsZero() {
				doneAt = t.ConfirmedAt
			}
			t.DoneAt = &doneAt
		case preparing > 0:
			t.Column = ColPreparing
		default:
			t.Column = ColNew
		}
		all = append(all, t)
	}

	var out []Ticket
	if recall {
		for _, t := range all {
			if t.Column == ColDone {
				out = append(out, t)
			}
		}
		slices.SortFunc(out, func(a, b Ticket) int { return b.DoneAt.Compare(*a.DoneAt) })
		if len(out) > recallLimit {
			out = out[:recallLimit]
		}
	} else {
		for _, t := range all {
			if t.Column == ColDone && now.Sub(*t.DoneAt) > doneWindow {
				continue
			}
			out = append(out, t)
		}
		// Link add-ons to the table's latest earlier ticket still on screen (K-06).
		for i := range out {
			for j := i - 1; j >= 0; j-- {
				if out[j].SessionID == out[i].SessionID && out[j].RoundNo < out[i].RoundNo {
					id := out[j].OrderID
					out[i].FollowsOrderID = &id
					break
				}
			}
		}
	}
	if out == nil {
		out = []Ticket{}
	}
	return Board{Seq: seq, GeneratedAt: now.UTC(), Tickets: out}, nil
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// Heartbeat marks the KDS device as on line so waiters can see "Kitchen screen offline" (10.5).
func (s *Service) Heartbeat(ctx context.Context, deviceID uuid.UUID) error {
	return s.db.Q().TouchDeviceNow(ctx, deviceID)
}

// ---------------------------------------------------------------- HTTP

type Handlers struct {
	svc    *Service
	orders *ordering.Service
}

func NewHandlers(s *Service, o *ordering.Service) *Handlers { return &Handlers{svc: s, orders: o} }

func (h *Handlers) Register(mux *http.ServeMux) {
	// The KDS device, or a staff login with the chef role (K-11 second screen, testing).
	kitchen := identity.AnyOf(identity.KDS(), identity.Staff(identity.RoleChef))
	mux.Handle("GET /api/v1/kds/tickets", identity.Guard(kitchen, h.tickets))
	mux.Handle("POST /api/v1/kds/orders/{id}/ack-allergy", identity.Guard(kitchen, h.ack))
	mux.Handle("POST /api/v1/kds/order-items/status", identity.Guard(kitchen, h.status))
	mux.Handle("POST /api/v1/kds/orders/{id}/recall", identity.Guard(kitchen, h.recall))
	mux.Handle("POST /api/v1/kds/heartbeat", identity.Guard(identity.KDS(), h.heartbeat))
}

func principal(r *http.Request) *identity.Principal { return identity.FromContext(r.Context()) }

func (h *Handlers) tickets(w http.ResponseWriter, r *http.Request) error {
	b, err := h.svc.Tickets(r.Context(), principal(r).OutletID, r.URL.Query().Get("view") == "recall")
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, b)
	return nil
}

func (h *Handlers) ack(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	if err := h.orders.AckAllergy(r.Context(), principal(r).OutletID, id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type statusRequest struct {
	ItemIDs []uuid.UUID `json:"item_ids" validate:"required,min=1,max=200"`
	Status  string      `json:"status" validate:"required,oneof=preparing ready"`
}

func (h *Handlers) status(w http.ResponseWriter, r *http.Request) error {
	var req statusRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if err := h.orders.SetKitchenStatus(r.Context(), principal(r).OutletID, req.ItemIDs, req.Status); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type recallRequest struct {
	Reason  string      `json:"reason" validate:"required,max=200"`
	ItemIDs []uuid.UUID `json:"item_ids" validate:"max=200"`
}

func (h *Handlers) recall(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var req recallRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if err := h.orders.Recall(r.Context(), principal(r).OutletID, id, req.ItemIDs, req.Reason); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handlers) heartbeat(w http.ResponseWriter, r *http.Request) error {
	if err := h.svc.Heartbeat(r.Context(), principal(r).DeviceID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
