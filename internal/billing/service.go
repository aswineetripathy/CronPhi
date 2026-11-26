// Package billing owns payments, closing a session, bill numbering and the immutable bill
// snapshot (PRD 8.1, W-41..W-43). The arithmetic lives in billing/calc.
package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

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
	"github.com/aswineetripathy/cronphi/internal/platform/outlet"
)

type Service struct{ db *db.DB }

func NewService(d *db.DB) *Service { return &Service{db: d} }

// FinancialYear is India's April–March year containing t, e.g. "2026-27".
func FinancialYear(t time.Time) string {
	y := t.Year()
	if t.Month() < time.April {
		y--
	}
	return fmt.Sprintf("%d-%02d", y, (y+1)%100)
}

// ---------------------------------------------------------------- the bill document

type PaymentView struct {
	ID        uuid.UUID `json:"id"`
	Method    string    `json:"method"`
	Amount    int64     `json:"amount"`
	Reference string    `json:"reference"`
	At        time.Time `json:"at"`
}

// Doc is the bill as printed and as frozen into bills.snapshot when the session closes.
type Doc struct {
	Number        string `json:"number,omitempty"` // "2026-27/000123"; empty while the bill is running
	BillNo        int64  `json:"bill_no,omitempty"`
	FinancialYear string `json:"financial_year,omitempty"`
	Final         bool   `json:"final"`
	// Training bills come from the training outlet: practice only, never a real bill.
	Training    bool          `json:"training,omitempty"`
	OutletName  string        `json:"outlet_name"`
	GSTIN       string        `json:"gstin"`
	Address     string        `json:"address"`
	Currency    string        `json:"currency"`
	Timezone    string        `json:"timezone"`
	SessionID   uuid.UUID     `json:"session_id"`
	Table       string        `json:"table"`
	PartySize   int32         `json:"party_size"`
	OpenedAt    time.Time     `json:"opened_at"`
	ClosedAt    *time.Time    `json:"closed_at,omitempty"`
	Bill        calc.Bill     `json:"bill"`
	Payments    []PaymentView `json:"payments"`
	Unpaid      bool          `json:"unpaid"`
	CloseReason string        `json:"close_reason,omitempty"`
	ClosedBy    *uuid.UUID    `json:"closed_by,omitempty"`
	// Allergies are kept on the bill for 90 days for incident investigation, then purged (10.2).
	// Never shown to guests after closing.
	Allergies string `json:"allergies,omitempty"`
}

// ForGuest strips what a guest must not see on the final bill.
func (d Doc) ForGuest() Doc {
	d.Allergies, d.CloseReason, d.ClosedBy = "", "", nil
	return d
}

func (s *Service) runningDoc(ctx context.Context, q *dbgen.Queries, outletID, sessionID uuid.UUID) (Doc, dbgen.TableSession, error) {
	sess, err := q.GetSession(ctx, dbgen.GetSessionParams{OutletID: outletID, ID: sessionID})
	if err != nil {
		if db.IsNotFound(err) {
			return Doc{}, sess, httpx.NotFound("session")
		}
		return Doc{}, sess, err
	}
	o, err := q.GetOutlet(ctx, outletID)
	if err != nil {
		return Doc{}, sess, err
	}
	st, err := outlet.ParseSettings(o.Settings)
	if err != nil {
		return Doc{}, sess, err
	}
	b, err := ordering.SessionBill(ctx, q, outletID, sessionID)
	if err != nil {
		return Doc{}, sess, err
	}
	pays, err := q.ListSessionPayments(ctx, sessionID)
	if err != nil {
		return Doc{}, sess, err
	}
	d := Doc{
		OutletName: o.Name, GSTIN: o.Gstin, Address: st.Address, Currency: o.Currency, Timezone: o.Timezone,
		SessionID: sess.ID, PartySize: sess.PartySize, OpenedAt: sess.CreatedAt, Bill: b, Payments: []PaymentView{},
		Training:  o.Kind == "training",
		Allergies: floor.AllergyText(sess.Allergies),
	}
	if t, err := q.GetTable(ctx, dbgen.GetTableParams{OutletID: outletID, ID: sess.TableID}); err == nil {
		d.Table = t.Number
	}
	for _, p := range pays {
		d.Payments = append(d.Payments, PaymentView{ID: p.ID, Method: p.Method, Amount: p.Amount, Reference: p.Reference, At: p.CreatedAt})
	}
	return d, sess, nil
}

// Document returns the final bill once a session is closed, or the running bill before that (W-41).
func (s *Service) Document(ctx context.Context, outletID, sessionID uuid.UUID) (Doc, error) {
	q := s.db.Q()
	b, err := q.GetBillBySession(ctx, dbgen.GetBillBySessionParams{OutletID: outletID, SessionID: sessionID})
	if err == nil {
		var d Doc
		if err := json.Unmarshal(b.Snapshot, &d); err != nil {
			return Doc{}, err
		}
		return d, nil
	}
	if !db.IsNotFound(err) {
		return Doc{}, err
	}
	d, _, err := s.runningDoc(ctx, q, outletID, sessionID)
	return d, err
}

