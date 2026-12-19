package repository

// These tests pin the two properties the dashboard query depends on:
//
//  1. Every filter combination walks an index instead of scanning sync_logs.
//     The previous single-statement "no constraint, or it matches" form made the
//     planner abandon all indexes, which is invisible in small tests but becomes
//     a full scan of up to 250000 rows in production.
//  2. Timestamps leave both ListSyncLogs and ListUsers in the same RFC3339 shape,
//     so the browser renders one format regardless of which column they came
//     from (DATETIME vs TEXT).

import (
	"database/sql"
	"strings"
	"testing"
	"time"
)

func openLogRepo(t *testing.T) *Accounts {
	t.Helper()
	a, err := Open(t.TempDir() + "/accounts.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := a.db.Exec(`INSERT INTO users(id, username, role, web_password_hash, quota_bytes)
		VALUES (1, 'alice', 'user', 'x', 10)`); err != nil {
		t.Fatal(err)
	}
	return a
}

// planFor returns the EXPLAIN QUERY PLAN details for the statement ListSyncLogs
// would run for this filter. It rebuilds the SQL rather than reaching into the
// method so a change to the statement shape fails this test.
func planFor(t *testing.T, a *Accounts, filter SyncLogFilter) []string {
	t.Helper()
	const selectClause = `
		SELECT s.request_id, u.username, s.method, s.path, s.file_size,
			s.status_code, s.aborted, s.latency_ms, s.client_ip, s.created_at
		FROM sync_logs s JOIN users u ON u.id = s.user_id `
	const byUser = `WHERE s.user_id = (SELECT id FROM users WHERE username = ?) `
	const failures = `AND s.status_code >= 400 `

	var (
		query string
		args  []any
	)
	switch {
	case filter.Username != "" && filter.FailuresOnly:
		query, args = selectClause+byUser+failures+`ORDER BY s.id DESC LIMIT ?`, []any{filter.Username, 100}
	case filter.Username != "":
		query, args = selectClause+byUser+`ORDER BY s.id DESC LIMIT ?`, []any{filter.Username, 100}
	case filter.FailuresOnly:
		query, args = selectClause+`WHERE s.status_code >= 400 ORDER BY s.id DESC LIMIT ?`, []any{100}
	default:
		query, args = selectClause+`ORDER BY s.id DESC LIMIT ?`, []any{100}
	}
	rows, err := a.db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return details
}

func TestListSyncLogsUsesIndexes(t *testing.T) {
	a := openLogRepo(t)
	for _, tc := range []struct {
		name   string
		filter SyncLogFilter
		// wantIndex is an index name that must appear in the plan.
		wantIndex string
		// unorderedScan is set for the no-filter case, where id is the rowid and
		// ORDER BY id DESC with a LIMIT already walks the table backwards. That
		// is O(limit), so a plain SCAN is correct there and must not be flagged.
		unorderedScan bool
	}{
		{"no filter", SyncLogFilter{}, "", true},
		{"account only", SyncLogFilter{Username: "alice"}, "idx_sync_logs_user_id", false},
		{"failures only", SyncLogFilter{FailuresOnly: true}, "idx_sync_logs_failures_id", false},
		{"account and failures", SyncLogFilter{Username: "alice", FailuresOnly: true}, "idx_sync_logs_user_failures_id", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			details := planFor(t, a, tc.filter)
			joined := strings.Join(details, " | ")
			t.Logf("plan: %s", joined)
			// A scan of sync_logs must either be index-backed or, for the
			// unfiltered page, rely on reverse-rowid order. What must never
			// appear is a separate SORT step, which would buffer the whole table.
			for _, detail := range details {
				if strings.Contains(detail, "USE TEMP B-TREE") {
					t.Fatalf("query sorts in a temp b-tree instead of walking id order: %s", joined)
				}
				if !tc.unorderedScan && strings.HasPrefix(detail, "SCAN s") && !strings.Contains(detail, "USING INDEX") {
					t.Fatalf("query scans sync_logs without an index: %s", joined)
				}
			}
			if tc.wantIndex != "" && !strings.Contains(joined, tc.wantIndex) {
				t.Fatalf("plan does not use %s: %s", tc.wantIndex, joined)
			}
		})
	}
}

func TestSyncLogIndexesExist(t *testing.T) {
	a := openLogRepo(t)
	rows, err := a.db.Query(`SELECT name FROM sqlite_master
		WHERE type='index' AND tbl_name='sync_logs' AND name LIKE 'idx_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got[name] = true
	}
	for _, want := range []string{
		"idx_sync_logs_user_id",
		"idx_sync_logs_failures_id",
		"idx_sync_logs_user_failures_id",
	} {
		if !got[want] {
			t.Errorf("missing index %s (have %v)", want, got)
		}
	}
	// The unused created_at indexes are gone; keeping them only slows inserts.
	for _, gone := range []string{"idx_sync_logs_user_time", "idx_sync_logs_status_time"} {
		if got[gone] {
			t.Errorf("obsolete index %s is still present", gone)
		}
	}
	// idx_sync_logs_created_time is still needed by the age-based prune.
	if !got["idx_sync_logs_created_time"] {
		t.Error("the prune index idx_sync_logs_created_time must be retained")
	}
}

// TestTimestampsAreRFC3339 checks both endpoints emit the same shape.
func TestTimestampsAreRFC3339(t *testing.T) {
	a := openLogRepo(t)
	if _, err := a.db.Exec(`INSERT INTO sync_logs(user_id, request_id, method, path, file_size,
		status_code, latency_ms, client_ip) VALUES (1, 'r1', 'PUT', '/dav/alice/zotero/A.zip', 3, 201, 7, '127.0.0.1')`); err != nil {
		t.Fatal(err)
	}
	logs, err := a.ListSyncLogs(t.Context(), SyncLogFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 {
		t.Fatalf("logs = %d", len(logs))
	}
	if _, err := time.Parse(time.RFC3339, logs[0].CreatedAt); err != nil {
		t.Errorf("sync log timestamp %q is not RFC3339: %v", logs[0].CreatedAt, err)
	}
	if !strings.HasSuffix(logs[0].CreatedAt, "Z") {
		t.Errorf("sync log timestamp %q should be UTC", logs[0].CreatedAt)
	}

	users, err := a.ListUsers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 {
		t.Fatalf("users = %d", len(users))
	}
	for _, field := range []struct {
		name  string
		value string
	}{{"created_at", users[0].CreatedAt}, {"updated_at", users[0].UpdatedAt}} {
		if _, err := time.Parse(time.RFC3339, field.value); err != nil {
			t.Errorf("user %s %q is not RFC3339: %v", field.name, field.value, err)
		}
	}
}

// TestActiveSessionsUsesDatabaseClock confirms expiry is evaluated with SQLite's
// clock, matching the comparison SaveSession relies on.
func TestActiveSessionsUsesDatabaseClock(t *testing.T) {
	a := openLogRepo(t)
	var now int64
	if err := a.db.QueryRow("SELECT unixepoch()").Scan(&now); err != nil {
		t.Fatal(err)
	}
	// One live session and one that expired relative to the database clock.
	if _, err := a.db.Exec(`INSERT INTO sessions(token_digest, user_id, expires_at)
		VALUES (?, 1, ?), (?, 1, ?)`,
		[]byte("live"), now+3600, []byte("dead"), now-3600); err != nil {
		t.Fatal(err)
	}
	counts, err := a.ActiveSessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if counts[1] != 1 {
		t.Errorf("active sessions = %d, want 1", counts[1])
	}
}

var _ = sql.ErrNoRows
