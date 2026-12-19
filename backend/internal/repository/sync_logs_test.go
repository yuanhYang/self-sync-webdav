package repository

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestPruneSyncLogsBoundsAgeAndSize(t *testing.T) {
	a, err := Open(filepath.Join(t.TempDir(), "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	if err := a.Seed([]Seed{{Username: "alice", Role: "user", Quota: 1}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`
		WITH RECURSIVE expired(id) AS (VALUES(21) UNION ALL SELECT id+1 FROM expired WHERE id < ?),
		fixtures(id, created_at) AS (
			SELECT id, datetime('now', '-31 days') FROM expired
			UNION ALL SELECT 1, CURRENT_TIMESTAMP
			UNION ALL SELECT 11, CURRENT_TIMESTAMP
			UNION ALL SELECT ?, CURRENT_TIMESTAMP
		)
		INSERT INTO sync_logs(id, user_id, request_id, method, path, file_size, status_code, latency_ms, client_ip, created_at)
		SELECT id, 1, 'test', 'GET', '/dav/alice/', 0, 200, 0, '127.0.0.1', created_at FROM fixtures`,
		21+syncLogPruneBatch, syncLogLimit+10); err != nil {
		t.Fatal(err)
	}
	if more, err := a.PruneSyncLogs(t.Context()); err != nil || !more {
		t.Fatalf("first prune = more %t, error %v", more, err)
	}
	var remaining int
	if err := a.db.QueryRow("SELECT COUNT(*) FROM sync_logs").Scan(&remaining); err != nil || remaining != 3 {
		t.Fatalf("remaining after first prune = %d, error %v, want 3", remaining, err)
	}
	if more, err := a.PruneSyncLogs(t.Context()); err != nil || more {
		t.Fatalf("second prune = more %t, error %v", more, err)
	}
	var oldest, newest int
	if err := a.db.QueryRow("SELECT COUNT(*), MIN(id), MAX(id) FROM sync_logs").Scan(&remaining, &oldest, &newest); err != nil {
		t.Fatal(err)
	}
	if remaining != 2 || oldest != 11 || newest != syncLogLimit+10 {
		t.Fatalf("remaining rows = %d, ids %d..%d", remaining, oldest, newest)
	}
}

func TestSyncLogRetentionMigrationKeepsLegacyOutcomeUnknown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.sqlite")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer legacy.Close()
		if _, err := legacy.Exec(`CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY);
			INSERT INTO schema_migrations VALUES (1), (2);` + initialSchema + syncLogSchema + `
			INSERT INTO users(id, username, role, web_password_hash, quota_bytes) VALUES (1, 'alice', 'user', '', 10);
			INSERT INTO sync_logs(user_id, request_id, method, path, file_size, status_code, latency_ms, client_ip)
			VALUES (1, 'legacy', 'GET', '/dav/alice/', 4, 200, 0, '127.0.0.1');`); err != nil {
			t.Fatal(err)
		}
	}()
	upgraded, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	var aborted sql.NullBool
	if err := upgraded.db.QueryRow("SELECT aborted FROM sync_logs WHERE request_id = 'legacy'").Scan(&aborted); err != nil || aborted.Valid {
		t.Fatalf("legacy abort flag = %+v, error %v, want NULL", aborted, err)
	}
}
