package main

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestDAVUsageCacheAndReconciliation(t *testing.T) {
	dir := configureDAVTest(t, 32, 32)
	var state applicationState
	start := func() {
		t.Helper()
		app, err := openApplication(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		state.app = app
	}
	start()
	defer func() {
		if err := state.close(); err != nil {
			t.Error(err)
		}
	}()
	db, err := sql.Open("sqlite", filepath.Join(dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, db)
	checkCache := func(want int) {
		t.Helper()
		var got int
		if err := db.QueryRowContext(t.Context(), "SELECT used_bytes FROM users WHERE username='alice'").Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("cached bytes = %d, want %d", got, want)
		}
	}
	routes := state.routes()
	call := func(method, path, body string, status int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		req.SetBasicAuth("alice", davTestPassword)
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s = %d, want %d", method, path, w.Code, status)
		}
		return w.Body.String()
	}
	const file = "/dav/alice/zotero/test.zip"
	const prop = "/dav/alice/zotero/test.prop"
	checkCache(0)
	call(http.MethodPut, file, "original", http.StatusCreated)
	call(http.MethodPut, prop, "abc", http.StatusCreated)
	checkCache(11)
	call(http.MethodPut, file, "old", http.StatusNoContent)
	checkCache(6)
	call(http.MethodPut, file, strings.Repeat("x", 33), http.StatusInsufficientStorage)
	checkCache(6)
	call(http.MethodDelete, prop, "", http.StatusNoContent)
	checkCache(3)

	// Fail only the cache update, after the attachment has been replaced.
	if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER fail_usage BEFORE UPDATE OF used_bytes ON users
		BEGIN SELECT RAISE(ABORT, 'cache unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	call(http.MethodPut, file, "replacement", http.StatusServiceUnavailable)
	checkCache(3)
	call(http.MethodGet, readyPath, "", http.StatusServiceUnavailable)
	call(http.MethodPut, prop, "abc", http.StatusServiceUnavailable)
	if got := call(http.MethodGet, file, "", http.StatusOK); got != "replacement" {
		t.Fatalf("committed attachment after cache failure = %q", got)
	}
	if err := state.close(); err != nil {
		t.Fatal(err)
	}
	if _, err := openApplication(t.Context()); err == nil {
		t.Fatal("startup succeeded despite failed cache reconciliation")
	}
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER fail_usage"); err != nil {
		t.Fatal(err)
	}
	start()
	call(http.MethodGet, readyPath, "", http.StatusOK)
	checkCache(len("replacement"))
	call(http.MethodDelete, file, "", http.StatusNoContent)
	checkCache(0)
}
