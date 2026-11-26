package ordering

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/audit"
	"github.com/aswineetripathy/cronphi/internal/billing/calc"
	"github.com/aswineetripathy/cronphi/internal/events"
	"github.com/aswineetripathy/cronphi/internal/floor"
	"github.com/aswineetripathy/cronphi/internal/platform/crypto"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

// Item statuses (section 4).
const (
	ItemPending   = "pending"
	ItemSent      = "sent"
	ItemPreparing = "preparing"
	ItemReady     = "ready"
	ItemServed    = "served"
	ItemVoided    = "voided"
)

// SessionBill computes a session's bill as it stands, inside the caller's transaction.
func SessionBill(ctx context.Context, q *dbgen.Queries, outletID, sessionID uuid.UUID) (calc.Bill, error) {
	d, err := loadSessionData(ctx, q, outletID, sessionID)
	if err != nil {
		return calc.Bill{}, err
	}
	return d.bill(), nil
}

// EmitBillUpdated announces new totals to staff and the table (B-02).
func EmitBillUpdated(ctx context.Context, q *dbgen.Queries, outletID, sessionID uuid.UUID) error {
	b, err := SessionBill(ctx, q, outletID, sessionID)
	if err != nil {
		return err
	}
	return events.Emit(ctx, q, outletID, "bill.updated", totals(sessionID, b), events.StaffTopic(outletID), events.SessionTopic(sessionID))
}

// ---------------------------------------------------------------- locking

type lockedOrder struct {
	order dbgen.Order
	sess  dbgen.TableSession
	table string
	items []dbgen.OrderItem
}

