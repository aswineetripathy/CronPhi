package ticket

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSignVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Unix(1_800_000_000, 0)
	c := Claims{Outlet: uuid.New(), Session: uuid.New(), Device: uuid.New(), Table: "T4", Nick: "Asha", Exp: now.Add(TTL).Unix()}
	tk, err := Sign(priv, c)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Verify(pub, tk, now)
	if err != nil || got != c {
		t.Fatalf("verify: %v %+v", err, got)
	}
	if _, err := Verify(pub, tk, now.Add(TTL)); err != ErrExpired {
		t.Fatalf("expired: %v", err)
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := Verify(other, tk, now); err != ErrSignature {
		t.Fatalf("wrong key: %v", err)
	}
	// Changing the claims breaks the signature.
	dot := strings.LastIndexByte(tk, '.')
	forged := Claims{Outlet: c.Outlet, Session: c.Session, Device: c.Device, Table: "T1", Nick: "Asha", Exp: c.Exp}
	ftk, _ := Sign(priv, forged)
	if _, err := Verify(pub, ftk[:strings.LastIndexByte(ftk, '.')]+tk[dot:], now); err != ErrSignature {
		t.Fatalf("forged: %v", err)
	}
	for _, bad := range []string{"", "g1.", "g1.abc", "x" + tk, tk + "x"} {
		if _, err := Verify(pub, bad, now); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestKeysFromConfig(t *testing.T) {
	seed := make([]byte, 32)
	_, _ = rand.Read(seed)
	priv, err := PrivateKeyFromSeed(base64.StdEncoding.EncodeToString(seed))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := PublicKeyFromBase64(base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey)))
	if err != nil || !pub.Equal(priv.Public()) {
		t.Fatal("public key round trip")
	}
	if _, err := PrivateKeyFromSeed("short"); err == nil {
		t.Fatal("bad seed accepted")
	}
}
