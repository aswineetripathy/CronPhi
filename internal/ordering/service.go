package ordering

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/audit"
	"github.com/aswineetripathy/cronphi/internal/billing/calc"
	"github.com/aswineetripathy/cronphi/internal/events"
	"github.com/aswineetripathy/cronphi/internal/floor"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
)

type Service struct {
	db    *db.DB
	floor *floor.Service
	// GamesConfigured: the game ticket key is set, so PLAY GAME can work (Play Game PRD).
	GamesConfigured bool
}

func NewService(d *db.DB, f *floor.Service) *Service { return &Service{db: d, floor: f} }

// Result of placing an order.
const (
	ResultConfirmed   = "confirmed"
	ResultPINRequired = "pin_required"
	// ResultAwaitingApproval: placed after Request bill, the round waits for the waiter (B-04).
	ResultAwaitingApproval = "awaiting_approval"
)

type PlaceResult struct {
	Status string     `json:"status"`
	Order  *OrderView `json:"order"`
	// Replayed is true when the Idempotency-Key matched an earlier request (C-30).
	Replayed bool `json:"replayed"`
}

func cartHash(c Cart) []byte {
	b, _ := json.Marshal(c.Items) // canonical: field order is fixed by the struct
	if len(c.Tags) > 0 {
		// Carts without round tags hash exactly as before tags existed.
		t, _ := json.Marshal(c.Tags)
		b = append(append(b, '|'), t...)
	}
	h := sha256.Sum256(b)
	return h[:]
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func rejected(problems []LineProblem) error {
	return httpx.Unprocessable("order_rejected", "Some items changed or are unavailable; please review your cart").
		WithDetails(map[string]any{"lines": problems})
}

// ---------------------------------------------------------------- quote

type Quote struct {
	Lines    []PricedLine  `json:"lines"`
	Problems []LineProblem `json:"problems"`
	Subtotal int64         `json:"subtotal"`
	OK       bool          `json:"ok"`
	Note     string        `json:"note"`
}

// QuoteCart prices a cart without placing it (server-priced preview, C-15).
func (s *Service) QuoteCart(ctx context.Context, outletID, sessionID, deviceID uuid.UUID, c Cart) (Quote, error) {
	q := s.db.Q()
	sess, err := q.GetSession(ctx, dbgen.GetSessionParams{OutletID: outletID, ID: sessionID})
	if err != nil || sess.Status == floor.SessionClosed {
		return Quote{}, httpx.NotFound("session")
	}
	if _, err := floor.Membership(ctx, q, sessionID, deviceID); err != nil {
		return Quote{}, err
	}
	lines, problems, err := priceCart(ctx, q, outletID, c.Items, true)
	if err != nil {
		return Quote{}, err
	}
	out := Quote{Lines: lines, Problems: problems, OK: len(problems) == 0, Note: "Taxes are added on the bill"}
	if out.Lines == nil {
		out.Lines = []PricedLine{}
	}
	if out.Problems == nil {
		out.Problems = []LineProblem{}
	}
	for _, l := range lines {
		out.Subtotal += l.LineTotal
	}
	return out, nil
}

// ---------------------------------------------------------------- PIN verification

var errWrongPIN = errors.New("wrong pin")

func lockedError(until time.Time) error {
	e := httpx.Locked("pin_locked", "Too many wrong PINs. Ask your waiter.")
	e.RetryAfter = max(1, int(time.Until(until).Seconds())+1)
	return e.WithDetails(map[string]any{"locked_until": until.UTC()})
}

// VerifyDevice checks a guest's PIN and, when correct, verifies the device for the rest of the
// session (C-32). It commits on its own so a correct PIN sticks even if the cart is then rejected.
// A wrong PIN is counted (and may lock the device or regenerate the table PIN).
func (s *Service) VerifyDevice(ctx context.Context, outletID, sessionID, deviceID uuid.UUID, pin string) error {
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		sess, err := q.GetSession(ctx, dbgen.GetSessionParams{OutletID: outletID, ID: sessionID})
		if err != nil || sess.Status == floor.SessionClosed {
			return httpx.NotFound("session")
		}
		if _, err := floor.Membership(ctx, q, sessionID, deviceID); err != nil {
			return err
		}
		sd, err := q.GetSessionDeviceForUpdate(ctx, dbgen.GetSessionDeviceForUpdateParams{SessionID: sessionID, GuestDeviceID: deviceID})
		if err != nil {
			return err
		}
		if sd.VerifiedAt != nil {
			return nil
		}
		if sd.LockedUntil != nil {
			if sd.LockedUntil.After(time.Now()) {
				return lockedError(*sd.LockedUntil)
			}
			// Lock served: start counting afresh.
			if _, err := q.UnlockSessionDevice(ctx, dbgen.UnlockSessionDeviceParams{SessionID: sessionID, GuestDeviceID: deviceID}); err != nil {
				return err
			}
		}
		ok, err := s.floor.CheckPIN(sess, pin)
		if err != nil {
			return err
		}
		if !ok {
			return errWrongPIN
		}
		if err := q.VerifySessionDevice(ctx, sd.ID); err != nil {
			return err
		}
		// Emitted before anything else in this session so the device's reconnect replays it all.
		if err := events.Emit(ctx, q, outletID, events.SubscriptionsChanged, map[string]any{"session_id": sessionID, "reason": "verified"},
			events.DeviceTopic(deviceID)); err != nil {
			return err
		}
		if err := events.Emit(ctx, q, outletID, "session.device_verified", map[string]any{"session_id": sessionID, "device_id": deviceID, "table_id": sess.TableID},
			events.StaffTopic(outletID)); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "session.device_verified", Entity: "table_session", EntityID: sessionID,
			After: map[string]any{"device_id": deviceID}})
	})
	if !errors.Is(err, errWrongPIN) {
		return err
	}
	f, err := s.floor.RecordPINFailure(ctx, outletID, sessionID, deviceID)
	if err != nil {
		return err
	}
	if f.LockedUntil != nil {
		return lockedError(*f.LockedUntil)
	}
	return httpx.Unprocessable("pin_incorrect", "That PIN is not right. Ask your waiter for the table PIN.").
		WithDetails(map[string]any{"attempts_left": f.AttemptsLeft})
}

