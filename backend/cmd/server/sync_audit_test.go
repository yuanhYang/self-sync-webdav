package main

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebDAVSyncAudit(t *testing.T) {
	dir := configureDAVTest(t, 20, 10)
	t.Setenv("TRUST_CADDY_PROXY", "false")
	const path = "/dav/alice/zotero/ABCD2345.zip"
	func() {
		app, err := openApplication(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := app.Close(); err != nil {
				t.Error(err)
			}
		}()
		server := httptest.NewServer(app.handler)
		defer server.Close()
		request := func(method string, body io.Reader, password string, want int) {
			t.Helper()
			req, err := http.NewRequestWithContext(t.Context(), method, server.URL+path+"?ignored=private-query", body)
			if err != nil {
				t.Fatal(err)
			}
			req.SetBasicAuth("alice", password)
			req.Header.Set("X-Real-IP", "192.0.2.1")
			resp, err := server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if _, err := io.Copy(io.Discard, resp.Body); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != want {
				t.Fatalf("%s = %d, want %d", method, resp.StatusCode, want)
			}
		}
		request(http.MethodPut, io.NopCloser(strings.NewReader("zip")), davTestPassword, http.StatusCreated)
		request(http.MethodGet, nil, davTestPassword, http.StatusOK)
		request(http.MethodHead, nil, davTestPassword, http.StatusOK)
		request(http.MethodPut, strings.NewReader("over quota"), davTestPassword, http.StatusInsufficientStorage)
		request(http.MethodGet, nil, "wrong-password", http.StatusUnauthorized)
	}()

	db, err := sql.Open("sqlite", filepath.Join(dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(t.Context(), `
		SELECT username, request_id, method, path, file_size, status_code, aborted, latency_ms, client_ip
		FROM sync_logs JOIN users ON users.id = sync_logs.user_id ORDER BY sync_logs.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	requestIDs := make(map[string]bool)
	for _, want := range []struct {
		method string
		bytes  int64
		status int
	}{
		{http.MethodPut, 3, http.StatusCreated},
		{http.MethodGet, 3, http.StatusOK},
		{http.MethodHead, 0, http.StatusOK},
		{http.MethodPut, 0, http.StatusInsufficientStorage},
	} {
		if !rows.Next() {
			t.Fatalf("missing %s audit row for status %d: %v", want.method, want.status, rows.Err())
		}
		var user, id, method, loggedPath, ip string
		var bytes, latency int64
		var status int
		var aborted bool
		if err := rows.Scan(&user, &id, &method, &loggedPath, &bytes, &status, &aborted, &latency, &ip); err != nil {
			t.Fatal(err)
		}
		if user != "alice" || id == "" || requestIDs[id] || loggedPath != path || latency < 0 || ip != "127.0.0.1" {
			t.Fatalf("unexpected audit attribution: user %q, id %q, path %q, latency %d, IP %q", user, id, loggedPath, latency, ip)
		}
		requestIDs[id] = true
		if aborted {
			t.Fatalf("%s %d was incorrectly marked aborted", method, status)
		}
		if method != want.method || status != want.status || bytes != want.bytes {
			t.Fatalf("audit = %s %d %d bytes, want %s %d %d bytes", method, status, bytes, want.method, want.status, want.bytes)
		}
	}
	if rows.Next() {
		t.Fatal("authentication failure produced an attributed audit row")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