// GuestFinalBill is the thank-you screen's bill (C-43): only for a device that was at the table,
// only once the session is closed, without allergies or internal notes.
func (s *Service) GuestFinalBill(ctx context.Context, outletID, sessionID, deviceID uuid.UUID) (Doc, error) {
	q := s.db.Q()
	sd, err := q.GetSessionDevice(ctx, dbgen.GetSessionDeviceParams{SessionID: sessionID, GuestDeviceID: deviceID})
	if err != nil || sd.RemovedAt != nil || sd.OutletID != outletID {
		return Doc{}, httpx.NotFound("bill")
	}
	b, err := q.GetBillBySession(ctx, dbgen.GetBillBySessionParams{OutletID: outletID, SessionID: sessionID})
	if db.IsNotFound(err) {
		return Doc{}, httpx.Conflict("not_closed", "The bill is still open")
	}
	if err != nil {
		return Doc{}, err
	}
	var d Doc
	if err := json.Unmarshal(b.Snapshot, &d); err != nil {
		return Doc{}, err
	}
	return d.ForGuest(), nil
}

// ---------------------------------------------------------------- payments (W-42)

type PaymentInput struct {
	Method    string `json:"method" validate:"required,oneof=cash card upi other"`
	Amount    int64  `json:"amount" validate:"required,min=1"`
	Reference string `json:"reference" validate:"max=120"`
}

// RecordPayment adds a (possibly partial) payment. It never takes more than the balance due.
func (s *Service) RecordPayment(ctx context.Context, outletID, sessionID uuid.UUID, in PaymentInput) (Doc, error) {
	actor := identity.FromContext(ctx)
	var out Doc
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		sess, err := q.GetSessionForUpdate(ctx, dbgen.GetSessionForUpdateParams{OutletID: outletID, ID: sessionID})
		if err != nil {
			if db.IsNotFound(err) {
				return httpx.NotFound("session")
			}
			return err
		}
		if sess.Status == floor.SessionClosed {
			return httpx.Conflict("session_closed", "The bill is already closed")
		}
		b, err := ordering.SessionBill(ctx, q, outletID, sessionID)
		if err != nil {
			return err
		}
		if b.Balance <= 0 {
			return httpx.Conflict("nothing_due", "Nothing is due on this bill")
		}
		if in.Amount > b.Balance {
			return httpx.Unprocessable("overpayment", "The payment is more than the balance due").
				WithDetails(map[string]any{"balance": b.Balance})
		}
		p, err := q.InsertPayment(ctx, dbgen.InsertPaymentParams{OutletID: outletID, SessionID: sessionID, Method: in.Method,
			Amount: in.Amount, Reference: strings.TrimSpace(in.Reference), RecordedBy: actor.StaffID})
		if err != nil {
			return err
		}
		if err := events.Emit(ctx, q, outletID, "payment.recorded",
			map[string]any{"session_id": sessionID, "payment_id": p.ID, "method": p.Method, "amount": p.Amount},
			events.StaffTopic(outletID), events.SessionTopic(sessionID)); err != nil {
			return err
		}
		if err := ordering.EmitBillUpdated(ctx, q, outletID, sessionID); err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "payment.recorded", Entity: "payment", EntityID: p.ID,
			After: map[string]any{"session_id": sessionID, "method": p.Method, "amount": p.Amount, "reference": p.Reference}}); err != nil {
			return err
		}
		out, _, err = s.runningDoc(ctx, q, outletID, sessionID)
		return err
	})
	return out, err
}

// ---------------------------------------------------------------- closing (W-43, 8.1 rule 8)

type CloseInput struct {
	Reason string `json:"reason" validate:"max=200"`
	ordering.Approval
}