// ---------------------------------------------------------------- placing orders (9.6)

type placeArgs struct {
	outletID, sessionID uuid.UUID
	deviceID            uuid.UUID // guest orders
	staffID             uuid.UUID // waiter orders (W-32)
	key                 string
	cart                Cart
}

// PlaceGuestOrder places a round from a guest device. An unverified device gets pin_required and
// the order waits for the PIN (call VerifyDevice first when the request carries one).
func (s *Service) PlaceGuestOrder(ctx context.Context, outletID, sessionID, deviceID uuid.UUID, key string, c Cart) (PlaceResult, error) {
	return s.place(ctx, placeArgs{outletID: outletID, sessionID: sessionID, deviceID: deviceID, key: key, cart: c})
}

// PlaceStaffOrder places a round on the guest's behalf (W-32): no PIN, attributed to the waiter,
// otherwise identical to a guest order.
func (s *Service) PlaceStaffOrder(ctx context.Context, outletID, sessionID, staffID uuid.UUID, key string, c Cart) (PlaceResult, error) {
	return s.place(ctx, placeArgs{outletID: outletID, sessionID: sessionID, staffID: staffID, key: key, cart: c})
}

func (s *Service) place(ctx context.Context, a placeArgs) (PlaceResult, error) {
	out, err := s.placeOnce(ctx, a)
	if db.IsUniqueViolation(err, "orders_device_idempotency", "orders_staff_idempotency") {
		// Two submissions with the same key raced and the other committed first: answer like a
		// retry would (it now finds that order).
		return s.placeOnce(ctx, a)
	}
	return out, err
}

