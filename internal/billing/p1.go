package billing

import (
	"context"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/audit"
	"github.com/aswineetripathy/cronphi/internal/billing/calc"
	"github.com/aswineetripathy/cronphi/internal/events"
	"github.com/aswineetripathy/cronphi/internal/floor"
	"github.com/aswineetripathy/cronphi/internal/ordering"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

// ---------------------------------------------------------------- discounts (W-41)

type DiscountInput struct {
	Kind   string `json:"kind" validate:"required,oneof=amount percent"`
	Value  int64  `json:"value" validate:"required,min=1"` // paise, or basis points for percent
	Reason string `json:"reason" validate:"required,max=200"`
	ordering.Approval
}

func lockOpenSession(ctx context.Context, q *dbgen.Queries, outletID, sessionID uuid.UUID) (dbgen.TableSession, error) {
	sess, err := q.GetSessionForUpdate(ctx, dbgen.GetSessionForUpdateParams{OutletID: outletID, ID: sessionID})
	if err != nil {
		if db.IsNotFound(err) {
			return sess, httpx.NotFound("session")
		}
		return sess, err
	}
	if sess.Status == floor.SessionClosed {
		return sess, httpx.Conflict("session_closed", "The bill is already closed")
	}
	return sess, nil
}

// AddDiscount applies a discount; manager only (or a manager's PIN on this device), reason required.
func (s *Service) AddDiscount(ctx context.Context, outletID, sessionID uuid.UUID, in DiscountInput) (Doc, error) {
	if in.Kind == "percent" && in.Value > 10_000 {
		return Doc{}, httpx.FieldError("value", "a percentage is at most 100% (10000 basis points)")
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		return Doc{}, httpx.FieldError("reason", "is required")
	}
	approver, err := ordering.Approve(ctx, s.db, outletID, in.Approval)
	if err != nil {
		return Doc{}, err
	}
	actor := identity.FromContext(ctx)
	var out Doc
	err = s.db.Tx(ctx, func(q *dbgen.Queries) error {
		if _, err := lockOpenSession(ctx, q, outletID, sessionID); err != nil {
			return err
		}
		d, err := q.InsertDiscount(ctx, dbgen.InsertDiscountParams{OutletID: outletID, SessionID: sessionID, Kind: in.Kind, Value: in.Value,
			Reason: reason, CreatedBy: actor.StaffID, ApprovedBy: approver})
		if err != nil {
			return err
		}
		if err := events.Emit(ctx, q, outletID, "discount.applied", map[string]any{"session_id": sessionID, "discount_id": d.ID, "kind": d.Kind, "value": d.Value},
			events.StaffTopic(outletID), events.SessionTopic(sessionID)); err != nil {
			return err
		}
		if err := ordering.EmitBillUpdated(ctx, q, outletID, sessionID); err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "discount.applied", Entity: "discount", EntityID: d.ID,
			After: map[string]any{"session_id": sessionID, "kind": d.Kind, "value": d.Value, "reason": reason, "approved_by": approver}}); err != nil {
			return err
		}
		out, _, err = s.runningDoc(ctx, q, outletID, sessionID)
		return err
	})
	return out, err
}

// RemoveDiscount takes a discount off again (manager), keeping the record.
func (s *Service) RemoveDiscount(ctx context.Context, outletID, sessionID, discountID uuid.UUID, a ordering.Approval) (Doc, error) {
	approver, err := ordering.Approve(ctx, s.db, outletID, a)
	if err != nil {
		return Doc{}, err
	}
	var out Doc
	err = s.db.Tx(ctx, func(q *dbgen.Queries) error {
		if _, err := lockOpenSession(ctx, q, outletID, sessionID); err != nil {
			return err
		}
		d, err := q.RemoveDiscount(ctx, dbgen.RemoveDiscountParams{SessionID: sessionID, ID: discountID, RemovedBy: &approver})
		if db.IsNotFound(err) {
			return httpx.NotFound("discount")
		}
		if err != nil {
			return err
		}
		if err := ordering.EmitBillUpdated(ctx, q, outletID, sessionID); err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "discount.removed", Entity: "discount", EntityID: d.ID,
			After: map[string]any{"session_id": sessionID, "approved_by": approver}}); err != nil {
			return err
		}
		out, _, err = s.runningDoc(ctx, q, outletID, sessionID)
		return err
	})
	return out, err
}

// ---------------------------------------------------------------- split bill (W-44)

type SplitInput struct {
	Mode   string        `json:"mode" validate:"required,oneof=equal items"`
	Ways   int           `json:"ways" validate:"omitempty,min=2,max=50"`
	Groups [][]uuid.UUID `json:"groups" validate:"omitempty,min=2,max=50"`
}

type Share struct {
	Label  string   `json:"label"`
	Amount int64    `json:"amount"`
	Items  []string `json:"items,omitempty"`
}

type SplitResult struct {
	Mode       string  `json:"mode"`
	GrandTotal int64   `json:"grand_total"`
	Paid       int64   `json:"paid"`
	Balance    int64   `json:"balance"`
	Shares     []Share `json:"shares"`
	Note       string  `json:"note,omitempty"`
}

// Split works out each share of the bill. It changes nothing: one tax invoice remains the bill, and
// the waiter records each share as a payment. "equal" splits what is still due; "items" splits the
// grand total by who had what.
func (s *Service) Split(ctx context.Context, outletID, sessionID uuid.UUID, in SplitInput) (SplitResult, error) {
	q := s.db.Q()
	sess, err := q.GetSession(ctx, dbgen.GetSessionParams{OutletID: outletID, ID: sessionID})
	if err != nil {
		return SplitResult{}, httpx.NotFound("session")
	}
	if sess.Status == floor.SessionClosed {
		return SplitResult{}, httpx.Conflict("session_closed", "The bill is already closed")
	}
	b, err := ordering.SessionBill(ctx, q, outletID, sessionID)
	if err != nil {
		return SplitResult{}, err
	}
	out := SplitResult{Mode: in.Mode, GrandTotal: b.GrandTotal, Paid: b.Paid, Balance: b.Balance}
	switch in.Mode {
	case "equal":
		if in.Ways == 0 {
			return out, httpx.FieldError("ways", "is required")
		}
		if b.Balance <= 0 {
			return out, httpx.Conflict("nothing_due", "Nothing is due on this bill")
		}
		amounts, err := calc.SplitEqual(b.Balance, in.Ways)
		if err != nil {
			return out, httpx.FieldError("ways", err.Error())
		}
		for i, a := range amounts {
			out.Shares = append(out.Shares, Share{Label: shareLabel(i, len(amounts)), Amount: a})
		}
	case "items":
		amounts, err := calc.SplitByItems(b, in.Groups)
		if err != nil {
			return out, httpx.Unprocessable("bad_split", err.Error())
		}
		names := map[uuid.UUID]string{}
		for _, l := range b.Lines {
			names[l.OrderItemID] = l.Name
		}
		for i, a := range amounts {
			sh := Share{Label: shareLabel(i, len(amounts)), Amount: a}
			for _, id := range in.Groups[i] {
				sh.Items = append(sh.Items, names[id])
			}
			out.Shares = append(out.Shares, sh)
		}
		if b.Paid > 0 {
			out.Note = "Some of the bill is already paid; these shares are of the full total."
		}
	}
	return out, nil
}

func shareLabel(i, n int) string { return "Share " + strconv.Itoa(i+1) + " of " + strconv.Itoa(n) }
