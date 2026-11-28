package ordering

import (
	"errors"

	"github.com/google/uuid"
	"net/http"
	"regexp"
	"time"

	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/idempotency"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
	"github.com/aswineetripathy/cronphi/internal/platform/ratelimit"
)

type Handlers struct {
	svc *Service
	// 10.2: 30 orders per session per hour; PIN brute force capped per IP.
	ordersBySession *ratelimit.Limiter
	pinFailuresByIP *ratelimit.Limiter
	approvals       *ratelimit.Limiter // failed manager approvals per staff member
}

func NewHandlers(s *Service) *Handlers {
	return &Handlers{
		svc:             s,
		ordersBySession: ratelimit.New(30, time.Hour),
		pinFailuresByIP: ratelimit.New(30, 10*time.Minute),
		approvals:       ratelimit.New(10, 10*time.Minute),
	}
}

var orderPath = regexp.MustCompile(`^/api/v1/(guest|staff)/sessions/[^/]+/orders$`)

// HandlesOwnIdempotency reports the routes that enforce Idempotency-Key in their own transaction.
func HandlesOwnIdempotency(r *http.Request) bool { return orderPath.MatchString(r.URL.Path) }

func (h *Handlers) Register(mux *http.ServeMux) {
	guest := identity.Guest()
	floorStaff := identity.Staff(identity.RoleWaiter, identity.RoleManager)

	mux.Handle("POST /api/v1/guest/sessions/{id}/orders/quote", identity.Guard(guest, h.quote))
	mux.Handle("POST /api/v1/guest/sessions/{id}/orders", identity.Guard(guest, h.placeGuest))
	mux.Handle("POST /api/v1/guest/sessions/{id}/verify", identity.Guard(guest, h.verifyGuest))
	mux.Handle("POST /api/v1/guest/tables/{table_id}/join", identity.Guard(guest, h.joinWithPIN))
	mux.Handle("GET /api/v1/guest/sessions/{id}", identity.Guard(guest, h.guestSession))

	mux.Handle("GET /api/v1/staff/sessions/{id}", identity.Guard(floorStaff, h.staffSession))
	mux.Handle("POST /api/v1/staff/sessions/{id}/orders", identity.Guard(floorStaff, h.placeStaff))
	mux.Handle("POST /api/v1/staff/order-items/serve", identity.Guard(floorStaff, h.serve))
	mux.Handle("POST /api/v1/staff/order-items/{id}/void", identity.Guard(floorStaff, h.void))
	mux.Handle("GET /api/v1/staff/managers", identity.Guard(floorStaff, h.managers))
	mux.Handle("POST /api/v1/staff/orders/{id}/approve", identity.Guard(floorStaff, h.approveRound))
	mux.Handle("POST /api/v1/staff/orders/{id}/reject", identity.Guard(floorStaff, h.rejectRound))
}