func (s *Service) placeOnce(ctx context.Context, a placeArgs) (PlaceResult, error) {
	guest := a.deviceID != uuid.Nil
	hash := cartHash(a.cart)
	var out PlaceResult
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		// Locking the session serialises rounds (round_no) and racing submissions.
		sess, err := q.GetSessionForUpdate(ctx, dbgen.GetSessionForUpdateParams{OutletID: a.outletID, ID: a.sessionID})
		if err != nil {
			return httpx.NotFound("session")
		}
		if sess.Status == floor.SessionClosed {
			return httpx.Conflict("session_closed", "This table's session has ended")
		}
		// After Request bill a guest's round waits for the waiter's approval (B-04); the waiter's
		// own orders go straight through.
		needsApproval := guest && sess.Status == floor.SessionBillRequested

		// Idempotency: the same key always answers with the same order (C-30).
		var existing dbgen.Order
		if guest {
			existing, err = q.GetOrderByDeviceKey(ctx, dbgen.GetOrderByDeviceKeyParams{PlacedByDevice: &a.deviceID, IdempotencyKey: a.key})
		} else {
			existing, err = q.GetOrderByStaffKey(ctx, dbgen.GetOrderByStaffKeyParams{PlacedByStaff: &a.staffID, IdempotencyKey: a.key})
		}
		found := err == nil
		if err != nil && !db.IsNotFound(err) {
			return err
		}
		if found {
			if existing.SessionID != a.sessionID || string(existing.RequestHash) != string(hash) {
				return httpx.Unprocessable("idempotency_key_reused", "This Idempotency-Key was used for a different order")
			}
			switch existing.Status {
			case "confirmed", "completed":
				d, err := loadSessionData(ctx, q, a.outletID, a.sessionID)
				if err != nil {
					return err
				}
				v := d.orderView(existing)
				out = PlaceResult{Status: ResultConfirmed, Order: &v, Replayed: true}
				return nil
			case "pending_approval":
				d, err := loadSessionData(ctx, q, a.outletID, a.sessionID)
				if err != nil {
					return err
				}
				v := d.orderView(existing)
				out = PlaceResult{Status: ResultAwaitingApproval, Order: &v, Replayed: true}
				return nil
			case "rejected":
				return httpx.Conflict("round_rejected", "Your waiter declined this order")
			case "expired":
				return httpx.Conflict("order_expired", "This order expired; place it again")
			}
			// pending_pin: fall through and confirm it if the device is now verified.
		}

		verified := !guest
		if guest {
			sd, err := floor.Membership(ctx, q, a.sessionID, a.deviceID)
			if err != nil {
				return err
			}
			verified = sd.VerifiedAt != nil
		}

		lines, problems, err := priceCart(ctx, q, a.outletID, a.cart.Items, guest)
		if err != nil {
			return err
		}
		if len(problems) > 0 {
			return rejected(problems)
		}
		st, err := floor.Settings(ctx, q, a.outletID)
		if err != nil {
			return err
		}
		roundTags, bad := outletTags(st).normalise(a.cart.Tags)
		if bad != "" {
			return httpx.FieldError("tags", "“"+bad+"” is no longer offered; refresh the menu")
		}

		if !verified {
			// Waiting for the PIN: not on the bill, not on the KDS (section 4).
			if !found {
				exp := time.Now().Add(time.Duration(st.PendingPinExpiryMinutes) * time.Minute)
				existing, err = q.CreateOrder(ctx, dbgen.CreateOrderParams{
					OutletID: a.outletID, SessionID: a.sessionID, Source: "guest", PlacedByDevice: &a.deviceID, Status: "pending_pin",
					IdempotencyKey: a.key, RequestHash: hash, ExpiresAt: &exp, Tags: roundTags,
				})
				if err != nil {
					return err
				}
				if err := insertItems(ctx, q, a.outletID, existing.ID, lines, "pending"); err != nil {
					return err
				}
				if err := s.supersede(ctx, q, a, existing.ID); err != nil {
					return err
				}
				if err := events.Emit(ctx, q, a.outletID, "order.pending_pin",
					map[string]any{"order_id": existing.ID, "session_id": a.sessionID, "table_id": sess.TableID, "device_id": a.deviceID,
						"items": len(lines), "expires_at": exp},
					events.StaffTopic(a.outletID), events.DeviceTopic(a.deviceID)); err != nil {
					return err
				}
			}
			d, err := loadSessionData(ctx, q, a.outletID, a.sessionID)
			if err != nil {
				return err
			}
			o, _ := d.find(existing.ID)
			v := d.orderView(o)
			out = PlaceResult{Status: ResultPINRequired, Order: &v, Replayed: found}
			return nil
		}

		if needsApproval {
			var order dbgen.Order
			if found { // was waiting for this device's PIN: now it waits for the waiter instead
				if err := q.DeleteOrderItemModifiersForOrder(ctx, existing.ID); err != nil {
					return err
				}
				if err := q.DeleteOrderItemsForOrder(ctx, existing.ID); err != nil {
					return err
				}
				if order, err = q.AwaitApproval(ctx, existing.ID); err != nil {
					return err
				}
			} else if order, err = q.CreateOrder(ctx, dbgen.CreateOrderParams{
				OutletID: a.outletID, SessionID: a.sessionID, Source: "guest", PlacedByDevice: &a.deviceID, Status: "pending_approval",
				IdempotencyKey: a.key, RequestHash: hash, Tags: roundTags,
			}); err != nil {
				return err
			}
			if err := insertItems(ctx, q, a.outletID, order.ID, lines, "pending"); err != nil {
				return err
			}
			if err := s.supersede(ctx, q, a, order.ID); err != nil {
				return err
			}
			d, err := loadSessionData(ctx, q, a.outletID, a.sessionID)
			if err != nil {
				return err
			}
			o, _ := d.find(order.ID)
			v := d.orderView(o)
			if err := events.Emit(ctx, q, a.outletID, "order.pending_approval", v,
				events.StaffTopic(a.outletID), events.DeviceTopic(a.deviceID)); err != nil {
				return err
			}
			if err := audit.Record(ctx, q, audit.Entry{OutletID: a.outletID, Action: "order.awaiting_approval", Entity: "order", EntityID: order.ID,
				After: map[string]any{"session_id": a.sessionID, "items": len(lines), "subtotal": subtotal(lines)}}); err != nil {
				return err
			}
			out = PlaceResult{Status: ResultAwaitingApproval, Order: &v}
			return nil
		}

		round, err := q.NextRoundNo(ctx, a.sessionID)
		if err != nil {
			return err
		}
		var order dbgen.Order
		if found { // the round that was waiting for this device's PIN
			if err := q.DeleteOrderItemModifiersForOrder(ctx, existing.ID); err != nil {
				return err
			}
			if err := q.DeleteOrderItemsForOrder(ctx, existing.ID); err != nil {
				return err
			}
			if order, err = q.ConfirmPendingOrder(ctx, dbgen.ConfirmPendingOrderParams{ID: existing.ID, RoundNo: &round, AllergiesSnapshot: sess.Allergies}); err != nil {
				return err
			}
		} else {
			now := time.Now()
			p := dbgen.CreateOrderParams{
				OutletID: a.outletID, SessionID: a.sessionID, RoundNo: &round, Status: "confirmed", IdempotencyKey: a.key, RequestHash: hash,
				ConfirmedAt: &now, AllergiesSnapshot: sess.Allergies, Tags: roundTags,
			}
			if guest {
				p.Source, p.PlacedByDevice = "guest", &a.deviceID
			} else {
				p.Source, p.PlacedByStaff = "waiter", &a.staffID
			}
			if order, err = q.CreateOrder(ctx, p); err != nil {
				return err
			}
		}
		if err := insertItems(ctx, q, a.outletID, order.ID, lines, "sent"); err != nil {
			return err
		}
		if guest {
			if err := s.supersede(ctx, q, a, order.ID); err != nil {
				return err
			}
		}

		d, err := loadSessionData(ctx, q, a.outletID, a.sessionID)
		if err != nil {
			return err
		}
		o, _ := d.find(order.ID)
		v := d.orderView(o)
		bill := d.bill()
		if err := events.Emit(ctx, q, a.outletID, "order.confirmed", v,
			events.StaffTopic(a.outletID), events.KitchenTopic(a.outletID), events.SessionTopic(a.sessionID)); err != nil {
			return err
		}
		if err := events.Emit(ctx, q, a.outletID, "bill.updated", totals(a.sessionID, bill),
			events.StaffTopic(a.outletID), events.SessionTopic(a.sessionID)); err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: a.outletID, Action: "order.confirmed", Entity: "order", EntityID: order.ID,
			After: map[string]any{"session_id": a.sessionID, "round_no": round, "source": order.Source, "items": len(lines), "subtotal": subtotal(lines)}}); err != nil {
			return err
		}
		// Confirming a round that waited for the PIN is its first confirmation, not a replay.
		out = PlaceResult{Status: ResultConfirmed, Order: &v}
		return nil
	})
	return out, err
}