// lockItems locks the orders (sorted) and then the items, so concurrent bulk updates from the KDS,
// waiters and the closing flow always take locks in the same order.
func lockItems(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]*lockedOrder, []dbgen.OrderItem, error) {
	ids = uniq(ids)
	if len(ids) == 0 {
		return nil, nil, httpx.FieldError("item_ids", "is required")
	}
	if len(ids) > 200 {
		return nil, nil, httpx.FieldError("item_ids", "at most 200 items at once")
	}
	// Find the orders without locking, then lock orders → items.
	unlocked, err := q.GetItemsByIDs(ctx, dbgen.GetItemsByIDsParams{OutletID: outletID, Ids: ids})
	if err != nil {
		return nil, nil, err
	}
	if len(unlocked) != len(ids) {
		return nil, nil, httpx.NotFound("order item")
	}
	var orderIDs []uuid.UUID
	for _, it := range unlocked {
		if !slices.Contains(orderIDs, it.OrderID) {
			orderIDs = append(orderIDs, it.OrderID)
		}
	}
	slices.SortFunc(orderIDs, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	orders := map[uuid.UUID]*lockedOrder{}
	for _, oid := range orderIDs {
		o, err := q.GetOrderForUpdate(ctx, dbgen.GetOrderForUpdateParams{OutletID: outletID, ID: oid})
		if err != nil {
			return nil, nil, err
		}
		sess, err := q.GetSession(ctx, dbgen.GetSessionParams{OutletID: outletID, ID: o.SessionID})
		if err != nil {
			return nil, nil, err
		}
		// A closed bill is final: no more Start/Done, serving or voiding on its dishes (a kitchen
		// screen that hadn't refreshed yet may still show the ticket for a moment).
		if sess.Status == floor.SessionClosed {
			return nil, nil, httpx.Conflict("session_closed", "This table's bill is closed")
		}
		lo := &lockedOrder{order: o, sess: sess}
		if t, err := q.GetTable(ctx, dbgen.GetTableParams{OutletID: outletID, ID: sess.TableID}); err == nil {
			lo.table = t.Number
		}
		orders[oid] = lo
	}
	items, err := q.LockItems(ctx, dbgen.LockItemsParams{OutletID: outletID, Ids: ids})
	if err != nil {
		return nil, nil, err
	}
	for _, it := range items {
		if _, ok := orders[it.OrderID]; !ok {
			return nil, nil, httpx.Conflict("retry", "The order changed; please retry")
		}
		orders[it.OrderID].items = append(orders[it.OrderID].items, it)
	}
	return orders, items, nil
}

func uniq(ids []uuid.UUID) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func invalidTransition(it dbgen.OrderItem, to string) error {
	return httpx.Conflict("invalid_transition", fmt.Sprintf("%s is %s and can't become %s", it.NameSnapshot, it.Status, to)).
		WithDetails(map[string]any{"item_id": it.ID, "from": it.Status, "to": to})
}

// NeedsAllergyAck reports whether a round's allergies still await a chef's acknowledgement (K-03).
func NeedsAllergyAck(o dbgen.Order) bool {
	return floor.AllergyText(o.AllergiesSnapshot) != "" && o.AllergyAckAt == nil
}

func itemEvent(lo *lockedOrder, ids []uuid.UUID, status string, extra map[string]any) map[string]any {
	p := map[string]any{"order_id": lo.order.ID, "session_id": lo.order.SessionID, "table_id": lo.sess.TableID,
		"table_number": lo.table, "item_ids": ids, "status": status}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func emitItems(ctx context.Context, q *dbgen.Queries, lo *lockedOrder, typ string, payload map[string]any) error {
	return events.Emit(ctx, q, lo.order.OutletID, typ, payload,
		events.StaffTopic(lo.order.OutletID), events.KitchenTopic(lo.order.OutletID), events.SessionTopic(lo.order.SessionID))
}

// completeIfDone moves a round to completed when every item is Served or Voided (section 4).
func completeIfDone(ctx context.Context, q *dbgen.Queries, lo *lockedOrder) error {
	o, err := q.CompleteOrderIfDone(ctx, lo.order.ID)
	if db.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	lo.order = o
	return emitItems(ctx, q, lo, "order.completed", map[string]any{"order_id": o.ID, "session_id": o.SessionID, "table_id": lo.sess.TableID})
}

// ---------------------------------------------------------------- kitchen: Start / Done (K-03, K-04)

// SetKitchenStatus moves items Sent → Preparing (Start) or Preparing → Ready (Done). Items already in
// the target status are left as they are (a double tap is harmless); anything else is a 409.
func (s *Service) SetKitchenStatus(ctx context.Context, outletID uuid.UUID, ids []uuid.UUID, to string) error {
	var from string
	switch to {
	case ItemPreparing:
		from = ItemSent
	case ItemReady:
		from = ItemPreparing
	default:
		return httpx.FieldError("status", "must be preparing or ready")
	}
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		orders, items, err := lockItems(ctx, q, outletID, ids)
		if err != nil {
			return err
		}
		for _, lo := range orders {
			if lo.order.Status != "confirmed" {
				return httpx.Conflict("invalid_transition", "This round is not open in the kitchen")
			}
			if NeedsAllergyAck(lo.order) {
				return httpx.Conflict("allergy_ack_required", "Acknowledge the allergy on this ticket first").
					WithDetails(map[string]any{"order_id": lo.order.ID})
			}
		}
		changed := map[uuid.UUID][]uuid.UUID{}
		var all []uuid.UUID
		for _, it := range items {
			switch it.Status {
			case to:
				continue
			case from:
				changed[it.OrderID] = append(changed[it.OrderID], it.ID)
				all = append(all, it.ID)
			default:
				return invalidTransition(it, to)
			}
		}
		if len(all) == 0 {
			return nil
		}
		if to == ItemPreparing {
			err = q.SetItemsPreparing(ctx, all)
		} else {
			err = q.SetItemsReady(ctx, all)
		}
		if err != nil {
			return err
		}
		for oid, ids := range changed {
			lo := orders[oid]
			var names []string
			for _, it := range lo.items {
				if slices.Contains(ids, it.ID) {
					names = append(names, fmt.Sprintf("%d × %s", it.Qty, it.NameSnapshot))
				}
			}
			// Ready items alert the waiter with sound (W-31): the payload names them.
			if err := emitItems(ctx, q, lo, "order_item.status_changed", itemEvent(lo, ids, to, map[string]any{"items": names})); err != nil {
				return err
			}
			if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "order_item." + to, Entity: "order", EntityID: oid,
				After: map[string]any{"item_ids": ids}}); err != nil {
				return err
			}
		}
		return nil
	})
}

// AckAllergy records that a chef read the ticket's allergies (K-03); the acknowledgement is logged.
func (s *Service) AckAllergy(ctx context.Context, outletID, orderID uuid.UUID) error {
	p := identity.FromContext(ctx)
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		o, err := q.GetOrderForUpdate(ctx, dbgen.GetOrderForUpdateParams{OutletID: outletID, ID: orderID})
		if err != nil {
			if db.IsNotFound(err) {
				return httpx.NotFound("order")
			}
			return err
		}
		if floor.AllergyText(o.AllergiesSnapshot) == "" {
			return httpx.Conflict("no_allergies", "This ticket has no allergies to acknowledge")
		}
		if o.AllergyAckAt != nil {
			return nil
		}
		var dev, staff *uuid.UUID
		if p.Kind == identity.KindDevice {
			dev = &p.DeviceID
		} else {
			staff = &p.StaffID
		}
		if o, err = q.AckAllergy(ctx, dbgen.AckAllergyParams{ID: orderID, AllergyAckBy: dev, AllergyAckByStaff: staff}); err != nil {
			return err
		}
		if err := events.Emit(ctx, q, outletID, "order.allergy_acknowledged",
			map[string]any{"order_id": o.ID, "session_id": o.SessionID, "by": p.ActorID(), "at": o.AllergyAckAt},
			events.StaffTopic(outletID), events.KitchenTopic(outletID)); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "order.allergy_acknowledged", Entity: "order", EntityID: o.ID})
	})
}

