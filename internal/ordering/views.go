package ordering

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/billing/calc"
	"github.com/aswineetripathy/cronphi/internal/floor"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/outlet"
)

type ItemView struct {
	ID          uuid.UUID        `json:"id"`
	MenuItemID  uuid.UUID        `json:"menu_item_id"`
	Name        string           `json:"name"`
	Qty         int32            `json:"qty"`
	UnitPrice   int64            `json:"unit_price"`
	Modifiers   []PricedModifier `json:"modifiers"`
	Note        string           `json:"note"`
	Tags        []string         `json:"tags"`
	Status      string           `json:"status"`
	LineTotal   int64            `json:"line_total"`
	PrepMinutes int32            `json:"prep_minutes"`
	VoidReason  *string          `json:"void_reason,omitempty"`
	SentAt      *time.Time       `json:"sent_at,omitempty"`
	PreparingAt *time.Time       `json:"preparing_at,omitempty"`
	ReadyAt     *time.Time       `json:"ready_at,omitempty"`
	ServedAt    *time.Time       `json:"served_at,omitempty"`
	VoidedAt    *time.Time       `json:"voided_at,omitempty"`
}

type OrderView struct {
	ID             uuid.UUID  `json:"id"`
	SessionID      uuid.UUID  `json:"session_id"`
	TableID        uuid.UUID  `json:"table_id"`
	TableNumber    string     `json:"table_number"`
	PartySize      int32      `json:"party_size"`
	RoundNo        *int32     `json:"round_no"`
	Source         string     `json:"source"`
	Status         string     `json:"status"`
	PlacedByDevice *uuid.UUID `json:"placed_by_device,omitempty"`
	PlacedByStaff  *uuid.UUID `json:"placed_by_staff,omitempty"`
	// FirstFromDevice tags the first round from each guest device (10.5, overheard PIN).
	FirstFromDevice bool       `json:"first_from_device"`
	AddOn           bool       `json:"add_on"`
	Allergies       *string    `json:"allergies"`
	AllergyAckAt    *time.Time `json:"allergy_ack_at"`
	CreatedAt       time.Time  `json:"created_at"`
	ConfirmedAt     *time.Time `json:"confirmed_at"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	// Tags are dietary preferences for the whole round (C-24).
	Tags []string `json:"tags"`
	// DecidedAt and RejectReason: the waiter's decision on a round placed after Request bill (B-04).
	DecidedAt    *time.Time `json:"decided_at,omitempty"`
	RejectReason *string    `json:"reject_reason,omitempty"`
	Items        []ItemView `json:"items"`
}

// sessionData is everything about a session's orders, loaded once and shared by order views and the bill.
type sessionData struct {
	sess      dbgen.TableSession
	table     dbgen.DiningTable
	orders    []dbgen.Order
	items     map[uuid.UUID][]dbgen.OrderItem // order id → items
	modifiers map[uuid.UUID][]dbgen.OrderItemModifier
	taxNames  map[uuid.UUID]string
	discounts []dbgen.Discount
	paid      int64
	rounding  calc.Rounding
}

func loadSessionData(ctx context.Context, q *dbgen.Queries, outletID, sessionID uuid.UUID) (*sessionData, error) {
	sess, err := q.GetSession(ctx, dbgen.GetSessionParams{OutletID: outletID, ID: sessionID})
	if err != nil {
		return nil, err
	}
	d := &sessionData{sess: sess, items: map[uuid.UUID][]dbgen.OrderItem{}, modifiers: map[uuid.UUID][]dbgen.OrderItemModifier{}, taxNames: map[uuid.UUID]string{}}
	if d.table, err = q.GetTable(ctx, dbgen.GetTableParams{OutletID: outletID, ID: sess.TableID}); err != nil {
		// Archived tables still own their history.
		d.table = dbgen.DiningTable{ID: sess.TableID}
	}
	if d.orders, err = q.ListSessionOrders(ctx, sessionID); err != nil {
		return nil, err
	}
	items, err := q.ListOrderItemsForSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		d.items[it.OrderID] = append(d.items[it.OrderID], it)
	}
	mods, err := q.ListOrderItemModifiersForSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	for _, m := range mods {
		d.modifiers[m.OrderItemID] = append(d.modifiers[m.OrderItemID], m)
	}
	names, err := q.ListTaxClassNames(ctx, outletID)
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		d.taxNames[n.ID] = n.Name
	}
	if d.discounts, err = q.ListSessionDiscounts(ctx, sessionID); err != nil {
		return nil, err
	}
	if d.paid, err = q.SumSessionPayments(ctx, sessionID); err != nil {
		return nil, err
	}
	st, err := floor.Settings(ctx, q, outletID)
	if err != nil {
		return nil, err
	}
	d.rounding = roundingOf(st)
	return d, nil
}

func roundingOf(st outlet.Settings) calc.Rounding {
	if st.Rounding == string(calc.RoundNone) {
		return calc.RoundNone
	}
	return calc.RoundNearestRupee
}

func billed(status string) bool { return status == "confirmed" || status == "completed" }

func (d *sessionData) orderView(o dbgen.Order) OrderView {
	v := OrderView{
		ID: o.ID, SessionID: o.SessionID, TableID: d.table.ID, TableNumber: d.table.Number, PartySize: d.sess.PartySize,
		RoundNo: o.RoundNo, Source: o.Source, Status: o.Status, PlacedByDevice: o.PlacedByDevice, PlacedByStaff: o.PlacedByStaff,
		AllergyAckAt: o.AllergyAckAt, CreatedAt: o.CreatedAt, ConfirmedAt: o.ConfirmedAt, ExpiresAt: o.ExpiresAt, Items: []ItemView{},
		AddOn: o.RoundNo != nil && *o.RoundNo > 1, Tags: nonNil(o.Tags), DecidedAt: o.DecidedAt, RejectReason: o.RejectReason,
	}
	if billed(o.Status) {
		if t := floor.AllergyText(o.AllergiesSnapshot); t != "" {
			v.Allergies = &t
		}
	}
	if o.PlacedByDevice != nil && o.RoundNo != nil {
		first := true
		for _, other := range d.orders {
			if other.ID != o.ID && billed(other.Status) && other.PlacedByDevice != nil && *other.PlacedByDevice == *o.PlacedByDevice &&
				other.RoundNo != nil && *other.RoundNo < *o.RoundNo {
				first = false
				break
			}
		}
		v.FirstFromDevice = first
	}
	for _, it := range d.items[o.ID] {
		iv := ItemView{ID: it.ID, MenuItemID: it.MenuItemID, Name: it.NameSnapshot, Qty: it.Qty, UnitPrice: it.UnitPrice, Note: it.Note, Tags: nonNil(it.Tags),
			Status: it.Status, PrepMinutes: it.PrepMinutesSnapshot, VoidReason: it.VoidReason, SentAt: it.SentAt, PreparingAt: it.PreparingAt,
			ReadyAt: it.ReadyAt, ServedAt: it.ServedAt, VoidedAt: it.VoidedAt, Modifiers: []PricedModifier{}}
		var deltas int64
		for _, m := range d.modifiers[it.ID] {
			iv.Modifiers = append(iv.Modifiers, PricedModifier{ModifierID: m.ModifierID, Name: m.NameSnapshot, PriceDelta: m.PriceDelta})
			deltas += m.PriceDelta
		}
		if it.Status != "voided" {
			iv.LineTotal = calc.LineTotal(it.UnitPrice, deltas, it.Qty)
		}
		v.Items = append(v.Items, iv)
	}
	return v
}

// bill computes the running bill from confirmed rounds only (8.1 rule 1).
func (d *sessionData) bill() calc.Bill {
	var lines []calc.Line
	for _, o := range d.orders {
		if !billed(o.Status) {
			continue
		}
		round := int32(0)
		if o.RoundNo != nil {
			round = *o.RoundNo
		}
		for _, it := range d.items[o.ID] {
			l := calc.Line{OrderItemID: it.ID, RoundNo: round, Name: it.NameSnapshot, Qty: it.Qty, UnitPrice: it.UnitPrice,
				TaxClassID: it.TaxClassID, TaxClass: d.taxNames[it.TaxClassID], TaxRateBP: it.TaxRateBp, Voided: it.Status == "voided"}
			if it.VoidReason != nil {
				l.VoidReason = *it.VoidReason
			}
			for _, m := range d.modifiers[it.ID] {
				l.ModifierTotal += m.PriceDelta
				l.Modifiers = append(l.Modifiers, m.NameSnapshot)
			}
			lines = append(lines, l)
		}
	}
	ds := make([]calc.Discount, len(d.discounts))
	for i, x := range d.discounts {
		ds[i] = calc.Discount{ID: x.ID, Kind: x.Kind, Value: x.Value, Reason: x.Reason}
	}
	return calc.Compute(lines, ds, d.paid, d.rounding)
}

// rounds returns confirmed/completed orders oldest round first, and separately those not in the
// kitchen: waiting for a PIN or for approval, or rejected (expired ones are left out).
func (d *sessionData) rounds() (rounds, waiting []OrderView) {
	rounds, waiting = []OrderView{}, []OrderView{}
	for _, o := range d.orders {
		switch {
		case billed(o.Status):
			rounds = append(rounds, d.orderView(o))
		case o.Status == "pending_pin", o.Status == "pending_approval", o.Status == "rejected":
			waiting = append(waiting, d.orderView(o))
		}
	}
	return rounds, waiting
}

func (d *sessionData) find(id uuid.UUID) (dbgen.Order, bool) {
	for _, o := range d.orders {
		if o.ID == id {
			return o, true
		}
	}
	return dbgen.Order{}, false
}

// BillTotals is the bill.updated payload.
type BillTotals struct {
	SessionID     uuid.UUID `json:"session_id"`
	Subtotal      int64     `json:"subtotal"`
	DiscountTotal int64     `json:"discount_total"`
	TaxTotal      int64     `json:"tax_total"`
	RoundOff      int64     `json:"round_off"`
	GrandTotal    int64     `json:"grand_total"`
	Paid          int64     `json:"paid"`
	Balance       int64     `json:"balance"`
}

func totals(sessionID uuid.UUID, b calc.Bill) BillTotals {
	return BillTotals{SessionID: sessionID, Subtotal: b.Subtotal, DiscountTotal: b.DiscountTotal, TaxTotal: b.TaxTotal,
		RoundOff: b.RoundOff, GrandTotal: b.GrandTotal, Paid: b.Paid, Balance: b.Balance}
}
