// Command gamesvc is the game server for "Play Game While You Wait": rooms, PINs and game rules
// over WebSocket (/games/ws). It runs as its own process so games can never slow down or block
// ordering; if it is down, ordering keeps working and guests see "Games are unavailable right now".
//
//	gamesvc            serve
//	gamesvc keys       print a new ticket key pair (seed for the backend, public key for gamesvc)
//
// Environment: DATABASE_URL (read-only use: the outbox and outlet settings),
// GAME_TICKET_PUBLIC_KEY (base64 Ed25519), GAMES_HTTP_ADDR (default :8090), ALLOWED_ORIGINS
// (extra browser origins), LOG_LEVEL.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/games/feed"
	"github.com/aswineetripathy/cronphi/internal/games/server"
	"github.com/aswineetripathy/cronphi/internal/games/ticket"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "keys" {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		fmt.Println("GAME_TICKET_KEY=" + base64.StdEncoding.EncodeToString(priv.Seed()) + "   # backend (secret)")
		fmt.Println("GAME_TICKET_PUBLIC_KEY=" + base64.StdEncoding.EncodeToString(pub) + "   # gamesvc")
		return nil
	}
	level := slog.LevelInfo
	_ = level.UnmarshalText([]byte(os.Getenv("LOG_LEVEL")))
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})))

	pub, err := ticket.PublicKeyFromBase64(os.Getenv("GAME_TICKET_PUBLIC_KEY"))
	if err != nil {
		return fmt.Errorf("GAME_TICKET_PUBLIC_KEY %w (run: gamesvc keys)", err)
	}
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	addr := os.Getenv("GAMES_HTTP_ADDR")
	if addr == "" {
		addr = ":8090"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	d, err := db.Open(ctx, dbURL)
	if err != nil {
		return err
	}
	defer d.Close()

	cfg := server.Defaults()
	cfg.PublicKey = pub
	for _, o := range strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			cfg.OriginPatterns = append(cfg.OriginPatterns, o)
		}
	}
	var srv *server.Server
	f := feed.New(d, func(outlet, session uuid.UUID) { srv.SessionClosed(outlet, session) })
	cfg.GamesEnabled = f.GamesEnabled
	srv = server.New(cfg)
	go func() {
		if err := f.Run(ctx); err != nil {
			slog.Error("games: event feed stopped", "err", err)
			stop()
		}
	}()

	hs := &http.Server{Addr: addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- hs.ListenAndServe() }()
	slog.Info("games: listening", "addr", addr)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	// Rooms live in memory: a restart ends them (PRD 7.3). Deploy outside busy hours.
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return hs.Shutdown(sctx)
}
