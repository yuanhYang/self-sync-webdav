package repository

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestMigrationsAndSessionAuthorization(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "accounts.sqlite")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for query, want := range map[string]string{"PRAGMA journal_mode": "wal", "PRAGMA synchronous": "1", "PRAGMA foreign_keys": "1", "PRAGMA busy_timeout": "5000", "SELECT MAX(version) FROM schema_migrations": "8"} {
		var got string
		if err := db.db.QueryRow(query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s = %q, error %v", query, got, err)
		}
	}
	if err := db.Seed([]Seed{{Username: "alice", Role: "user", Quota: 100}}); err != nil {
		t.Fatal(err)
	}
	id, _, err := db.WebLogin(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	digest := []byte("a session digest")
	if err := db.SaveSession(ctx, id, digest, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	role, err := db.SessionPrincipal(ctx, digest)
	if err != nil || role.Role != "user" {
		t.Fatal("wrong role", err)
	}
	if err := db.SaveSession(ctx, id, []byte("expired"), 1); err != nil {
		t.Fatal(err)
	}
	if count, err := db.ActiveSessionCount(ctx, id); err != nil || count != 1 {
		t.Fatalf("live sessions = %d, %v", count, err)
	}
	if _, err := db.SessionPrincipal(ctx, []byte("expired")); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("expired session accepted", err)
	}
	if _, err := db.db.Exec("UPDATE users SET is_active=0 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SessionPrincipal(ctx, digest); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("disabled account authorized", err)
	}
	if err := db.Rotate(ctx, id, "irrelevant", false); !errors.Is(err, ErrUserNotFound) {
		t.Fatal("disabled account credential changed", err)
	}
}

func TestSyncLogMigrationPreservesExistingAccounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.sqlite")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer legacy.Close()
		if _, err := legacy.Exec(`CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY);
			INSERT INTO schema_migrations VALUES (1);` + initialSchema); err != nil {
			t.Fatal(err)
		}
		accounts := Accounts{db: legacy}
		if err := accounts.Seed([]Seed{{Username: "alice", Role: "user", DAVHash: "existing-dav-hash", Quota: 100}}); err != nil {
			t.Fatal(err)
		}
	}()
	upgraded, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	if got, err := upgraded.DAVHash(t.Context(), "alice"); err != nil || got != "existing-dav-hash" {
		t.Fatalf("DAV hash after migration = %q, error %v", got, err)
	}
	var count int
	if err := upgraded.db.QueryRow("SELECT COUNT(*) FROM sync_logs").Scan(&count); err != nil || count != 0 {
		t.Fatalf("new sync log count = %d, error %v", count, err)
	}
}
