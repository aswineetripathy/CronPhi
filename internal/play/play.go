// Package play is the ordering backend's side of "Play Game While You Wait" (Play Game PRD): it
// issues signed game tickets to verified guests (6.2) and, when configured, passes /games/ws and
// /games/healthz to the separate game server (gamesvc). Games never touch the ordering data path.
package play

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/floor"
	"github.com/aswineetripathy/cronphi/internal/games/names"
	"github.com/aswineetripathy/cronphi/internal/games/ticket"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

type Service struct {
	db  *db.DB
	key ed25519.PrivateKey
	now func() time.Time
}

func NewService(d *db.DB, key ed25519.PrivateKey) *Service {
	return &Service{db: d, key: key, now: time.Now}
}

type TicketResult struct {
	Ticket    string    `json:"ticket"`
	ExpiresAt time.Time `json:"expires_at"`
	Nickname  string    `json:"nickname"`
	Table     string    `json:"table"`
}

func unavailable() error {
	return httpx.NewError(http.StatusServiceUnavailable, "games_unavailable", "Games are unavailable right now")
}

// Ticket signs a game ticket for a verified phone in an open session (PRD 6.2).
func (s *Service) Ticket(ctx context.Context, outletID, sessionID, deviceID uuid.UUID, nickname string) (TicketResult, error) {
	if s.key == nil {
		return TicketResult{}, unavailable()
	}
	nick, msg := names.Nickname(nickname)
	if msg != "" {
		return TicketResult{}, httpx.FieldError("nickname", msg)
	}
	q := s.db.Q()
	st, err := floor.Settings(ctx, q, outletID)
	if err != nil {
		return TicketResult{}, err
	}
	if !st.GamesEnabled {
		return TicketResult{}, httpx.Conflict("games_off", "Games are turned off right now")
	}
	sess, err := q.GetSession(ctx, dbgen.GetSessionParams{OutletID: outletID, ID: sessionID})
	if err != nil {
		return TicketResult{}, httpx.NotFound("session")
	}
	if sess.Status == floor.SessionClosed {
		return TicketResult{}, httpx.Conflict("session_closed", "This table's session has ended")
	}
	sd, err := floor.Membership(ctx, q, sessionID, deviceID)
	if err != nil {
		return TicketResult{}, err
	}
	if sd.VerifiedAt == nil {
		return TicketResult{}, httpx.Forbidden("Enter the table PIN with your first order to play")
	}
	t, err := q.GetTable(ctx, dbgen.GetTableParams{OutletID: outletID, ID: sess.TableID})
	if err != nil {
		return TicketResult{}, err
	}
	exp := s.now().Add(ticket.TTL)
	tk, err := ticket.Sign(s.key, ticket.Claims{Outlet: outletID, Session: sessionID, Device: deviceID, Table: t.Number, Nick: nick, Exp: exp.Unix()})
	if err != nil {
		return TicketResult{}, err
	}
	return TicketResult{Ticket: tk, ExpiresAt: exp.UTC(), Nickname: nick, Table: t.Number}, nil
}

// ---------------------------------------------------------------- HTTP

type Handlers struct {
	svc      *Service
	upstream *url.URL
	proxy    *httputil.ReverseProxy
}

func NewHandlers(s *Service, upstream *url.URL) *Handlers {
	h := &Handlers{svc: s, upstream: upstream}
	if upstream != nil {
		h.proxy = httputil.NewSingleHostReverseProxy(upstream)
		h.proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, _ error) {
			httpx.WriteError(w, r, unavailable())
		}
	}
	return h
}

func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/guest/sessions/{id}/game-ticket", identity.Guard(identity.Guest(), h.ticket))
	mux.HandleFunc("GET /games/healthz", h.pass)
	mux.HandleFunc("GET /games/ws", h.pass)
}

type ticketRequest struct {
	Nickname string `json:"nickname" validate:"max=60"`
}

func (h *Handlers) ticket(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var req ticketRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	p := identity.FromContext(r.Context())
	out, err := h.svc.Ticket(r.Context(), p.OutletID, id, p.DeviceID, req.Nickname)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// pass hands the game server's paths to gamesvc (the WebSocket upgrade included).
func (h *Handlers) pass(w http.ResponseWriter, r *http.Request) {
	if h.proxy == nil {
		httpx.WriteError(w, r, unavailable())
		return
	}
	// The http.Server's deadlines survive a hijack and would cut a long game connection.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	h.proxy.ServeHTTP(w, r)
}