// approveRound: POST /staff/orders/{id}/approve — a guest round placed after Request bill (B-04).
func (h *Handlers) approveRound(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	p := principal(r)
	out, err := h.svc.ApproveRound(r.Context(), p.OutletID, id, p.StaffID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

type rejectRequest struct {
	Reason string `json:"reason" validate:"max=200"`
}

func (h *Handlers) rejectRound(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var req rejectRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	p := principal(r)
	if err := h.svc.RejectRound(r.Context(), p.OutletID, id, p.StaffID, req.Reason); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type serveRequest struct {
	ItemIDs []uuid.UUID `json:"item_ids" validate:"required,min=1,max=200"`
}

func (h *Handlers) serve(w http.ResponseWriter, r *http.Request) error {
	var req serveRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if err := h.svc.Serve(r.Context(), principal(r).OutletID, req.ItemIDs); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type voidRequest struct {
	Reason string `json:"reason" validate:"required,max=200"`
	Approval
}

func (h *Handlers) void(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var req voidRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if blocked, retry := h.approvals.Blocked(principal(r).Scope()); blocked {
		return httpx.TooManyRequests(retry)
	}
	err = h.svc.Void(r.Context(), principal(r).OutletID, id, req.Reason, req.Approval)
	if errors.Is(err, ErrApprovalFailed) {
		h.approvals.Allow(principal(r).Scope())
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// managers lists who can approve on this device (W-33: manager PIN on the same device).
func (h *Handlers) managers(w http.ResponseWriter, r *http.Request) error {
	rows, err := h.svc.Managers(r.Context(), principal(r).OutletID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"managers": rows})
	return nil
}

func principal(r *http.Request) *identity.Principal { return identity.FromContext(r.Context()) }

func idempotencyKey(r *http.Request) (string, error) {
	k := r.Header.Get(idempotency.Header)
	if k == "" || len(k) > 128 {
		return "", httpx.FieldError(idempotency.Header, "header is required (1–128 characters) so retries never create two orders")
	}
	return k, nil
}

func (h *Handlers) quote(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var c Cart
	if err := httpx.Decode(r, &c); err != nil {
		return err
	}
	p := principal(r)
	out, err := h.svc.QuoteCart(r.Context(), p.OutletID, id, p.DeviceID, c)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

type guestOrderRequest struct {
	Items []CartLine `json:"items" validate:"required,min=1,max=50,dive"`
	Tags  []string   `json:"tags,omitempty" validate:"max=10,dive,required,max=30"`
	PIN   string     `json:"pin" validate:"omitempty,len=4,numeric"`
}

type verifyRequest struct {
	PIN string `json:"pin" validate:"required,len=4,numeric"`
}

// verifyGuest: POST /guest/sessions/{id}/verify — the table PIN without an order, for a phone that
// joined the table to play a game (Play Game 6.2 needs a verified device). Same rules as the PIN at
// the first order: per-device lockout, table-wide regeneration and the per-IP limit (10.2).
func (h *Handlers) verifyGuest(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var req verifyRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if err := h.checkPIN(r, id, req.PIN); err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"verified": true})
	return nil
}

// joinWithPIN: POST /guest/tables/{table_id}/join — a phone picks an occupied table from the list
// (no QR code) to join friends there. Without the QR code there is no sign the phone is at the
// table, so the table PIN is required at once (same rules as verifyGuest: per-device lockout,
// table-wide regeneration, per-IP limit). With the right PIN the phone is in, verified: it can see
// the table's orders, order and play.
func (h *Handlers) joinWithPIN(w http.ResponseWriter, r *http.Request) error {
	tableID, err := httpx.PathUUID(r, "table_id")
	if err != nil {
		return err
	}
	var req verifyRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	p := principal(r)
	if blocked, retry := h.pinFailuresByIP.Blocked(httpx.ClientIP(r.Context()).String()); blocked {
		return httpx.TooManyRequests(retry)
	}
	sessionID, err := h.svc.floor.OpenSessionOfTable(r.Context(), p.OutletID, tableID)
	if err != nil {
		return err
	}
	j, err := h.svc.floor.Join(r.Context(), p.OutletID, p.DeviceID, sessionID)
	if err != nil {
		return err
	}
	if err := h.checkPIN(r, sessionID, req.PIN); err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"session_id": sessionID, "table_number": j.Session.TableNumber})
	return nil
}

// checkPIN verifies the device with pin, counting wrong PINs against the caller's IP.
func (h *Handlers) checkPIN(r *http.Request, sessionID uuid.UUID, pin string) error {
	p := principal(r)
	ip := httpx.ClientIP(r.Context()).String()
	if blocked, retry := h.pinFailuresByIP.Blocked(ip); blocked {
		return httpx.TooManyRequests(retry)
	}
	err := h.svc.VerifyDevice(r.Context(), p.OutletID, sessionID, p.DeviceID, pin)
	var he *httpx.Error
	if errors.As(err, &he) && (he.Code == "pin_incorrect" || he.Code == "pin_locked") {
		h.pinFailuresByIP.Allow(ip)
	}
	return err
}

func (h *Handlers) placeGuest(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	key, err := idempotencyKey(r)
	if err != nil {
		return err
	}
	var req guestOrderRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if blocked, retry := h.ordersBySession.Blocked(id.String()); blocked {
		return httpx.TooManyRequests(retry)
	}
	p := principal(r)
	if req.PIN != "" {
		if err := h.checkPIN(r, id, req.PIN); err != nil {
			return err
		}
	}
	res, err := h.svc.PlaceGuestOrder(r.Context(), p.OutletID, id, p.DeviceID, key, Cart{Items: req.Items, Tags: req.Tags})
	if err != nil {
		return err
	}
	if !res.Replayed {
		h.ordersBySession.Allow(id.String())
	}
	writePlaced(w, res)
	return nil
}

func (h *Handlers) placeStaff(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	key, err := idempotencyKey(r)
	if err != nil {
		return err
	}
	var c Cart
	if err := httpx.Decode(r, &c); err != nil {
		return err
	}
	p := principal(r)
	res, err := h.svc.PlaceStaffOrder(r.Context(), p.OutletID, id, p.StaffID, key, c)
	if err != nil {
		return err
	}
	writePlaced(w, res)
	return nil
}

// writePlaced: 201 for a new confirmed round, 200 for a replay of one, 202 while waiting for the PIN.
func writePlaced(w http.ResponseWriter, res PlaceResult) {
	status := http.StatusCreated
	switch {
	case res.Status == ResultPINRequired, res.Status == ResultAwaitingApproval:
		status = http.StatusAccepted
	case res.Replayed:
		status = http.StatusOK
	}
	httpx.WriteJSON(w, status, res)
}

func (h *Handlers) guestSession(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	p := principal(r)
	out, err := h.svc.GuestSessionView(r.Context(), p.OutletID, id, p.DeviceID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) staffSession(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.StaffSessionView(r.Context(), principal(r).OutletID, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}
