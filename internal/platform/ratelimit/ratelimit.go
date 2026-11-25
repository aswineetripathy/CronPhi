// Package ratelimit is an in-process fixed-window limiter keyed by an arbitrary string
// (IP, device, session). Limits are per instance; with N instances behind the load balancer
// the effective limit is at most N times the configured one.
package ratelimit

import (
	"math"
	"sync"
	"time"
)

type window struct {
	start time.Time
	count int
}

type Limiter struct {
	limit  int
	period time.Duration
	now    func() time.Time

	mu      sync.Mutex
	windows map[string]*window
	lastGC  time.Time
}

// New allows limit events per period for each key.
func New(limit int, period time.Duration) *Limiter {
	return &Limiter{limit: limit, period: period, now: time.Now, windows: map[string]*window{}}
}

// Blocked reports whether key has used up its window, without recording an event. Pair it with
// Allow to count only some outcomes (e.g. wrong PINs, not correct ones).
func (l *Limiter) Blocked(key string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	w, ok := l.windows[key]
	if !ok || now.Sub(w.start) >= l.period || w.count < l.limit {
		return false, 0
	}
	return true, max(1, int(math.Ceil(w.start.Add(l.period).Sub(now).Seconds())))
}

// Allow records one event for key. It returns whether it is allowed and, when not,
// the number of seconds until the window resets.
func (l *Limiter) Allow(key string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.lastGC) > l.period {
		for k, w := range l.windows {
			if now.Sub(w.start) >= l.period {
				delete(l.windows, k)
			}
		}
		l.lastGC = now
	}
	w, ok := l.windows[key]
	if !ok || now.Sub(w.start) >= l.period {
		w = &window{start: now}
		l.windows[key] = w
	}
	if w.count >= l.limit {
		retry := int(math.Ceil(w.start.Add(l.period).Sub(now).Seconds()))
		if retry < 1 {
			retry = 1
		}
		return false, retry
	}
	w.count++
	return true, 0
}