func subtotal(lines []PricedLine) int64 {
	var t int64
	for _, l := range lines {
		t += l.LineTotal
	}
	return t
}

// supersede expires this device's other orders still waiting for the PIN: its newest cart wins.
func (s *Service) supersede(ctx context.Context, q *dbgen.Queries, a placeArgs, keep uuid.UUID) error {
	old, err := q.SupersedeDevicePendingOrders(ctx, dbgen.SupersedeDevicePendingOrdersParams{SessionID: a.sessionID, PlacedByDevice: &a.deviceID, KeepID: keep})
	if err != nil {
		return err
	}
	for _, o := range old {
		if err := emitExpired(ctx, q, o); err != nil {
			return err
		}
	}
	return nil
}

func emitExpired(ctx context.Context, q *dbgen.Queries, o dbgen.Order) error {
	topics := []string{events.StaffTopic(o.OutletID)}
	if o.PlacedByDevice != nil {
		topics = append(topics, events.DeviceTopic(*o.PlacedByDevice))
	}
	return events.Emit(ctx, q, o.OutletID, "order.expired", map[string]any{"order_id": o.ID, "session_id": o.SessionID}, topics...)
}

func insertItems(ctx context.Context, q *dbgen.Queries, outletID, orderID uuid.UUID, lines []PricedLine, status string) error {
	var sentAt *time.Time
	if status == "sent" {
		now := time.Now()
		sentAt = &now
	}
	for i, l := range lines {
		it, err := q.InsertOrderItem(ctx, dbgen.InsertOrderItemParams{
			OutletID: outletID, OrderID: orderID, MenuItemID: l.MenuItemID, NameSnapshot: l.Name, UnitPrice: l.UnitPrice, Qty: l.Qty,
			TaxClassID: l.TaxClassID, TaxRateBp: l.TaxRateBP, PrepMinutesSnapshot: l.PrepMinutes, Note: l.Note, Status: status, SentAt: sentAt,
			LineNo: int32(i + 1), Tags: nonNil(l.Tags),
		})
		if err != nil {
			return err
		}
		for _, m := range l.Modifiers {
			if err := q.InsertOrderItemModifier(ctx, dbgen.InsertOrderItemModifierParams{
				OutletID: outletID, OrderItemID: it.ID, ModifierID: m.ModifierID, NameSnapshot: m.Name, PriceDelta: m.PriceDelta,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// ExpirePendingOrders moves orders that waited 15 min for a PIN to expired (section 4); the guest
// keeps the cart and can resubmit.
func (s *Service) ExpirePendingOrders(ctx context.Context) (int, error) {
	n := 0
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		rows, err := q.ExpirePendingOrders(ctx)
		if err != nil {
			return err
		}
		n = len(rows)
		for _, o := range rows {
			if err := emitExpired(ctx, q, o); err != nil {
				return err
			}
		}
		return nil
	})
	return n, err
}

// ---------------------------------------------------------------- session views

type GuestSession struct {
	Session  floor.SessionView `json:"session"`
	Verified bool              `json:"verified"`
	// Rounds and Bill are only shown to PIN-verified devices.
	Rounds []OrderView `json:"rounds"`
	Bill   *calc.Bill  `json:"bill"`
	// MyPending lists this device's orders waiting for the PIN.
	MyPending []OrderView `json:"my_pending"`
	// OpenRequests are this table's unanswered Call waiter / Request bill kinds (C-42).
	OpenRequests []string `json:"open_requests"`
	// MergedInto is set when this table was merged into another: the phone now belongs there (W-35).
	MergedInto *uuid.UUID `json:"merged_into,omitempty"`
	// Games: whether PLAY GAME is offered here (Play Game PRD G-01, G-04), and the name this phone
	// gave when asking for the table, for the nickname (G-10).
	Games     GuestGames `json:"games"`
	GuestName string     `json:"guest_name"`
}

type GuestGames struct {
	Enabled bool `json:"enabled"`
}

// GuestSessionView: rounds, live item status and the running bill for a verified device (C-40, C-41).
func (s *Service) GuestSessionView(ctx context.Context, outletID, sessionID, deviceID uuid.UUID) (GuestSession, error) {
	q := s.db.Q()
	sd, err := floor.Membership(ctx, q, sessionID, deviceID)
	if err != nil {
		// Merged into another table? Then this phone moved with it: point the app there.
		if sess, e := q.GetSession(ctx, dbgen.GetSessionParams{OutletID: outletID, ID: sessionID}); e == nil && sess.MergedInto != nil {
			if _, e := floor.Membership(ctx, q, *sess.MergedInto, deviceID); e == nil {
				sv, _, e := s.floor.LoadSession(ctx, q, outletID, sessionID, false)
				if e != nil {
					return GuestSession{}, e
				}
				sv.Allergies = nil
				return GuestSession{Session: sv, Rounds: []OrderView{}, MyPending: []OrderView{}, OpenRequests: []string{}, MergedInto: sess.MergedInto}, nil
			}
		}
		return GuestSession{}, err
	}
	sv, _, err := s.floor.LoadSession(ctx, q, outletID, sessionID, false)
	if err != nil {
		return GuestSession{}, err
	}
	if sv.Status == floor.SessionClosed {
		sv.Allergies = nil // health data leaves guest-facing views when the session closes (10.2)
	}
	d, err := loadSessionData(ctx, q, outletID, sessionID)
	if err != nil {
		return GuestSession{}, err
	}
	out := GuestSession{Session: sv, Verified: sd.VerifiedAt != nil, Rounds: []OrderView{}, MyPending: []OrderView{}, OpenRequests: []string{}}
	if s.GamesConfigured {
		st, err := floor.Settings(ctx, q, outletID)
		if err != nil {
			return GuestSession{}, err
		}
		out.Games.Enabled = st.GamesEnabled
	}
	if out.Games.Enabled {
		// Only the game screen uses the name, so skip the query when games are off.
		if name, err := q.GetDeviceGuestName(ctx, dbgen.GetDeviceGuestNameParams{SessionID: &sessionID, GuestDeviceID: deviceID}); err == nil {
			out.GuestName = name
		} else if !db.IsNotFound(err) {
			return GuestSession{}, err
		}
	}
	reqs, err := q.ListSessionOpenServiceRequests(ctx, sessionID)
	if err != nil {
		return GuestSession{}, err
	}
	for _, r := range reqs {
		if !slices.Contains(out.OpenRequests, r.Kind) {
			out.OpenRequests = append(out.OpenRequests, r.Kind)
		}
	}
	rounds, waiting := d.rounds()
	// This phone's rounds not (yet) in the kitchen: waiting for the PIN or the waiter's approval,
	// or declined in the last 30 minutes (B-04).
	for _, w := range waiting {
		if w.PlacedByDevice != nil && *w.PlacedByDevice == deviceID &&
			(w.Status != "rejected" || (w.DecidedAt != nil && time.Since(*w.DecidedAt) < 30*time.Minute)) {
			out.MyPending = append(out.MyPending, w)
		}
	}
	if out.Verified {
		out.Rounds = rounds
		b := d.bill()
		out.Bill = &b
	}
	if sv.Status == floor.SessionClosed {
		// Each round carries its own allergy snapshot; clear those too (10.2). Staff views keep them.
		for i := range out.Rounds {
			out.Rounds[i].Allergies = nil
		}
		for i := range out.MyPending {
			out.MyPending[i].Allergies = nil
		}
	}
	return out, nil
}

type StaffSession struct {
	Session       floor.SessionView `json:"session"`
	Rounds        []OrderView       `json:"rounds"`
	WaitingForPIN []OrderView       `json:"waiting_for_pin"`
	// AwaitingApproval are guest rounds placed after Request bill (B-04).
	AwaitingApproval []OrderView    `json:"awaiting_approval"`
	Bill             calc.Bill      `json:"bill"`
	Payments         []StaffPayment `json:"payments"`
	// BillNumber is set once the session is closed.
	BillNumber *string `json:"bill_number"`
	// Requests are the table's open Call waiter / Request bill (C-42).
	Requests []floor.ServiceRequestView `json:"requests"`
	// MergedInto is set when this table was merged into another session (W-35).
	MergedInto *uuid.UUID `json:"merged_into,omitempty"`
}

// StaffSessionView is the waiter's table screen (W-23, W-30, W-40): PIN, devices, allergies,
// every round, orders waiting for the PIN, and the bill exactly as the guest sees it.
func (s *Service) StaffSessionView(ctx context.Context, outletID, sessionID uuid.UUID) (StaffSession, error) {
	q := s.db.Q()
	sv, _, err := s.floor.LoadSession(ctx, q, outletID, sessionID, true)
	if err != nil {
		return StaffSession{}, err
	}
	d, err := loadSessionData(ctx, q, outletID, sessionID)
	if err != nil {
		return StaffSession{}, err
	}
	rounds, waiting := d.rounds()
	out := StaffSession{Session: sv, Rounds: rounds, WaitingForPIN: []OrderView{}, AwaitingApproval: []OrderView{}, Bill: d.bill(), Payments: []StaffPayment{}, Requests: []floor.ServiceRequestView{}}
	for _, w := range waiting {
		switch w.Status {
		case "pending_pin":
			out.WaitingForPIN = append(out.WaitingForPIN, w)
		case "pending_approval":
			out.AwaitingApproval = append(out.AwaitingApproval, w)
		}
	}
	out.MergedInto = d.sess.MergedInto
	reqs, err := q.ListSessionOpenServiceRequests(ctx, sessionID)
	if err != nil {
		return StaffSession{}, err
	}
	for _, r := range reqs {
		out.Requests = append(out.Requests, floor.ServiceRequestView{ID: r.ID, Kind: r.Kind, Status: r.Status, CreatedAt: r.CreatedAt, SessionID: r.SessionID, TableNumber: sv.TableNumber})
	}
	pays, err := q.ListSessionPayments(ctx, sessionID)
	if err != nil {
		return StaffSession{}, err
	}
	for _, p := range pays {
		out.Payments = append(out.Payments, StaffPayment{ID: p.ID, Method: p.Method, Amount: p.Amount, Reference: p.Reference, At: p.CreatedAt})
	}
	if b, err := q.GetBillBySession(ctx, dbgen.GetBillBySessionParams{OutletID: outletID, SessionID: sessionID}); err == nil {
		n := fmt.Sprintf("%s/%06d", b.FinancialYear, b.BillNo)
		out.BillNumber = &n
	} else if !db.IsNotFound(err) {
		return StaffSession{}, err
	}
	return out, nil
}

type StaffPayment struct {
	ID        uuid.UUID `json:"id"`
	Method    string    `json:"method"`
	Amount    int64     `json:"amount"`
	Reference string    `json:"reference"`
	At        time.Time `json:"at"`
}
