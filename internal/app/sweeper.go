package app

import (
	"context"
	"log/slog"
	"time"
)

const sweepEvery = 15 * time.Second

// Sweep runs one pass of the time-based transitions: seat requests past 10 min (C-06) and orders
// that waited 15 min for a PIN (section 4). Each is an UPDATE … RETURNING, so instances running it
// concurrently never expire (or announce) the same row twice.
func (a *App) Sweep(ctx context.Context) {
	if n, err := a.Floor.ExpireSeatRequests(ctx); err != nil && ctx.Err() == nil {
		slog.Error("expire seat requests", "err", err)
	} else if n > 0 {
		slog.Info("seat requests expired", "count", n)
	}
	if n, err := a.Orders.ExpirePendingOrders(ctx); err != nil && ctx.Err() == nil {
		slog.Error("expire pending orders", "err", err)
	} else if n > 0 {
		slog.Info("pending-PIN orders expired", "count", n)
	}
}

// RunSweeper calls Sweep every 15 s, and the 90-day allergy purge (10.2) hourly, until ctx is cancelled.
func (a *App) RunSweeper(ctx context.Context) {
	t := time.NewTicker(sweepEvery)
	defer t.Stop()
	var lastPurge time.Time
	for {
		a.Sweep(ctx)
		if time.Since(lastPurge) > time.Hour {
			lastPurge = time.Now()
			if n, err := a.Billing.PurgeAllergies(ctx); err != nil && ctx.Err() == nil {
				slog.Error("allergy purge", "err", err)
			} else if n > 0 {
				slog.Info("allergy data purged after 90 days", "rows", n)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
