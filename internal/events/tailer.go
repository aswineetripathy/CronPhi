package events

import (
	"context"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
)

const (
	notifyChannel = "outbox_events"
	batchSize     = 500
	pollInterval  = time.Second // safety net if a NOTIFY is missed (e.g. while reconnecting)
	janitorEvery  = 10 * time.Minute
)

var (
	eventsDelivered = promauto.NewCounter(prometheus.CounterOpts{
		Name: "events_delivered_total", Help: "Outbox events delivered to this instance's hub.",
	})
	outboxLag = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "outbox_lag_seconds", Help: "Age of the oldest unpublished outbox event (0 when none).",
	})
)

// Tailer follows the outbox and pushes every committed event to the local hub. Every instance runs
// one, so a device connected to any instance receives events written by any instance.
type Tailer struct {
	db      *db.DB
	hub     *Hub
	lastSeq int64
	wake    chan struct{}
	hooks   []func(Event)
}

// OnEvent registers fn to run for every committed event (from any instance) before it is pushed to
// clients, e.g. to invalidate caches so a client reloading on the event gets fresh data.
// Register hooks before Run.
func (t *Tailer) OnEvent(fn func(Event)) { t.hooks = append(t.hooks, fn) }

func NewTailer(d *db.DB, hub *Hub) *Tailer {
	return &Tailer{db: d, hub: hub, wake: make(chan struct{}, 1)}
}

// Run blocks until ctx is cancelled.
func (t *Tailer) Run(ctx context.Context) error {
	seq, err := t.db.Q().MaxOutboxSeq(ctx)
	if err != nil {
		return err
	}
	t.lastSeq = seq
	go t.listen(ctx)
	go t.janitor(ctx)
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.wake:
		case <-tick.C:
		}
		if err := t.drain(ctx); err != nil && ctx.Err() == nil {
			slog.Error("outbox drain failed", "err", err)
		}
	}
}

func (t *Tailer) poke() {
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// drain delivers every event after lastSeq.
func (t *Tailer) drain(ctx context.Context) error {
	q := t.db.Q()
	for {
		rows, err := q.ListOutboxAfter(ctx, dbgen.ListOutboxAfterParams{Seq: t.lastSeq, Limit: batchSize})
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		for _, r := range rows {
			ev := fromRow(r)
			for _, h := range t.hooks {
				h(ev)
			}
			t.hub.Publish(ev)
			eventsDelivered.Inc()
		}
		first, last := rows[0].Seq, rows[len(rows)-1].Seq
		t.lastSeq = last
		if err := q.MarkOutboxPublished(ctx, dbgen.MarkOutboxPublishedParams{FromSeq: first, ToSeq: last}); err != nil {
			return err
		}
		if len(rows) < batchSize {
			break
		}
	}
	created, err := q.OldestUnpublishedOutbox(ctx)
	switch {
	case db.IsNotFound(err):
		outboxLag.Set(0)
	case err != nil:
		return err
	default:
		outboxLag.Set(time.Since(created).Seconds())
	}
	return nil
}

// listen holds a dedicated connection on LISTEN outbox_events and pokes the drain loop on every
// notification, reconnecting with backoff.
func (t *Tailer) listen(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		err := t.listenOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		slog.Warn("outbox listener disconnected; retrying", "err", err, "in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (t *Tailer) listenOnce(ctx context.Context) error {
	conn, err := t.db.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	// The connection carries LISTEN state; never hand it back to the pool.
	pg := conn.Hijack()
	defer pg.Close(context.WithoutCancel(ctx))
	if _, err := pg.Exec(ctx, "LISTEN "+notifyChannel); err != nil {
		return err
	}
	t.poke() // catch anything committed while we were not listening
	for {
		if _, err := pg.WaitForNotification(ctx); err != nil {
			return err
		}
		t.poke()
	}
}

// janitor purges outbox events past the 24 h replay window and other expired rows.
func (t *Tailer) janitor(ctx context.Context) {
	tick := time.NewTicker(janitorEvery)
	defer tick.Stop()
	for {
		q := t.db.Q()
		if n, err := q.DeleteOldOutbox(ctx); err != nil && ctx.Err() == nil {
			slog.Error("outbox purge failed", "err", err)
		} else if n > 0 {
			slog.Info("outbox purged", "rows", n)
		}
		if _, err := q.DeleteOldIdempotencyKeys(ctx); err != nil && ctx.Err() == nil {
			slog.Error("idempotency purge failed", "err", err)
		}
		if _, err := q.DeleteExpiredRefreshTokens(ctx); err != nil && ctx.Err() == nil {
			slog.Error("refresh token purge failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
