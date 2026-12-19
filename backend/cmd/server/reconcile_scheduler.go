package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"self-sync-webdav/backend/internal/storage"
)

// defaultReconcileInterval is how often the attachment counters are re-measured
// against the filesystem. Startup already reconciles once; this catches drift
// that accumulates while the process runs.
const defaultReconcileInterval = 24 * time.Hour

// reconcileTimeout bounds one sweep so a slow disk cannot pin the goroutine
// indefinitely. A sweep walks every account directory in turn.
const reconcileTimeout = 30 * time.Minute

// startReconcileScheduler runs Store.ReconcileAll periodically until stop is
// called. The first sweep is deferred by one interval on purpose: Open already
// reconciled, so running again immediately would only duplicate startup work.
//
// A failed sweep is logged and retried next round. It never sets
// recovery_required, because the files themselves did not change; only the
// cached counters may have drifted.
func startReconcileScheduler(ctx context.Context, store *storage.Store, interval time.Duration) func() {
	if interval <= 0 {
		interval = defaultReconcileInterval
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTimer(interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			sweepCtx, stop := context.WithTimeout(ctx, reconcileTimeout)
			if err := store.ReconcileAll(sweepCtx); err != nil && ctx.Err() == nil {
				slog.Warn("reconcile attachment usage", "error", err)
			}
			stop()
			timer.Reset(interval)
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// reconcileInterval reads RECONCILE_INTERVAL, defaulting to daily. A value of 0
// disables the scheduler, which is useful for tests and for operators who
// reconcile out of band.
func reconcileInterval() (time.Duration, error) {
	value := os.Getenv("RECONCILE_INTERVAL")
	if value == "" {
		return defaultReconcileInterval, nil
	}
	if value == "off" {
		return 0, nil
	}
	interval, err := time.ParseDuration(value)
	if err != nil || interval < 0 {
		return 0, errInvalidInterval
	}
	return interval, nil
}

var errInvalidInterval = errors.New(
	"RECONCILE_INTERVAL must be a positive duration such as 24h, or off or a zero duration to disable")
