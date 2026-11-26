package ordering

// B-04: after Request bill, a guest's new round waits on the waiter app until a waiter approves it
// (it then becomes the next round: kitchen ticket, bill lines) or rejects it (the guest is told).

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/audit"
	"github.com/aswineetripathy/cronphi/internal/events"
	"github.com/aswineetripathy/cronphi/internal/floor"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
)

// lockPendingApproval locks the session first (the order placement path does the same, so the
// two never deadlock), then the order, and checks it still waits for approval.
func lockPendingApproval(ctx context.Context, q *dbgen.Queries, outletID, orderID uuid.UUID) (dbgen.Order, dbgen.TableSession, error) {
	o, err := q.GetOrder(ctx, dbgen.GetOrderParams{OutletID: outletID, ID: orderID})
	if err != nil {
		return o, dbgen.TableSession{}, httpx.NotFound("order")
	}
	sess, err := q.GetSessionForUpdate(ctx, dbgen.GetSessionForUpdateParams{OutletID: outletID, ID: o.SessionID})
	if err != nil {
		return o, sess, httpx.NotFound("session")
	}
	if o, err = q.GetOrderForUpdate(ctx, dbgen.GetOrderForUpdateParams{OutletID: outletID, ID: orderID}); err != nil {
		return o, sess, httpx.NotFound("order")
	}
	if o.Status != "pending_approval" {
		return o, sess, httpx.Conflict("not_awaiting_approval", "This order isn't waiting for approval any more")
	}
	if sess.Status == floor.SessionClosed {
		return o, sess, httpx.Conflict("session_closed", "This table's session has ended")
	}
	return o, sess, nil
}

// ApproveRound sends a waiting round to the kitchen as the table's next round.
func (s *Service) ApproveRound(ctx context.Context, outletID, orderID, staffID uuid.UUID) (OrderView, error) {
	var out OrderView
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		o, sess, err := lockPendingApproval(ctx, q, outletID, orderID)
		if err != nil {
			return err
		}
		// The kitchen can't make what was taken off the menu since the guest ordered it.
		gone, err := q.ListUnavailableInOrder(ctx, o.ID)
		if err != nil {
			return err
		}
		if len(gone) > 0 {
			return httpx.Conflict("items_unavailable", "No longer available: "+strings.Join(gone, ", ")+". Decline this order and ask the guest to order again.").
				WithDetails(map[string]any{"items": gone})
		}
		round, err := q.NextRoundNo(ctx, o.SessionID)
		if err != nil {
			return err
		}
		if _, err := q.ApproveOrder(ctx, dbgen.ApproveOrderParams{ID: o.ID, RoundNo: &round, AllergiesSnapshot: sess.Allergies, DecidedBy: &staffID}); err != nil {
			return err
		}
		if err := q.SendOrderItems(ctx, o.ID); err != nil {
			return err
		}
		d, err := loadSessionData(ctx, q, outletID, o.SessionID)
		if err != nil {
			return err
		}
		confirmed, _ := d.find(o.ID)
		out = d.orderView(confirmed)
		if err := events.Emit(ctx, q, outletID, "order.confirmed", out,
			events.StaffTopic(outletID), events.KitchenTopic(outletID), events.SessionTopic(o.SessionID)); err != nil {
			return err
		}
		if err := events.Emit(ctx, q, outletID, "bill.updated", totals(o.SessionID, d.bill()),
			events.StaffTopic(outletID), events.SessionTopic(o.SessionID)); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "order.approved", Entity: "order", EntityID: o.ID,
			After: map[string]any{"session_id": o.SessionID, "round_no": round}})
	})
	return out, err
}

// RejectRound declines a waiting round; the guest's phone shows the reason.
func (s *Service) RejectRound(ctx context.Context, outletID, orderID, staffID uuid.UUID, reason string) error {
	reason = strings.TrimSpace(reason)
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		o, sess, err := lockPendingApproval(ctx, q, outletID, orderID)
		if err != nil {
			return err
		}
		var r *string
		if reason != "" {
			r = &reason
		}
		if _, err := q.RejectOrder(ctx, dbgen.RejectOrderParams{ID: o.ID, DecidedBy: &staffID, RejectReason: r}); err != nil {
			return err
		}
		topics := []string{events.StaffTopic(outletID), events.SessionTopic(o.SessionID)}
		if o.PlacedByDevice != nil {
			topics = append(topics, events.DeviceTopic(*o.PlacedByDevice))
		}
		if err := events.Emit(ctx, q, outletID, "order.rejected",
			map[string]any{"order_id": o.ID, "session_id": o.SessionID, "table_id": sess.TableID, "reason": reason}, topics...); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "order.rejected", Entity: "order", EntityID: o.ID,
			After: map[string]any{"session_id": o.SessionID, "reason": reason}})
	})
}
