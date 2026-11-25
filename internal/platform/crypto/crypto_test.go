package crypto

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestHashSecret(t *testing.T) {
	h, err := HashSecret("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("unexpected hash format %q", h)
	}
	if ok, err := VerifySecret("correct horse", h); err != nil || !ok {
		t.Fatalf("verify own secret: ok=%v err=%v", ok, err)
	}
	if ok, _ := VerifySecret("wrong", h); ok {
		t.Fatal("wrong secret verified")
	}
	h2, _ := HashSecret("correct horse")
	if h == h2 {
		t.Fatal("salt not random")
	}
	if _, err := VerifySecret("x", "$2a$10$bcrypt"); err == nil {
		t.Fatal("expected error for foreign hash format")
	}
}

// RFC 6238 appendix B vectors (SHA-1), truncated to 6 digits.
func TestTOTPVectors(t *testing.T) {
	secret := b32.EncodeToString([]byte("12345678901234567890"))
	for _, tc := range []struct {
		unix int64
		code string
	}{{59, "287082"}, {1111111109, "081804"}, {1234567890, "005924"}, {2000000000, "279037"}} {
		got, err := TOTPCode(secret, time.Unix(tc.unix, 0))
		if err != nil || got != tc.code {
			t.Errorf("t=%d: got %s, want %s (err %v)", tc.unix, got, tc.code, err)
		}
	}
}

func TestVerifyTOTPWindow(t *testing.T) {
	secret, err := NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	prev, _ := TOTPCode(secret, now.Add(-30*time.Second))
	cur, _ := TOTPCode(secret, now)
	old, _ := TOTPCode(secret, now.Add(-90*time.Second))
	if step, ok := VerifyTOTP(secret, cur, now); !ok || step != now.Unix()/30 {
		t.Fatalf("current code rejected (step %d)", step)
	}
	if _, ok := VerifyTOTP(secret, prev, now); !ok {
		t.Fatal("previous step should be accepted for clock drift")
	}
	if _, ok := VerifyTOTP(secret, old, now); ok && old != cur && old != prev {
		t.Fatal("code three steps old accepted")
	}
	if _, ok := VerifyTOTP(secret, "12345", now); ok {
		t.Fatal("short code accepted")
	}
	uri := TOTPProvisioningURI(secret, "CronPhi", "a@b.c")
	if !strings.HasPrefix(uri, "otpauth://totp/CronPhi:a@b.c?") || !strings.Contains(uri, "secret="+secret) {
		t.Fatalf("bad uri %s", uri)
	}
}

func TestSealer(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	s, err := NewSealer(key)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := s.Seal([]byte("4821"), []byte("session:1"))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := s.Open(ct, []byte("session:1"))
	if err != nil || string(pt) != "4821" {
		t.Fatalf("round trip: %q %v", pt, err)
	}
	if _, err := s.Open(ct, []byte("session:2")); err == nil {
		t.Fatal("ciphertext opened under a different AAD")
	}
	ct2, _ := s.Seal([]byte("4821"), []byte("session:1"))
	if bytes.Equal(ct, ct2) {
		t.Fatal("nonce reused")
	}
	if _, err := NewSealer(key[:16]); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestTokensAndRandom(t *testing.T) {
	tok, err := NewToken("gst_")
	if err != nil || !strings.HasPrefix(tok, "gst_") || len(tok) != 4+43 {
		t.Fatalf("token %q err %v", tok, err)
	}
	if len(HashToken(tok)) != 32 {
		t.Fatal("hash must be SHA-256")
	}
	code, err := RandomAlnum(8)
	if err != nil || len(code) != 8 {
		t.Fatalf("code %q", code)
	}
	for _, c := range code {
		if !strings.ContainsRune(alnum, c) {
			t.Fatalf("unexpected char %q", c)
		}
	}
	d, _ := RandomDigits(4)
	if len(d) != 4 || strings.Trim(d, "0123456789") != "" {
		t.Fatalf("digits %q", d)
	}
	if !bytes.Equal(Lookup([]byte("k"), "a", "b"), Lookup([]byte("k"), "a", "b")) || bytes.Equal(Lookup([]byte("k"), "ab"), Lookup([]byte("k"), "a", "b")) {
		t.Fatal("lookup must be deterministic and unambiguous")
	}
}
