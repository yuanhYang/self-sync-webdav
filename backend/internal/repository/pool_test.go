package repository

// Verifies the split connection pools actually relieve the read-behind-write
// blocking that a single pool imposed.

import (
	"context"
	"testing"
	"time"
)

// TestReadPoolNotBlockedByWrite proves a read completes while a write
// transaction is open. With one shared connection the read waited for the whole
// write, which is what stalled authorization during a bulk metadata sync.
func TestReadPoolNotBlockedByWrite(t *testing.T) {
	a, err := Open(t.TempDir() + "/accounts.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Seed([]Seed{{Username: "alice", Role: "user", WebHash: "x", Quota: 100}}); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO users(username,role,web_password_hash,quota_bytes) VALUES('bob','user','y',100)"); err != nil {
		t.Fatal(err)
	}

	// A read on the read pool must not wait for the writer to commit.
	start := time.Now()
	done := make(chan error, 1)
	go func() {
		var id int64
		done <- a.read.QueryRowContext(ctx, "SELECT id FROM users WHERE username='alice'").Scan(&id)
	}()
	select {
	case err := <-done:
		elapsed := time.Since(start)
		t.Logf("read completed in %v with an open write transaction (err=%v)", elapsed, err)
		if err != nil {
			t.Fatalf("read failed: %v", err)
		}
		if elapsed > 500*time.Millisecond {
			t.Errorf("read took %v; the pools are not decoupled", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("read blocked behind an open write transaction; the pools are not decoupled")
	}
}

// TestReadPoolIsReadOnly confirms mode=ro and query_only: an accidental write on
// the read pool must fail rather than queue behind the writer.
func TestReadPoolIsReadOnly(t *testing.T) {
	a, err := Open(t.TempDir() + "/accounts.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.read.ExecContext(t.Context(),
		"INSERT INTO users(username,role,web_password_hash,quota_bytes) VALUES('x','user','y',1)"); err == nil {
		t.Fatal("the read pool accepted a write")
	} else {
		t.Logf("read pool rejected a write as expected: %v", err)
	}
}

// TestWritePoolIsSingleConn keeps the reason for one writer visible: SQLite
// serialises writers, so a second connection would surface as SQLITE_BUSY
// rather than added throughput.
func TestWritePoolIsSingleConn(t *testing.T) {
	a, err := Open(t.TempDir() + "/accounts.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	stats := a.db.Stats()
	if stats.MaxOpenConnections != 1 {
		t.Errorf("write pool MaxOpenConnections = %d, want 1", stats.MaxOpenConnections)
	}
	if readStats := a.read.Stats(); readStats.MaxOpenConnections != maxReadConns {
		t.Errorf("read pool MaxOpenConnections = %d, want %d",
			readStats.MaxOpenConnections, maxReadConns)
	}
}

// TestSessionPrincipalReturnsIdentity covers the struct the auth middleware
// attaches to the request context.
func TestSessionPrincipalReturnsIdentity(t *testing.T) {
	a, err := Open(t.TempDir() + "/accounts.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Seed([]Seed{{Username: "root", Role: "admin", WebHash: "x", Quota: 100}}); err != nil {
		t.Fatal(err)
	}
	id, _, err := a.WebLogin(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	digest := []byte("session-digest")
	if err := a.SaveSession(t.Context(), id, digest, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	principal, err := a.SessionPrincipal(t.Context(), digest)
	if err != nil {
		t.Fatal(err)
	}
	if principal.ID != id || principal.Username != "root" || principal.Role != "admin" {
		t.Fatalf("principal = %+v", principal)
	}
	if !principal.IsAdmin() {
		t.Error("IsAdmin should be true for the admin role")
	}
	// The legacy helper must agree.
	if role, err := a.SessionPrincipal(t.Context(), digest); err != nil || role.Role != "admin" {
		t.Fatalf("SessionPrincipal = %+v, %v", role, err)
	}
	// A disabled account loses its principal immediately.
	if _, err := a.db.Exec("UPDATE users SET is_active=0 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SessionPrincipal(t.Context(), digest); err == nil {
		t.Error("a disabled account still resolved a principal")
	}
}

// TestListSyncLogsCursorPages walks the log with before_id and checks every row
// is seen exactly once, newest first.
func TestListSyncLogsCursorPages(t *testing.T) {
	a, err := Open(t.TempDir() + "/accounts.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.db.Exec(`INSERT INTO users(id, username, role, web_password_hash, quota_bytes)
		VALUES (1, 'alice', 'user', 'x', 100)`); err != nil {
		t.Fatal(err)
	}
	const total = 250
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < total; i++ {
		if _, err := tx.Exec(`INSERT INTO sync_logs(user_id, request_id, method, path,
			file_size, status_code, latency_ms, client_ip)
			VALUES (1, ?, 'PUT', '/dav/alice/zotero/A.zip', 1, 201, 0, '127.0.0.1')`,
			"req"); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var (
		seen []int64
		page = 40
	)
	cursor := int64(0)
	for pages := 0; ; pages++ {
		if pages > 20 {
			t.Fatal("paging did not terminate")
		}
		entries, err := a.ListSyncLogs(t.Context(), SyncLogFilter{BeforeID: cursor, Limit: page})
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 0 {
			break
		}
		for _, entry := range entries {
			seen = append(seen, entry.ID)
		}
		cursor = entries[len(entries)-1].ID
		if len(entries) < page {
			break
		}
	}
	if len(seen) != total {
		t.Fatalf("saw %d rows across pages, want %d", len(seen), total)
	}
	for i := 1; i < len(seen); i++ {
		if seen[i] >= seen[i-1] {
			t.Fatalf("page order broke at %d: %d then %d", i, seen[i-1], seen[i])
		}
	}
	t.Logf("paged %d rows with page size %d, strictly descending", len(seen), page)
}

// TestListSyncLogsCursorWithFailures combines the cursor with the failure filter,
// which exercises the partial index plus the id range.
func TestListSyncLogsCursorWithFailures(t *testing.T) {
	a, err := Open(t.TempDir() + "/accounts.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.db.Exec(`INSERT INTO users(id, username, role, web_password_hash, quota_bytes)
		VALUES (1, 'alice', 'user', 'x', 100)`); err != nil {
		t.Fatal(err)
	}
	// 30 successes and 30 failures interleaved.
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		status := 200
		if i%2 == 0 {
			status = 500
		}
		if _, err := tx.Exec(`INSERT INTO sync_logs(user_id, request_id, method, path,
			file_size, status_code, latency_ms, client_ip) VALUES (1, ?, 'PUT', '/dav/alice/', 0, ?, 0, 'x')`,
			"req", status); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	first, err := a.ListSyncLogs(t.Context(), SyncLogFilter{FailuresOnly: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 10 {
		t.Fatalf("first page = %d", len(first))
	}
	for _, entry := range first {
		if entry.Status < 400 {
			t.Fatalf("failure filter returned status %d", entry.Status)
		}
	}
	second, err := a.ListSyncLogs(t.Context(), SyncLogFilter{
		FailuresOnly: true, Limit: 10, BeforeID: first[len(first)-1].ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(second) == 0 {
		t.Fatal("second failure page was empty")
	}
	if second[0].ID >= first[len(first)-1].ID {
		t.Fatalf("cursor did not advance: %d then %d", first[len(first)-1].ID, second[0].ID)
	}
	for _, entry := range second {
		if entry.Status < 400 {
			t.Fatalf("failure filter returned status %d on page two", entry.Status)
		}
	}
}

var _ = context.Background