// Recall reopens a done round (dish sent back, K-08): its Ready/Served items return to Preparing,
// the waiter and guest are told, and the reason is logged.
func (s *Service) Recall(ctx context.Context, outletID, orderID uuid.UUID, itemIDs []uuid.UUID, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return httpx.FieldError("reason", "is required")
	}
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		o, err := q.GetOrderForUpdate(ctx, dbgen.GetOrderForUpdateParams{OutletID: outletID, ID: orderID})
		if err != nil {
			if db.IsNotFound(err) {
				return httpx.NotFound("order")
			}
			return err
		}
		sess, err := q.GetSession(ctx, dbgen.GetSessionParams{OutletID: outletID, ID: o.SessionID})
		if err != nil {
			return err
		}
		if sess.Status == floor.SessionClosed {
			return httpx.Conflict("session_closed", "The table's bill is closed")
		}
		if o.Status != "confirmed" && o.Status != "completed" {
			return httpx.Conflict("invalid_transition", "Only sent rounds can be recalled")
		}
		items, err := q.LockOrderItems(ctx, orderID)
		if err != nil {
			return err
		}
		var ids []uuid.UUID
		for _, it := range items {
			if len(itemIDs) > 0 && !slices.Contains(itemIDs, it.ID) {
				continue
			}
			switch it.Status {
			case ItemReady, ItemServed:
				ids = append(ids, it.ID)
			default:
				if len(itemIDs) > 0 {
					return invalidTransition(it, ItemPreparing)
				}
			}
		}
		if len(ids) == 0 {
			return httpx.Conflict("nothing_to_recall", "No ready or served items on this ticket")
		}
		if err := q.RecallItems(ctx, dbgen.RecallItemsParams{Ids: ids, Reason: &reason}); err != nil {
			return err
		}
		if err := q.ReopenOrder(ctx, orderID); err != nil {
			return err
		}
		lo := &lockedOrder{order: o, sess: sess, items: items}
		if t, err := q.GetTable(ctx, dbgen.GetTableParams{OutletID: outletID, ID: sess.TableID}); err == nil {
			lo.table = t.Number
		}
		if err := emitItems(ctx, q, lo, "order.recalled", itemEvent(lo, ids, ItemPreparing, map[string]any{"reason": reason})); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "order.recalled", Entity: "order", EntityID: orderID,
			After: map[string]any{"item_ids": ids, "reason": reason}})
	})
}

// ---------------------------------------------------------------- waiter: Served (W-31)

func (s *Service) Serve(ctx context.Context, outletID uuid.UUID, ids []uuid.UUID) error {
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		orders, items, err := lockItems(ctx, q, outletID, ids)
		if err != nil {
			return err
		}
		changed := map[uuid.UUID][]uuid.UUID{}
		var all []uuid.UUID
		for _, it := range items {
			switch it.Status {
			case ItemServed:
				continue
			case ItemReady:
				changed[it.OrderID] = append(changed[it.OrderID], it.ID)
				all = append(all, it.ID)
			default:
				return invalidTransition(it, ItemServed)
			}
		}
		if len(all) == 0 {
			return nil
		}
		if err := q.SetItemsServed(ctx, all); err != nil {
			return err
		}
		for oid, ids := range changed {
			lo := orders[oid]
			if err := emitItems(ctx, q, lo, "order_item.status_changed", itemEvent(lo, ids, ItemServed, nil)); err != nil {
				return err
			}
			if err := completeIfDone(ctx, q, lo); err != nil {
				return err
			}
			if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "order_item.served", Entity: "order", EntityID: oid,
				After: map[string]any{"item_ids": ids}}); err != nil {
				return err
			}
		}
		return nil
	})
}

// ---------------------------------------------------------------- void (W-33)

type Approval struct {
	ApproverID  *uuid.UUID `json:"approver_id"`
	ApproverPIN string     `json:"approver_pin" validate:"omitempty,len=6,numeric"`
}

var (
	ErrApprovalRequired = httpx.NewError(http.StatusForbidden, "manager_approval_required", "A manager must approve this")
	ErrApprovalFailed   = httpx.NewError(http.StatusForbidden, "approval_failed", "Manager approval failed")
)

const (
	approvalMaxFailures = 5
	approvalLockout     = 15 * time.Minute
)

