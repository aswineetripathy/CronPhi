// Package app wires the modules into one HTTP handler (the modular monolith).
package app

import (
	"context"
	"net/http"
	"time"

	"github.com/aswineetripathy/cronphi/internal/admin"
	"github.com/aswineetripathy/cronphi/internal/auth"
	"github.com/aswineetripathy/cronphi/internal/events"
	"github.com/aswineetripathy/cronphi/internal/floor"
	"github.com/aswineetripathy/cronphi/internal/menu"
	"github.com/aswineetripathy/cronphi/internal/platform/config"
	"github.com/aswineetripathy/cronphi/internal/platform/crypto"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/idempotency"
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
	a.Floor = floor.NewService(d, cfg.PublicBaseURL)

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

	auth.NewHandlers(a.Auth, d, cfg.CookieSecure).Register(mux)
	events.NewServer(shutdown, d, a.Hub, a.Auth, cfg.AllowedOrigins).Register(mux)
	menu.NewHandlers(a.Menu).Register(mux)
	floor.NewHandlers(a.Floor).Register(mux)
	admin.NewHandlers(a.Admin).Register(mux)

	a.Handler = httpx.Chain(httpx.Routed(mux),
		httpx.RequestMeta(cfg.TrustProxy),
		httpx.Recover,
		httpx.Observe,
		httpx.SecurityHeaders(cfg.CookieSecure),
		a.Auth.Middleware,
		idempotency.Middleware(d),
	)
	return a, nil
}
