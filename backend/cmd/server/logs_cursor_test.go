package main

// HTTP-level coverage for audit log pagination.

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type cursorEnv struct {
	t      *testing.T
	dir    string
	app    *application
	server *httptest.Server
	client *http.Client
	admin  *http.Cookie
}

func newCursorEnv(t *testing.T) *cursorEnv {
	t.Helper()
	dir := configureDAVTest(t, 64*mib, 64*mib)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(app.handler)
	t.Cleanup(func() {
		server.Close()
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	client := server.Client()
	client.Timeout = 15 * time.Second
	env := &cursorEnv{t: t, dir: dir, app: app, server: server, client: client}
	env.admin = env.login()
	return env
}

func (e *cursorEnv) login() *http.Cookie {
	e.t.Helper()
	body := `{"username":"admin","password":"test-only-web-password"}`
	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodPost,
		e.server.URL+"/api/v1/auth/login", strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("login = %d", resp.StatusCode)
	}
	return resp.Cookies()[0]
}

type logPage struct {
	Entries []struct {
		RequestID string `json:"request_id"`
		Method    string `json:"method"`
		Status    int    `json:"status_code"`
	} `json:"entries"`
	Limit        int   `json:"limit"`
	NextBeforeID int64 `json:"next_before_id"`
}

func (e *cursorEnv) logs(query string) (int, logPage) {
	e.t.Helper()
	url := e.server.URL + "/api/v1/logs"
	if query != "" {
		url += "?" + query
	}
	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodGet, url, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	req.AddCookie(e.admin)
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var envelope struct {
		Code int     `json:"code"`
		Data logPage `json:"data"`
	}
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
			e.t.Fatal(err)
		}
		return resp.StatusCode, envelope.Data
	}
	return resp.StatusCode, logPage{}
}

// seedLogs inserts n audit rows for alice directly, alternating failures.
func (e *cursorEnv) seedLogs(n int) {
	e.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(e.dir, "accounts.sqlite"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	id, _, err := e.app.users.WebLogin(e.t.Context(), "alice")
	if err != nil {
		e.t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		e.t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		status := 201
		if i%10 == 0 {
			status = 507
		}
		if _, err := tx.ExecContext(e.t.Context(), `
			INSERT INTO sync_logs(user_id, request_id, method, path, file_size, status_code, latency_ms, client_ip)
			VALUES (?, ?, 'PUT', '/dav/alice/zotero/A.zip', 1, ?, 0, '127.0.0.1')`,
			id, fmt.Sprintf("req-%04d", i), status); err != nil {
			e.t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		e.t.Fatal(err)
	}
}

// TestLogsPaginationWalksAllRows drives the documented cursor contract: take
// next_before_id, feed it back as before_id, until it comes back zero.
func TestLogsPaginationWalksAllRows(t *testing.T) {
	env := newCursorEnv(t)
	const total = 95
	env.seedLogs(total)

	seen := map[string]bool{}
	cursor := int64(0)
	pages := 0
	for {
		pages++
		if pages > 30 {
			t.Fatal("pagination did not terminate")
		}
		query := "limit=10"
		if cursor > 0 {
			query += fmt.Sprintf("&before_id=%d", cursor)
		}
		status, page := env.logs(query)
		if status != http.StatusOK {
			t.Fatalf("page %d = %d", pages, status)
		}
		for _, entry := range page.Entries {
			if seen[entry.RequestID] {
				t.Fatalf("row %s appeared twice", entry.RequestID)
			}
			seen[entry.RequestID] = true
		}
		cursor = page.NextBeforeID
		if cursor == 0 {
			break
		}
	}
	if len(seen) != total {
		t.Fatalf("walked %d rows over %d pages, want %d", len(seen), pages, total)
	}
	t.Logf("walked %d rows over %d pages", len(seen), pages)
}

// TestLogsNextCursorOnlyOnFullPage checks a short final page reports no cursor,
// so a client stops instead of requesting an empty page.
func TestLogsNextCursorOnlyOnFullPage(t *testing.T) {
	env := newCursorEnv(t)
	env.seedLogs(15)
	// An exact fit must still offer a cursor.
	_, page := env.logs("limit=15")
	if len(page.Entries) != 15 {
		t.Fatalf("entries = %d", len(page.Entries))
	}
	if page.NextBeforeID == 0 {
		t.Error("a full page should offer a cursor")
	}
	// The page after the last row must be short and offer none.
	_, tail := env.logs(fmt.Sprintf("before_id=%d&limit=15", page.NextBeforeID))
	if len(tail.Entries) != 0 {
		t.Fatalf("expected an empty tail, got %d", len(tail.Entries))
	}
	if tail.NextBeforeID != 0 {
		t.Errorf("empty page offered a cursor: %d", tail.NextBeforeID)
	}
	// Fewer rows than the page size means no cursor on the first request.
	_, short := env.logs("limit=100")
	if len(short.Entries) != 15 {
		t.Fatalf("short page entries = %d", len(short.Entries))
	}
	if short.NextBeforeID != 0 {
		t.Errorf("short page offered a cursor: %d", short.NextBeforeID)
	}
}

func TestLogsCursorWorksWithFilters(t *testing.T) {
	env := newCursorEnv(t)
	env.seedLogs(60) // every 10th is a failure
	_, first := env.logs("failures=1&limit=2")
	if len(first.Entries) != 2 {
		t.Fatalf("first filtered page = %d", len(first.Entries))
	}
	for _, entry := range first.Entries {
		if entry.Status < 400 {
			t.Fatalf("failure filter leaked status %d", entry.Status)
		}
	}
	if first.NextBeforeID == 0 {
		t.Fatal("a full filtered page should offer a cursor")
	}
	_, second := env.logs(fmt.Sprintf("failures=1&limit=2&before_id=%d", first.NextBeforeID))
	if len(second.Entries) == 0 {
		t.Fatal("second filtered page was empty")
	}
	for _, entry := range second.Entries {
		if entry.Status < 400 {
			t.Fatalf("failure filter leaked status %d on page two", entry.Status)
		}
	}
}

func TestLogsRejectsInvalidCursor(t *testing.T) {
	env := newCursorEnv(t)
	for _, query := range []string{"before_id=-1", "before_id=abc", "before_id=1.5"} {
		status, _ := env.logs(query)
		if status != http.StatusBadRequest {
			t.Errorf("%q = %d, want 400", query, status)
		}
	}
}

var _ = sha256.Size
var _ = time.Second
