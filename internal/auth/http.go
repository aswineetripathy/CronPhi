package auth

import (
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
	"github.com/aswineetripathy/cronphi/internal/platform/outlet"
	"github.com/aswineetripathy/cronphi/internal/platform/ratelimit"
)

const (
	RefreshCookieName = "cronphi_refresh"
	refreshCookiePath = "/api/v1/staff/auth"
	// DeviceHeader optionally binds a staff login to a registered waiter/admin device.
	DeviceHeader = "X-Device-Token"
)

// Middleware authenticates the Authorization header when present. Requests without one continue
// anonymously (endpoints decide via identity.Guard); a present but invalid header is rejected with 401.
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		if h == "" {
			next.ServeHTTP(w, r)
			return
		}
		p, err := s.Authenticate(r.Context(), h)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(identity.WithPrincipal(r.Context(), p)))
	})
}

type Handlers struct {
	svc          *Service
	db           *db.DB
	cookieSecure bool
	loginByIP    *ratelimit.Limiter
	loginByUser  *ratelimit.Limiter
	devicesByIP  *ratelimit.Limiter
}

func NewHandlers(svc *Service, d *db.DB, cookieSecure bool) *Handlers {
	return &Handlers{
		svc: svc, db: d, cookieSecure: cookieSecure,
		// Every guest and staff phone on the restaurant Wi-Fi shares one public IP, so per-IP
		// limits are sized for a full house (600 guest devices), not for one person.
		loginByIP:   ratelimit.New(60, 10*time.Minute),
		loginByUser: ratelimit.New(10, 10*time.Minute),
		devicesByIP: ratelimit.New(1200, time.Hour),
	}
}

func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/staff/auth/login", httpx.HandlerFunc(h.login))
	mux.Handle("POST /api/v1/staff/auth/refresh", httpx.HandlerFunc(h.refresh))
	mux.Handle("POST /api/v1/staff/auth/logout", httpx.HandlerFunc(h.logout))
	mux.Handle("GET /api/v1/staff/me", identity.Guard(identity.Staff(), h.me))
	mux.Handle("POST /api/v1/guest/devices", httpx.HandlerFunc(h.createGuestDevice))
}

type loginRequest struct {
	OutletID *uuid.UUID `json:"outlet_id"`
	Email    string     `json:"email" validate:"omitempty,email,max=254"`
	Password string     `json:"password" validate:"omitempty,max=256"`
	Phone    string     `json:"phone" validate:"omitempty,max=20"`
	PIN      string     `json:"pin" validate:"omitempty,len=6,numeric"`
	TOTPCode string     `json:"totp_code" validate:"omitempty,len=6,numeric"`
}

type staffView struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Roles []string  `json:"roles"`
}

type tokenResponse struct {
	AccessToken string    `json:"access_token"`
	TokenType   string    `json:"token_type"`
	ExpiresIn   int       `json:"expires_in"`
	ExpiresAt   time.Time `json:"expires_at"`
	OutletID    uuid.UUID `json:"outlet_id"`
	Staff       staffView `json:"staff"`
	MFA         bool      `json:"mfa"`
}

func (h *Handlers) login(w http.ResponseWriter, r *http.Request) error {
	ip := httpx.ClientIP(r.Context()).String()
	if ok, retry := h.loginByIP.Allow(ip); !ok {
		return httpx.TooManyRequests(retry)
	}
	var req loginRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	o, err := outlet.Resolve(r.Context(), h.db.Q(), r, req.OutletID)
	if err != nil {
		return err
	}
	ident := strings.ToLower(req.Email + "|" + req.Phone)
	if ok, retry := h.loginByUser.Allow(o.ID.String() + "|" + ident); !ok {
		return httpx.TooManyRequests(retry)
	}
	sess, err := h.svc.Login(r.Context(), LoginInput{
		OutletID: o.ID, Email: req.Email, Password: req.Password, Phone: req.Phone, PIN: req.PIN,
		TOTPCode: req.TOTPCode, DeviceToken: r.Header.Get(DeviceHeader),
	})
	if err != nil {
		return err
	}
	h.writeSession(w, sess)
	return nil
}

