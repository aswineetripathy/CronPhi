// Package feed connects the game server to the ordering system's event outbox, read-only: when a
// table's bill closes (session.closed) its players leave their rooms (G-52), and the admin's games
// switch (G-04) is read from the outlet's settings. It never writes to the database.
package feed

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/outlet"
)

const (
	channel      = "outbox_events"
	pollInterval = 2 * time.Second // safety net if a notification is missed
	settingsTTL  = 30 * time.Second
)

type Feed struct {
	db            *db.DB
	sessionClosed func(outlet, session uuid.UUID)
	lastSeq       int64
	wake          chan struct{}

	mu      sync.Mutex
	enabled map[uuid.UUID]cached
}

type cached struct {
	on bool
	at time.Time
}

func New(d *db.DB, sessionClosed func(outlet, session uuid.UUID)) *Feed {
	return &Feed{db: d, sessionClosed: sessionClosed, wake: make(chan struct{}, 1), enabled: map[uuid.UUID]cached{}}
}

// GamesEnabled reads the outlet's switch (cached briefly; refreshed at once when settings change).
// If the database can't be reached it keeps the last known answer, or allows games.
func (f *Feed) GamesEnabled(ctx context.Context, outletID uuid.UUID) bool {
	f.mu.Lock()
	c, ok := f.enabled[outletID]
	f.mu.Unlock()
	if ok && time.Since(c.at) < settingsTTL {
		return c.on
	}
	o, err := f.db.Q().GetOutlet(ctx, outletID)
	if err != nil {
		slog.Warn("games: outlet settings unavailable", "err", err)
		return !ok || c.on
	}
	st, err := outlet.ParseSettings(o.Settings)
	on := err == nil && st.GamesEnabled
	f.mu.Lock()
	f.enabled[outletID] = cached{on: on, at: time.Now()}
	f.mu.Unlock()
	return on
}

// Run follows the outbox from now on until ctx ends.
func (f *Feed) Run(ctx context.Context) error {
	seq, err := f.db.Q().MaxOutboxSeq(ctx)
	if err != nil {
		return err
	}
	f.lastSeq = seq
	go f.listen(ctx)
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-f.wake:
		case <-tick.C:
		}
		if err := f.drain(ctx); err != nil && ctx.Err() == nil {
			slog.Error("games: outbox read failed", "err", err)
		}
	}
}

func (f *Feed) poke() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *Feed) drain(ctx context.Context) error {
	q := f.db.Q()
	for {
		rows, err := q.ListOutboxAfter(ctx, dbgen.ListOutboxAfterParams{Seq: f.lastSeq, Limit: 500})
		if err != nil {
			return err
		}
		for _, r := range rows {
			f.handle(r)
			f.lastSeq = r.Seq
		}
		if len(rows) < 500 {
			return nil
		}
	}
}

func (f *Feed) handle(r dbgen.OutboxEvent) {
	switch r.Type {
	case "session.closed": // emitted to several topics; removing players is idempotent
		var p struct {
			SessionID uuid.UUID `json:"session_id"`
		}
		if json.Unmarshal(r.Payload, &p) == nil && p.SessionID != uuid.Nil {
			f.sessionClosed(r.OutletID, p.SessionID)
		}
	case "menu.updated": // settings changes are announced this way (they carry the dietary tags too)
		var p struct {
			Entity string `json:"entity"`
		}
		if json.Unmarshal(r.Payload, &p) == nil && p.Entity == "settings" {
			f.mu.Lock()
			delete(f.enabled, r.OutletID)
			f.mu.Unlock()
		}
	}
}

func (f *Feed) listen(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		err := f.listenOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		slog.Warn("games: outbox listener disconnected; retrying", "err", err, "in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (f *Feed) listenOnce(ctx context.Context) error {
	conn, err := f.db.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	pg := conn.Hijack() // carries LISTEN state; never returned to the pool
	defer pg.Close(context.WithoutCancel(ctx))
	if _, err := pg.Exec(ctx, "LISTEN "+channel); err != nil {
		return err
	}
	f.poke()
	for {
		if _, err := pg.WaitForNotification(ctx); err != nil {
			return err
		}
		f.poke()
	}
}
