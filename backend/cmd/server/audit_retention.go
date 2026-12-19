package main

import (
	"context"
	"log/slog"
	"time"

	"self-sync-webdav/backend/internal/repository"
)

const (
	// pruneBatchTimeout bounds one prune statement. The sweeper shares the single
	// SQLite connection with request authentication, so a slow delete must not
	// hold it.
	pruneBatchTimeout = 500 * time.Millisecond
	// pruneIdleInterval is how long to wait once the backlog is cleared.
	pruneIdleInterval = 5 * time.Minute
	// pruneCatchUpInterval is the short wait after a full batch, which means more
	// rows are waiting.
	pruneCatchUpInterval = 250 * time.Millisecond
)

func startSyncLogRetention(ctx context.Context, users *repository.Accounts) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTimer(0)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			batchCtx, cancelBatch := context.WithTimeout(ctx, pruneBatchTimeout)
			more, err := users.PruneSyncLogs(batchCtx)
			cancelBatch()
			if err != nil && ctx.Err() == nil {
				slog.Warn("prune WebDAV audit log", "error", err)
			}
			interval := pruneIdleInterval
			if more {
				interval = pruneCatchUpInterval
			}
			timer.Reset(interval)
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
