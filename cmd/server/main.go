// Command server runs the CronPhi backend.
//
//	server [serve]                 run the API (migrates first when MIGRATE_ON_START=true)
//	server migrate up|down|status  manage the schema
//	server bootstrap -outlet ... -admin-email ... -admin-name ...
//	                               create the first outlet and admin (password from BOOTSTRAP_ADMIN_PASSWORD)
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "time/tzdata" // outlet time zones resolve even in minimal container images

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/aswineetripathy/cronphi/internal/admin"
	"github.com/aswineetripathy/cronphi/internal/app"
	"github.com/aswineetripathy/cronphi/internal/platform/config"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		var he *httpx.Error
		if errors.As(err, &he) {
			fmt.Fprintf(os.Stderr, "error: %s: %s %v\n", he.Code, he.Message, he.Details)
		} else {
			fmt.Fprintln(os.Stderr, "error:", err)
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	setupLogging(cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	d, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer d.Close()

	switch cmd {
	case "serve":
		return serve(ctx, cfg, d)
	case "migrate":
		sub := "up"
		if len(args) > 0 {
			sub = args[0]
		}
		return db.Migrate(ctx, d, sub)
	case "bootstrap":
		return bootstrap(ctx, cfg, d, args)
	}
	return fmt.Errorf("unknown command %q (serve, migrate, bootstrap)", cmd)
}

func setupLogging(level string) {
	var l slog.Level
	if err := l.UnmarshalText([]byte(level)); err != nil {
		l = slog.LevelInfo
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: l})))
}

func serve(ctx context.Context, cfg *config.Config, d *db.DB) error {
	if cfg.MigrateOnStart {
		if err := db.Migrate(ctx, d, "up"); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	a, err := app.New(ctx, cfg, d)
	if err != nil {
		return err
	}

	tailerCtx, stopTailer := context.WithCancel(context.WithoutCancel(ctx))
	defer stopTailer()
	tailerDone := make(chan error, 1)
	go func() { tailerDone <- a.Tailer.Run(tailerCtx) }()
	go a.RunSweeper(tailerCtx)

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           a.Handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	metrics := &http.Server{Addr: cfg.MetricsAddr, Handler: promhttp.Handler(), ReadHeaderTimeout: 5 * time.Second}

	errc := make(chan error, 2)
	go func() {
		slog.Info("http listening", "addr", cfg.HTTPAddr)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()
	go func() {
		if err := metrics.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			errc <- fmt.Errorf("metrics: %w", err)
		}
	}()

	select {
	case <-ctx.Done():
		slog.Info("shutting down")
	case err := <-errc:
		return err
	case err := <-tailerDone:
		return fmt.Errorf("outbox tailer stopped: %w", err)
	}
	sctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	err = srv.Shutdown(sctx) // WebSockets were already told to go away via ctx
	_ = metrics.Shutdown(sctx)
	stopTailer()
	return err
}

func bootstrap(ctx context.Context, cfg *config.Config, d *db.DB, args []string) error {
	fs := flag.NewFlagSet("bootstrap", flag.ContinueOnError)
	outletName := fs.String("outlet", "", "outlet name (required)")
	tz := fs.String("timezone", "Asia/Kolkata", "IANA time zone")
	currency := fs.String("currency", "INR", "ISO 4217 currency code")
	domain := fs.String("domain", "", "outlet domain for QR links (optional)")
	adminName := fs.String("admin-name", "", "admin display name (required)")
	adminEmail := fs.String("admin-email", "", "admin email (required)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	password := os.Getenv("BOOTSTRAP_ADMIN_PASSWORD")
	if *outletName == "" || *adminName == "" || *adminEmail == "" || password == "" {
		fs.Usage()
		return errors.New("-outlet, -admin-name, -admin-email and BOOTSTRAP_ADMIN_PASSWORD are required")
	}
	if err := db.Migrate(ctx, d, "up"); err != nil {
		return err
	}
	a, err := app.New(ctx, cfg, d)
	if err != nil {
		return err
	}
	res, err := a.Admin.Bootstrap(ctx, admin.BootstrapInput{
		OutletName: *outletName, Timezone: *tz, Currency: strings.ToUpper(*currency), Domain: *domain,
		AdminName: *adminName, AdminEmail: *adminEmail, AdminPassword: password,
	})
	if err != nil {
		return err
	}
	fmt.Printf("Outlet:   %s (%s)\n", res.Outlet.Name, res.Outlet.ID)
	fmt.Printf("Admin:    %s <%s> (%s)\n", res.Admin.Name, *res.Admin.Email, res.Admin.ID)
	fmt.Println()
	fmt.Println("Add this account to an authenticator app now; it is shown only once:")
	fmt.Printf("  secret: %s\n  uri:    %s\n", res.Secrets.TOTPSecret, res.Secrets.TOTPProvisionURI)
	return nil
}
