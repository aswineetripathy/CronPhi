// Package ticket is how a guest proves to the game server who they are (Play Game PRD 6.2). The
// backend signs a short claim with its Ed25519 private key; the game server checks it with the
// public key and never calls the database for it.
//
// Format: "g1." + base64url(JSON claims) + "." + base64url(signature over everything before it).
package ticket

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

const prefix = "g1."

// TTL is how long a ticket stays valid (PRD 6.2: two hours).
const TTL = 2 * time.Hour

type Claims struct {
	Outlet  uuid.UUID `json:"o"`
	Session uuid.UUID `json:"s"`
	Device  uuid.UUID `json:"d"`
	Table   string    `json:"t"`
	Nick    string    `json:"n"`
	Exp     int64     `json:"exp"` // unix seconds
}

var (
	ErrMalformed = errors.New("malformed ticket")
	ErrSignature = errors.New("bad ticket signature")
	ErrExpired   = errors.New("ticket expired")
)

var b64 = base64.RawURLEncoding

// Sign returns a ticket for c, signed with key.
func Sign(key ed25519.PrivateKey, c Claims) (string, error) {
	body, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	signed := prefix + b64.EncodeToString(body)
	return signed + "." + b64.EncodeToString(ed25519.Sign(key, []byte(signed))), nil
}

// Verify checks the signature and expiry and returns the claims.
func Verify(key ed25519.PublicKey, t string, now time.Time) (Claims, error) {
	var c Claims
	if len(t) > 2048 || !strings.HasPrefix(t, prefix) {
		return c, ErrMalformed
	}
	dot := strings.LastIndexByte(t, '.')
	if dot <= len(prefix) {
		return c, ErrMalformed
	}
	signed, sigPart := t[:dot], t[dot+1:]
	sig, err := b64.DecodeString(sigPart)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return c, ErrMalformed
	}
	if !ed25519.Verify(key, []byte(signed), sig) {
		return c, ErrSignature
	}
	body, err := b64.DecodeString(signed[len(prefix):])
	if err != nil {
		return c, ErrMalformed
	}
	if err := json.Unmarshal(body, &c); err != nil || c.Outlet == uuid.Nil || c.Session == uuid.Nil || c.Device == uuid.Nil {
		return c, ErrMalformed
	}
	if now.Unix() >= c.Exp {
		return c, ErrExpired
	}
	return c, nil
}

// PrivateKeyFromSeed parses a base64 Ed25519 seed (32 bytes), as kept in configuration.
func PrivateKeyFromSeed(s string) (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("must be a base64 Ed25519 seed (32 bytes)")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// PublicKeyFromBase64 parses a base64 Ed25519 public key (32 bytes).
func PublicKeyFromBase64(s string) (ed25519.PublicKey, error) {
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(k) != ed25519.PublicKeySize {
		return nil, errors.New("must be a base64 Ed25519 public key (32 bytes)")
	}
	return ed25519.PublicKey(k), nil
}