// Close ends a session: a waiter may close when the balance is 0; otherwise a manager must, with a
// reason (e.g. "walkout"; the bill is kept as unpaid for reporting). In one transaction it writes the
// immutable bill with the next gapless number for the outlet's financial year, sets the table to
// Empty, expires the PIN and signs the table's phones out.
func (s *Service) Close(ctx context.Context, outletID, sessionID uuid.UUID, in CloseInput) (Doc, error) {
	actor := identity.FromContext(ctx)
	reason := strings.TrimSpace(in.Reason)

	// Decide whether a manager is needed before taking locks (approval may verify a PIN).
	peek, _, err := s.runningDoc(ctx, s.db.Q(), outletID, sessionID)
	if err != nil {
		return Doc{}, err
	}
	var approver *uuid.UUID
	if peek.Bill.Balance != 0 {
		if reason == "" {
			return Doc{}, httpx.FieldError("reason", "is required to close a bill that isn't settled")
		}
		id, err := ordering.Approve(ctx, s.db, outletID, in.Approval)
		if err != nil {
			return Doc{}, err
		}
		approver = &id
	}

	var out Doc
	err = s.db.Tx(ctx, func(q *dbgen.Queries) error {
		sess, err := q.GetSessionForUpdate(ctx, dbgen.GetSessionForUpdateParams{OutletID: outletID, ID: sessionID})
		if err != nil {
			return err
		}
		if sess.Status == floor.SessionClosed {
			return httpx.Conflict("session_closed", "The bill is already closed")
		}
		d, _, err := s.runningDoc(ctx, q, outletID, sessionID)
		if err != nil {
			return err
		}
		if d.Bill.Balance != 0 && approver == nil {
			return httpx.Conflict("balance_changed", "The balance changed; try again")
		}
		o, err := q.GetOutlet(ctx, outletID)
		if err != nil {
			return err
		}
		loc, err := time.LoadLocation(o.Timezone)
		if err != nil {
			loc = time.UTC
		}
		now := time.Now()
		fy := FinancialYear(now.In(loc))
		no, err := q.NextBillNo(ctx, dbgen.NextBillNoParams{OutletID: outletID, FinancialYear: fy})
		if err != nil {
			return err
		}
		closedBy := actor.StaffID
		if approver != nil {
			closedBy = *approver
		}
		sess, err = q.CloseSession(ctx, dbgen.CloseSessionParams{ID: sessionID, ClosedBy: &closedBy, CloseReason: nilIfEmpty(reason)})
		if err != nil {
			return err
		}
		d.Number, d.BillNo, d.FinancialYear, d.Final = fmt.Sprintf("%s/%06d", fy, no), no, fy, true
		d.ClosedAt, d.ClosedBy, d.CloseReason, d.Unpaid = sess.ClosedAt, &closedBy, reason, d.Bill.Balance > 0
		snap, err := json.Marshal(d)
		if err != nil {
			return err
		}
		if _, err := q.InsertBill(ctx, dbgen.InsertBillParams{
			OutletID: outletID, SessionID: sessionID, BillNo: no, FinancialYear: fy, Snapshot: snap,
			Subtotal: d.Bill.Subtotal, DiscountTotal: d.Bill.DiscountTotal, TaxTotal: d.Bill.TaxTotal, RoundOff: d.Bill.RoundOff,
			GrandTotal: d.Bill.GrandTotal, PaidTotal: d.Bill.Paid,
		}); err != nil {
			return err
		}

		// Orders still waiting for the PIN can never be confirmed now.
		expired, err := q.ExpireSessionPendingOrders(ctx, sessionID)
		if err != nil {
			return err
		}
		for _, x := range expired {
			if err := events.Emit(ctx, q, outletID, "order.expired", map[string]any{"order_id": x.ID, "session_id": sessionID}, events.StaffTopic(outletID)); err != nil {
				return err
			}
		}
		// Table → Empty (section 4: Booked → Empty only by closing).
		t, err := q.SetTableState(ctx, dbgen.SetTableStateParams{OutletID: outletID, ID: sess.TableID, State: floor.StateEmpty, StateChangedBy: &closedBy})
		if err != nil {
			return err
		}
		if err := events.Emit(ctx, q, outletID, "table.state_changed",
			map[string]any{"table_id": t.ID, "state": t.State, "version": t.Version, "reservation": nil}, events.StaffTopic(outletID)); err != nil {
			return err
		}
		// The table's phones get the final bill and are signed out of the session (C-43, W-43);
		// the closed session's PIN no longer matches anything.
		summary := map[string]any{"session_id": sessionID, "table_id": sess.TableID, "bill_number": d.Number,
			"grand_total": d.Bill.GrandTotal, "unpaid": d.Unpaid}
		if err := events.Emit(ctx, q, outletID, "session.closed", summary,
			events.StaffTopic(outletID), events.SessionTopic(sessionID), events.KitchenTopic(outletID)); err != nil {
			return err
		}
		devs, err := q.ListSessionDevices(ctx, sessionID)
		if err != nil {
			return err
		}
		for _, dv := range devs {
			if err := events.Emit(ctx, q, outletID, "session.closed", summary, events.DeviceTopic(dv.GuestDeviceID)); err != nil {
				return err
			}
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "session.closed", Entity: "table_session", EntityID: sessionID,
			After: map[string]any{"bill_number": d.Number, "grand_total": d.Bill.GrandTotal, "paid": d.Bill.Paid,
				"unpaid": d.Unpaid, "reason": reason, "approved_by": approver}}); err != nil {
			return err
		}
		out = d
		return nil
	})
	return out, err
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// PurgeAllergies removes allergy text 90 days after sessions close (10.2).
func (s *Service) PurgeAllergies(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		a, err := q.PurgeOldSessionAllergies(ctx)
		if err != nil {
			return err
		}
		b, err := q.PurgeOldOrderAllergies(ctx)
		if err != nil {
			return err
		}
		c, err := q.PurgeOldBillAllergies(ctx)
		n = a + b + c
		return err
	})
	return n, err
}