func (h *Handlers) refresh(w http.ResponseWriter, r *http.Request) error {
	c, err := r.Cookie(RefreshCookieName)
	if err != nil || c.Value == "" {
		return errRefreshInvalid
	}
	sess, err := h.svc.Refresh(r.Context(), c.Value)
	if err != nil {
		h.clearCookie(w)
		return err
	}
	h.writeSession(w, sess)
	return nil
}

func (h *Handlers) logout(w http.ResponseWriter, r *http.Request) error {
	if c, err := r.Cookie(RefreshCookieName); err == nil {
		if err := h.svc.Logout(r.Context(), c.Value); err != nil {
			return err
		}
	}
	h.clearCookie(w)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handlers) me(w http.ResponseWriter, r *http.Request) error {
	p := identity.FromContext(r.Context())
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"id": p.StaffID, "name": p.Name, "roles": p.Roles, "mfa": p.MFA, "outlet_id": p.OutletID,
		"device_id": nullableUUID(p.DeviceID),
	})
	return nil
}

func nullableUUID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

func (h *Handlers) writeSession(w http.ResponseWriter, s *Session) {
	http.SetCookie(w, &http.Cookie{
		Name: RefreshCookieName, Value: s.RefreshToken, Path: refreshCookiePath,
		Expires: s.RefreshExpiresAt, MaxAge: int(time.Until(s.RefreshExpiresAt).Seconds()),
		HttpOnly: true, Secure: h.cookieSecure, SameSite: http.SameSiteStrictMode,
	})
	httpx.WriteJSON(w, http.StatusOK, tokenResponse{
		AccessToken: s.AccessToken, TokenType: "Bearer",
		ExpiresIn: int(time.Until(s.AccessExpiresAt).Seconds()), ExpiresAt: s.AccessExpiresAt.UTC(),
		OutletID: s.Staff.OutletID,
		Staff:    staffView{ID: s.Staff.ID, Name: s.Staff.Name, Roles: s.Roles}, MFA: s.MFA,
	})
}

func (h *Handlers) clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: RefreshCookieName, Value: "", Path: refreshCookiePath, MaxAge: -1,
		HttpOnly: true, Secure: h.cookieSecure, SameSite: http.SameSiteStrictMode,
	})
}

type createGuestDeviceRequest struct {
	OutletID *uuid.UUID `json:"outlet_id"`
	QRCode   string     `json:"qr_code" validate:"omitempty,len=8,alphanum"`
}

// createGuestDevice: POST /guest/devices. The body is optional; a qr_code (from the scanned table link)
// pins the outlet, otherwise it is taken from the request host.
func (h *Handlers) createGuestDevice(w http.ResponseWriter, r *http.Request) error {
	if ok, retry := h.devicesByIP.Allow(httpx.ClientIP(r.Context()).String()); !ok {
		return httpx.TooManyRequests(retry)
	}
	var req createGuestDeviceRequest
	if err := httpx.DecodeOptional(r, &req); err != nil {
		return err
	}
	q := h.db.Q()
	var outletID *uuid.UUID
	if req.QRCode != "" {
		t, err := q.GetTableByQRCode(r.Context(), req.QRCode)
		if db.IsNotFound(err) {
			return httpx.NotFound("table")
		}
		if err != nil {
			return err
		}
		outletID = &t.OutletID
	} else {
		outletID = req.OutletID
	}
	o, err := outlet.Resolve(r.Context(), q, r, outletID)
	if err != nil {
		return err
	}
	token, gd, err := h.svc.CreateGuestDevice(r.Context(), o.ID, r.UserAgent())
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"device_id": gd.ID, "device_token": token, "outlet_id": o.ID,
	})
	return nil
}