// Approve returns the manager who approves a sensitive action: the actor if they are a manager,
// otherwise a manager who entered their staff PIN on this device. Wrong PINs count towards that
// manager's login lockout.
func Approve(ctx context.Context, d *db.DB, outletID uuid.UUID, a Approval) (uuid.UUID, error) {
	p := identity.FromContext(ctx)
	if p != nil && p.HasRole(identity.RoleManager) {
		return p.StaffID, nil
	}
	if a.ApproverID == nil || a.ApproverPIN == "" {
		return uuid.Nil, ErrApprovalRequired
	}
	q := d.Q()
	m, err := q.GetStaff(ctx, dbgen.GetStaffParams{OutletID: outletID, ID: *a.ApproverID})
	if err != nil || !m.Active || !slices.Contains(m.Roles, identity.RoleManager) || m.PinHash == nil {
		crypto.BurnVerify(a.ApproverPIN)
		return uuid.Nil, ErrApprovalFailed
	}
	if m.LockedUntil != nil && m.LockedUntil.After(time.Now()) {
		e := httpx.Locked("approver_locked", "This manager is locked after wrong PINs; try again later")
		e.RetryAfter = int(time.Until(*m.LockedUntil).Seconds()) + 1
		return uuid.Nil, e
	}
	ok, err := crypto.VerifySecret(a.ApproverPIN, *m.PinHash)
	if err != nil {
		return uuid.Nil, err
	}
	if !ok {
		if _, err := q.RecordStaffLoginFailure(ctx, dbgen.RecordStaffLoginFailureParams{ID: m.ID, MaxAttempts: approvalMaxFailures, LockSeconds: int32(approvalLockout.Seconds())}); err != nil {
			return uuid.Nil, err
		}
		return uuid.Nil, ErrApprovalFailed
	}
	return m.ID, nil
}

// Void cancels an item with a reason. A Sent item needs a waiter; a Preparing or Ready one needs a
// manager's approval (section 4). The line stays on the bill at ₹0 (8.1 rule 3) and the KDS shows VOID.
func (s *Service) Void(ctx context.Context, outletID, itemID uuid.UUID, reason string, a Approval) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return httpx.FieldError("reason", "is required")
	}
	actor := identity.FromContext(ctx)
	// Peek at the status to know whether approval is needed (checked again under lock).
	cur, err := s.db.Q().GetItemsByIDs(ctx, dbgen.GetItemsByIDsParams{OutletID: outletID, Ids: []uuid.UUID{itemID}})
	if err != nil {
		return err
	}
	if len(cur) != 1 {
		return httpx.NotFound("order item")
	}
	var approver *uuid.UUID
	if cur[0].Status == ItemPreparing || cur[0].Status == ItemReady {
		id, err := Approve(ctx, s.db, outletID, a)
		if err != nil {
			return err
		}
		approver = &id
	}
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		orders, items, err := lockItems(ctx, q, outletID, []uuid.UUID{itemID})
		if err != nil {
			return err
		}
		it := items[0]
		lo := orders[it.OrderID]
		if lo.sess.Status == floor.SessionClosed {
			return httpx.Conflict("session_closed", "The table's bill is closed")
		}
		switch it.Status {
		case ItemSent:
		case ItemPreparing, ItemReady:
			if approver == nil {
				return httpx.Conflict("state_changed", "The kitchen started this item; ask a manager to approve")
			}
		default:
			return invalidTransition(it, ItemVoided)
		}
		v, err := q.VoidItem(ctx, dbgen.VoidItemParams{ID: it.ID, VoidReason: &reason, VoidedBy: &actor.StaffID, VoidApprovedBy: approver})
		if err != nil {
			return err
		}
		if err := emitItems(ctx, q, lo, "order_item.voided", itemEvent(lo, []uuid.UUID{v.ID}, ItemVoided, map[string]any{
			"item_id": v.ID, "name": v.NameSnapshot, "qty": v.Qty, "reason": reason, "was": it.Status,
		})); err != nil {
			return err
		}
		if err := completeIfDone(ctx, q, lo); err != nil {
			return err
		}
		if err := EmitBillUpdated(ctx, q, outletID, lo.order.SessionID); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "order_item.voided", Entity: "order_item", EntityID: v.ID,
			Before: map[string]any{"status": it.Status}, After: map[string]any{"reason": reason, "approved_by": approver}})
	})
}

type Manager struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

func (s *Service) Managers(ctx context.Context, outletID uuid.UUID) ([]Manager, error) {
	rows, err := s.db.Q().ListManagers(ctx, outletID)
	if err != nil {
		return nil, err
	}
	out := make([]Manager, len(rows))
	for i, r := range rows {
		out[i] = Manager{ID: r.ID, Name: r.Name}
	}
	return out, nil
}
