package repository

import (
	"path/filepath"
	"testing"
)

func openAuditTestAccounts(t *testing.T) *Accounts {
	t.Helper()
	a, err := Open(filepath.Join(t.TempDir(), "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := a.Seed([]Seed{{Username: "alice", Role: "user", Quota: 10}}); err != nil {
		t.Fatal(err)
	}
	return a
}

// Populate one transaction with contiguous IDs and a fixed age for the batch.
func insertAuditRows(t *testing.T, a *Accounts, count int, ageModifier string) {
	t.Helper()
	_, err := a.db.ExecContext(t.Context(), `
		WITH RECURSIVE batch(n) AS (
			VALUES(1) UNION ALL SELECT n+1 FROM batch WHERE n < ?
		)
		INSERT INTO sync_logs(user_id, request_id, method, path, file_size, status_code, latency_ms, client_ip, created_at)
		SELECT 1, 'req', 'GET', '/dav/alice/', 0, 200, 0, '127.0.0.1', datetime('now', ?) FROM batch`, count, ageModifier)
	if err != nil {
		t.Fatal(err)
	}
}

func checkPartialPrune(t *testing.T, a *Accounts, wantCount, wantFirst, wantLast int) {
	t.Helper()
	more, err := a.PruneSyncLogs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if more {
		t.Error("partial batch requested another immediate sweep")
	}
	var count, first, last int
	if err := a.db.QueryRowContext(t.Context(),
		"SELECT COUNT(*), COALESCE(MIN(id),0), COALESCE(MAX(id),0) FROM sync_logs").Scan(&count, &first, &last); err != nil {
		t.Fatal(err)
	}
	if count != wantCount || first != wantFirst || last != wantLast {
		t.Fatalf("remaining rows = %d, IDs %d..%d; want %d, IDs %d..%d", count, first, last, wantCount, wantFirst, wantLast)
	}
}

func TestPruneIdWindowBoundary(t *testing.T) {
	a := openAuditTestAccounts(t)
	insertAuditRows(t, a, syncLogLimit, "+0 days")
	checkPartialPrune(t, a, syncLogLimit, 1, syncLogLimit)

	insertAuditRows(t, a, 1, "+0 days")
	checkPartialPrune(t, a, syncLogLimit, 2, syncLogLimit+1)
	checkPartialPrune(t, a, syncLogLimit, 2, syncLogLimit+1)
}

func TestPrunePartialBatchDoesNotSpin(t *testing.T) {
	a := openAuditTestAccounts(t)
	insertAuditRows(t, a, 10, "-40 days")
	checkPartialPrune(t, a, 0, 0, 0)
}

func TestPruneKeepsRowsUnderBothLimits(t *testing.T) {
	a := openAuditTestAccounts(t)
	insertAuditRows(t, a, 500, "+0 days")
	checkPartialPrune(t, a, 500, 1, 500)
}

func TestPruneMixedAgeAndCount(t *testing.T) {
	a := openAuditTestAccounts(t)
	insertAuditRows(t, a, 1, "+0 days")
	insertAuditRows(t, a, 100, "-40 days")
	insertAuditRows(t, a, 300, "+0 days")
	// Move the highest ID so only row 1 falls outside the ID window.
	if _, err := a.db.ExecContext(t.Context(), "UPDATE sync_logs SET id=? WHERE id=401", syncLogLimit+1); err != nil {
		t.Fatal(err)
	}
	checkPartialPrune(t, a, 300, 102, syncLogLimit+1)
}
