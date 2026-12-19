package main

// A caller with valid credentials who requests a malformed or traversal path
// must still be attributed in the audit trail. Before this change the handler
// only set the user after path validation, so those rejections were logged as
// anonymous and could not be traced to an account.

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestAuditAttributesRejectedPathsToAuthenticatedUser(t *testing.T) {
	dir := configureDAVTest(t, 20, 10)
	t.Setenv("TRUST_CADDY_PROXY", "false")
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(app.handler)
	t.Cleanup(server.Close)

	call := func(path, password string, want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("alice", password)
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want {
			t.Fatalf("GET %s = %d, want %d", path, resp.StatusCode, want)
		}
	}

	// Authenticated, but the path escapes the account's collection.
	call("/dav/alice/zotero/%2e%2e/.staging/probe", davTestPassword, http.StatusNotFound)
	// Authenticated, but asks for a method/path the handler does not serve.
	call("/dav/alice/other/thing.zip", davTestPassword, http.StatusNotFound)
	// Correct credentials but the wrong account in the path.
	call("/dav/alice2/zotero/ABCD.zip", davTestPassword, http.StatusUnauthorized)

	db, err := sql.Open("sqlite", filepath.Join(dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	type row struct {
		username string
		path     string
		status   int
	}
	rows, err := db.QueryContext(t.Context(), `
		SELECT users.username, sync_logs.path, sync_logs.status_code
		FROM sync_logs JOIN users ON users.id = sync_logs.user_id
		ORDER BY sync_logs.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.username, &r.path, &r.status); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	// The two rejected-but-authenticated requests must be attributed to alice.
	if len(got) != 2 {
		t.Fatalf("audit rows = %d, want 2 attributed rows: %+v", len(got), got)
	}
	for _, r := range got {
		if r.username != "alice" {
			t.Errorf("rejected request attributed to %q, want alice (path %q)", r.username, r.path)
		}
		if r.status != http.StatusNotFound {
			t.Errorf("row status = %d, want 404 for path %q", r.status, r.path)
		}
		if r.path == "" || r.path == "/dav/" {
			t.Errorf("rejected request lost its path: %+v", r)
		}
	}
	// The traversal attempt must be recorded verbatim, not normalised away.
	found := false
	for _, r := range got {
		if r.path == "/dav/alice/zotero/%2e%2e/.staging/probe" {
			found = true
		}
	}
	if !found {
		t.Errorf("traversal path not recorded as sent: %+v", got)
	}
}
