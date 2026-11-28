// Package app wires the modules into one HTTP handler (the modular monolith).
package app

import (
	"context"
	"net/http"
	"regexp"
	"time"

	"github.com/aswineetripathy/cronphi/internal/admin"
	"github.com/aswineetripathy/cronphi/internal/auth"
	"github.com/aswineetripathy/cronphi/internal/billing"
	"github.com/aswineetripathy/cronphi/internal/events"
	"github.com/aswineetripathy/cronphi/internal/floor"
	"github.com/aswineetripathy/cronphi/internal/kitchen"
	"github.com/aswineetripathy/cronphi/internal/menu"
	"github.com/aswineetripathy/cronphi/internal/ordering"
	"github.com/aswineetripathy/cronphi/internal/platform/config"
	"github.com/aswineetripathy/cronphi/internal/platform/crypto"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/idempotency"
	"github.com/aswineetripathy/cronphi/internal/platform/web"
	"github.com/aswineetripathy/cronphi/internal/play"
	"github.com/aswineetripathy/cronphi/internal/reports"
	"github.com/aswineetripathy/cronphi/internal/training"
)

type App struct {
	Config  *config.Config
	DB      *db.DB
	Hub     *events.Hub
	Tailer  *events.Tailer
	Auth    *auth.Service
	Admin   *admin.Service
	Menu    *menu.Service
	Floor   *floor.Service
	Orders  *ordering.Service
	Kitchen *kitchen.Service
	Billing *billing.Service
	Handler http.Handler
}

// New builds the application. shutdown is cancelled when the process starts stopping; open
// WebSockets are then closed with "going away" so clients reconnect elsewhere and replay.
func New(shutdown context.Context, cfg *config.Config, d *db.DB) (*App, error) {
	sealer, err := crypto.NewSealer(cfg.EncryptionKey)
	if err != nil {
		return nil, err
	}
	a := &App{Config: cfg, DB: d, Hub: events.NewHub()}
	a.Tailer = events.NewTailer(d, a.Hub)
	a.Auth = auth.NewService(d, auth.Options{
		JWTSecret: cfg.JWTSecret, AccessTTL: cfg.AccessTokenTTL, RefreshTTL: cfg.RefreshTokenTTL, Sealer: sealer,
	})
	a.Admin = admin.NewService(d, a.Auth)
	a.Menu = menu.NewService(d)
	a.Tailer.OnEvent(func(ev events.Event) { a.Menu.InvalidateOn(ev.Type, ev.OutletID) })
	a.Admin.OnSettingsChanged = a.Menu.Invalidate
	a.Floor = floor.NewService(d, cfg.PublicBaseURL, sealer, cfg.LookupKey)
	a.Orders = ordering.NewService(d, a.Floor)
	a.Orders.GamesConfigured = cfg.GameTicketKey != nil
	a.Floor.GamesConfigured = cfg.GameTicketKey != nil
	a.Kitchen = kitchen.NewService(d, a.Orders)
	a.Billing = billing.NewService(d)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := d.Pool.Ping(ctx); err != nil {
			httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "database unavailable"})
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	mux.Handle("/", httpx.HandlerFunc(func(http.ResponseWriter, *http.Request) error {
		return httpx.NotFound("route")
	}))
	if cfg.WebDir != "" {
		wh, err := web.Handler(cfg.WebDir)
		if err != nil {
			return nil, err
		}
		mux.Handle("GET /", wh) // guest PWA and waiter app; other methods fall through to the JSON 404
	}

	auth.NewHandlers(a.Auth, d, cfg.CookieSecure).Register(mux)
	events.NewServer(shutdown, d, a.Hub, a.Auth, cfg.AllowedOrigins).Register(mux)
	menu.NewHandlers(a.Menu).Register(mux)
	fh := floor.NewHandlers(a.Floor)
	fh.Register(mux)
	fh.RegisterFloor(mux)
	admin.NewHandlers(a.Admin).Register(mux)
	ordering.NewHandlers(a.Orders).Register(mux)
	kitchen.NewHandlers(a.Kitchen, a.Orders).Register(mux)
	billing.NewHandlers(a.Billing).Register(mux)
	training.NewHandlers(training.NewService(d, a.Floor)).Register(mux)
	reports.NewHandlers(reports.NewService(d)).Register(mux)
	play.NewHandlers(play.NewService(d, cfg.GameTicketKey), cfg.GamesUpstream).Register(mux)

	a.Handler = httpx.Chain(httpx.Routed(mux),
		httpx.RequestMeta(cfg.TrustProxy),
		httpx.Recover,
		httpx.Observe,
		httpx.SecurityHeaders(cfg.CookieSecure),
		a.Auth.Middleware,
		idempotency.Middleware(d, func(r *http.Request) bool {
			return ordering.HandlesOwnIdempotency(r) || returnsSecret(r)
		}),
	)
	return a, nil
}

// secretRoutes return a secret exactly once (a staff PIN, a TOTP secret, a device token). Their
// responses must never be stored by the idempotency cache, which keeps response bodies for 24 h.
var secretRoutes = regexp.MustCompile(`^/api/v1/(admin/staff(/[^/]+/(reset-pin|reset-totp))?|admin/devices|admin/training/reset|guest/devices|guest/sessions/[^/]+/game-ticket)$`)

func returnsSecret(r *http.Request) bool { return secretRoutes.MatchString(r.URL.Path) }
