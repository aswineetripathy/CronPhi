package ratelimit

import (
	"testing"
	"time"
)

func TestLimiter(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l := New(3, time.Minute)
	l.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatalf("event %d should be allowed", i)
		}
	}
	ok, retry := l.Allow("a")
	if ok || retry != 60 {
		t.Fatalf("4th event: ok=%v retry=%d, want blocked with 60s", ok, retry)
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("other key must have its own window")
	}
	now = now.Add(time.Minute)
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("window should reset after the period")
	}
}
