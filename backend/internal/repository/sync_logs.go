package repository

import (
	"context"
	"database/sql"
	"fmt"

	"self-sync-webdav/backend/internal/audit"
)

const (
	syncLogLimit      = 250_000
	syncLogPruneBatch = 256
)

// SyncLogFilter narrows a sync_logs query. Zero values mean "no constraint".
type SyncLogFilter struct {
	// Username restricts the result to one account. Empty returns all accounts.
	Username string
	// FailuresOnly keeps only requests that did not succeed.
	FailuresOnly bool
	// BeforeID pages backwards: only rows with a smaller id are returned. The
	// dashboard passes the last id it saw, which walks the existing id DESC
	// indexes directly instead of re-reading the first page.
	BeforeID int64
	// Limit caps the number of returned rows. Non-positive applies the default.
	Limit int
}

// SyncLogEntry is one authored WebDAV request as returned by ListSyncLogs.
type SyncLogEntry struct {
	// ID is the row identifier, used as the pagination cursor.
	ID        int64
	RequestID string
	Username  string
	Method    string
	Path      string
	FileSize  int64
	Status    int
	Aborted   sql.NullBool
	LatencyMS int64
	ClientIP  string
	CreatedAt string
}

// DefaultSyncLogPageSize bounds a single log query so the dashboard cannot ask
// the single SQLite connection for an unbounded result.
const DefaultSyncLogPageSize = 200

// MaxSyncLogPageSize is the largest page a caller may request.
const MaxSyncLogPageSize = 1000

// SyncLogPageSize applies the default and maximum for a page of audit rows.
func SyncLogPageSize(limit int) int {
	if limit <= 0 {
		return DefaultSyncLogPageSize
	}
	return min(limit, MaxSyncLogPageSize)
}

// ListSyncLogs reads recent audit rows from the reader pool, newest first.
// Each combination of user, failure and cursor filters avoids a generic
// "no constraint, or it matches" form. That generic form makes the planner
// abandon every index on sync_logs and scan the whole table, which matters once
// the log reaches its 250000-row ceiling. Each statement below instead resolves
// the account once and then walks an index in id order.
func (a *Accounts) ListSyncLogs(ctx context.Context, filter SyncLogFilter) ([]SyncLogEntry, error) {
	limit := SyncLogPageSize(filter.Limit)
	const selectClause = `
		SELECT s.id, s.request_id, u.username, s.method, s.path, s.file_size,
			s.status_code, s.aborted, s.latency_ms, s.client_ip, s.created_at
		FROM sync_logs s JOIN users u ON u.id = s.user_id `
	// The cursor is folded into the opening WHERE with a leading AND so the four
	// combinations below compose without a second predicate builder. A cursor of
	// 0 means "first page" and is expressed as an always-true clause.
	const byUser = `WHERE s.user_id = (SELECT id FROM users WHERE username = ?) `
	const byUserFrom = `WHERE s.user_id = (SELECT id FROM users WHERE username = ?) AND s.id < ? `
	const fromCursor = `WHERE s.id < ? `
	const noCursor = `WHERE 1 = 1 `
	// The status predicate is written as a literal in every failure query so the
	// partial indexes are matched by construction, not by inference.
	const failures = `AND s.status_code >= 400 `

	var (
		rows *sql.Rows
		err  error
	)
	cursor := filter.BeforeID
	firstPage := cursor <= 0
	switch {
	case filter.Username != "" && filter.FailuresOnly && firstPage:
		rows, err = a.read.QueryContext(ctx,
			selectClause+byUser+failures+`ORDER BY s.id DESC LIMIT ?`,
			filter.Username, limit)
	case filter.Username != "" && filter.FailuresOnly:
		rows, err = a.read.QueryContext(ctx,
			selectClause+byUserFrom+failures+`ORDER BY s.id DESC LIMIT ?`,
			filter.Username, cursor, limit)
	case filter.Username != "" && firstPage:
		rows, err = a.read.QueryContext(ctx,
			selectClause+byUser+`ORDER BY s.id DESC LIMIT ?`,
			filter.Username, limit)
	case filter.Username != "":
		rows, err = a.read.QueryContext(ctx,
			selectClause+byUserFrom+`ORDER BY s.id DESC LIMIT ?`,
			filter.Username, cursor, limit)
	case filter.FailuresOnly && firstPage:
		rows, err = a.read.QueryContext(ctx,
			selectClause+`WHERE s.status_code >= 400 ORDER BY s.id DESC LIMIT ?`,
			limit)
	case filter.FailuresOnly:
		rows, err = a.read.QueryContext(ctx,
			selectClause+fromCursor+`AND s.status_code >= 400 ORDER BY s.id DESC LIMIT ?`,
			cursor, limit)
	case firstPage:
		rows, err = a.read.QueryContext(ctx,
			selectClause+noCursor+`ORDER BY s.id DESC LIMIT ?`,
			limit)
	default:
		rows, err = a.read.QueryContext(ctx,
			selectClause+fromCursor+`ORDER BY s.id DESC LIMIT ?`,
			cursor, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("list WebDAV sync events: %w", err)
	}
	defer rows.Close()
	entries := make([]SyncLogEntry, 0, limit)
	for rows.Next() {
		var entry SyncLogEntry
		if err := rows.Scan(&entry.ID, &entry.RequestID, &entry.Username, &entry.Method, &entry.Path,
			&entry.FileSize, &entry.Status, &entry.Aborted, &entry.LatencyMS,
			&entry.ClientIP, &entry.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan WebDAV sync event: %w", err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate WebDAV sync events: %w", err)
	}
	return entries, nil
}

// RecordSync persists an event attributed to an already authenticated account.
func (a *Accounts) RecordSync(ctx context.Context, event audit.SyncEvent) error {
	result, err := a.db.ExecContext(ctx, `
		INSERT INTO sync_logs (user_id, request_id, method, path, file_size, status_code, aborted, latency_ms, client_ip)
		SELECT id, ?, ?, ?, ?, ?, ?, ?, ? FROM users WHERE username = ?`,
		event.RequestID, event.Method, event.Path, event.FileSize, event.Status, event.Aborted,
		event.LatencyMS, event.ClientIP, event.Username)
	if err != nil {
		return fmt.Errorf("insert WebDAV sync event: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count inserted WebDAV sync events: %w", err)
	}
	if rows != 1 {
		return fmt.Errorf("attribute WebDAV sync event: %w", sql.ErrNoRows)
	}
	return nil
}

// PruneSyncLogs deletes bounded batches by age and by the most recent ID window.
// A full batch is a signal to check again soon instead of waiting for the next sweep.
func (a *Accounts) PruneSyncLogs(ctx context.Context) (bool, error) {
	result, err := a.db.ExecContext(ctx, `
		DELETE FROM sync_logs WHERE id IN (
			SELECT id FROM (
				SELECT id FROM sync_logs WHERE created_at < datetime('now', '-30 days')
				ORDER BY created_at, id LIMIT ?
			)
			UNION ALL
			SELECT id FROM (
				SELECT id FROM sync_logs WHERE id <= (SELECT MAX(id) - ? FROM sync_logs)
				ORDER BY id LIMIT ?
			)
		)`, syncLogPruneBatch, syncLogLimit, syncLogPruneBatch)
	if err != nil {
		return false, fmt.Errorf("prune WebDAV sync events: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count pruned WebDAV sync events: %w", err)
	}
	return rows >= syncLogPruneBatch, nil
}
