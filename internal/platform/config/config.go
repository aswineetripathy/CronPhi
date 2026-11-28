// Package config loads 12-factor configuration from environment variables.
package config

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aswineetripathy/cronphi/internal/games/ticket"
)

type Config struct {
	Env             string // "dev" or "prod"
	HTTPAddr        string
	MetricsAddr     string
	DatabaseURL     string
	MigrateOnStart  bool
	PublicBaseURL   string // used for QR links when an outlet has no domain
	CookieSecure    bool
	TrustProxy      bool     // honour X-Forwarded-For from the load balancer
	AllowedOrigins  []string // extra WebSocket/CORS origin patterns, e.g. "admin.example.com"
	JWTSecret       []byte   // HS256 signing key, >= 32 bytes
	EncryptionKey   []byte   // AES-256-GCM key for PINs and TOTP secrets, exactly 32 bytes
	LookupKey       []byte   // HMAC key for PIN uniqueness lookups, >= 32 bytes
	AccessTokenTTL  time.Duration
	RefreshTokenTTL time.Duration
	ShutdownTimeout time.Duration
	LogLevel        string
	// WebDir, when set, is the built web app (web/dist) served at / alongside the API.
	WebDir string
	// GameTicketKey signs game tickets (Play Game PRD 6.2); without it, games are unavailable.
	GameTicketKey ed25519.PrivateKey
	// GamesUpstream, when set, is the game server (gamesvc) that /games/ws and /games/healthz are
	// passed to. In production the load balancer may route /games/ws to it directly instead.
	GamesUpstream *url.URL
}

// Load reads configuration from the environment and validates it.
func Load() (*Config, error) {
	c := &Config{
		Env:             getenv("APP_ENV", "prod"),
		HTTPAddr:        getenv("HTTP_ADDR", ":8080"),
		MetricsAddr:     getenv("METRICS_ADDR", ":9090"),
		DatabaseURL:     os.Getenv("DATABASE_URL"),
		PublicBaseURL:   strings.TrimRight(getenv("PUBLIC_BASE_URL", "http://localhost:8080"), "/"),
		LogLevel:        getenv("LOG_LEVEL", "info"),
		WebDir:          os.Getenv("WEB_DIR"),
		AccessTokenTTL:  15 * time.Minute,
		RefreshTokenTTL: 12 * time.Hour,
		ShutdownTimeout: 20 * time.Second,
	}
	var errs []error
	var err error
	if c.MigrateOnStart, err = getbool("MIGRATE_ON_START", true); err != nil {
		errs = append(errs, err)
	}
	if c.CookieSecure, err = getbool("COOKIE_SECURE", c.Env != "dev"); err != nil {
		errs = append(errs, err)
	}
	if c.TrustProxy, err = getbool("TRUST_PROXY", false); err != nil {
		errs = append(errs, err)
	}
	if v := os.Getenv("ALLOWED_ORIGINS"); v != "" {
		for _, o := range strings.Split(v, ",") {
			if o = strings.TrimSpace(o); o != "" {
				c.AllowedOrigins = append(c.AllowedOrigins, o)
			}
		}
	}
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL is required"))
	}
	if c.JWTSecret, err = getkey("JWT_SECRET", 32, false); err != nil {
		errs = append(errs, err)
	}
	if c.EncryptionKey, err = getkey("ENCRYPTION_KEY", 32, true); err != nil {
		errs = append(errs, err)
	}
	if c.LookupKey, err = getkey("LOOKUP_KEY", 32, false); err != nil {
		errs = append(errs, err)
	}
	if v := os.Getenv("GAME_TICKET_KEY"); v != "" {
		if c.GameTicketKey, err = ticket.PrivateKeyFromSeed(v); err != nil {
			errs = append(errs, fmt.Errorf("GAME_TICKET_KEY %w", err))
		}
	}
	if v := os.Getenv("GAMES_UPSTREAM"); v != "" {
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("GAMES_UPSTREAM must be an http(s) URL, got %q", v))
		} else {
			c.GamesUpstream = u
		}
	}
	if c.Env != "dev" && c.Env != "prod" && c.Env != "test" {
		errs = append(errs, fmt.Errorf("APP_ENV must be dev, test or prod, got %q", c.Env))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return c, nil
}

func getenv(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

func getbool(k string, def bool) (bool, error) {
	v := os.Getenv(k)
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s: %w", k, err)
	}
	return b, nil
}

// getkey decodes a base64 (std or url, padded or not) secret. exact requires len == n, else len >= n.
func getkey(k string, n int, exact bool) ([]byte, error) {
	v := os.Getenv(k)
	if v == "" {
		return nil, fmt.Errorf("%s is required (base64, %d bytes)", k, n)
	}
	b, err := DecodeKey(v)
	if err != nil {
		return nil, fmt.Errorf("%s: not valid base64", k)
	}
	if exact && len(b) != n {
		return nil, fmt.Errorf("%s must decode to exactly %d bytes, got %d", k, n, len(b))
	}
	if !exact && len(b) < n {
		return nil, fmt.Errorf("%s must decode to at least %d bytes, got %d", k, n, len(b))
	}
	return b, nil
}

// DecodeKey accepts standard or URL-safe base64, with or without padding.
func DecodeKey(v string) ([]byte, error) {
	v = strings.TrimSpace(v)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(v); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("invalid base64")
}
