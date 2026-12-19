package main

// Tests for GET /api/v1/logs, which exposes the audits written by the DAV
// handler. The log table shares one SQLite connection with authentication, so
// these tests also pin that an unbounded page can never be requested.

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type logEntry struct {
	RequestID string `json:"request_id"`
	Username  string `json:"username"`
	Method    string `json:"method"`
	Path      string `json:"path"`
	FileSize  int64  `json:"file_size"`
	Status    int    `json:"status_code"`
	Aborted   *bool  `json:"aborted"`
	LatencyMS int64  `json:"latency_ms"`
	ClientIP  string `json:"client_ip"`
	CreatedAt string `json:"created_at"`
}

type logList struct {
	Entries []logEntry `json:"entries"`
	Limit   int        `json:"limit"`
}

// logTestEnv boots an application with one admin session and one ordinary
// user session, plus a helper for DAV traffic that produces audit rows.
type logTestEnv struct {
	t      *testing.T
	dir    string
	app    *application
	server *httptest.Server
	client *http.Client
	admin  *http.Cookie
	member *http.Cookie
}

func newLogTestEnv(t *testing.T) *logTestEnv {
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
	client.Timeout = 10 * time.Second
	env := &logTestEnv{t: t, dir: dir, app: app, server: server, client: client}
	env.admin = env.login("admin", "test-only-web-password")
	env.member = env.sessionFor("alice")
	return env
}

// login posts the web login form and returns the session cookie.
func (e *logTestEnv) login(username, password string) *http.Cookie {
	e.t.Helper()
	body := `{"username":"` + username + `","password":"` + password + `"}`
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
		e.t.Fatalf("login %q = %d", username, resp.StatusCode)
	}
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		e.t.Fatalf("login %q issued %d cookies", username, len(cookies))
	}
	return cookies[0]
}

// sessionFor mints a session for an account that has no web login, using the
// same session table the login handler writes to.
func (e *logTestEnv) sessionFor(username string) *http.Cookie {
	e.t.Helper()
	id, _, err := e.app.users.WebLogin(e.t.Context(), username)
	if err != nil {
		e.t.Fatal(err)
	}
	// WebLogin requires a web hash; legacy DAV-only accounts have none, so build
	// the session directly.
	if id == 0 {
		e.t.Fatalf("account %q not found", username)
	}
	cookie := &http.Cookie{Name: "__Host-zotero-session", Value: "member-session-" + username}
	digest := sha256.Sum256([]byte(cookie.Value))
	if err := e.app.users.SaveSession(e.t.Context(), id, digest[:], time.Now().Add(time.Hour).Unix()); err != nil {
		e.t.Fatal(err)
	}
	return cookie
}

// dav performs a DAV request so the handler writes an audit row.
func (e *logTestEnv) dav(method, path string, body string, want int) {
	e.t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(e.t.Context(), method, e.server.URL+path, reader)
	if err != nil {
		e.t.Fatal(err)
	}
	req.SetBasicAuth("alice", davTestPassword)
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		e.t.Fatal(err)
	}
	if resp.StatusCode != want {
		e.t.Fatalf("%s %s = %d, want %d", method, path, resp.StatusCode, want)
	}
}

// logsGET calls the endpoint and decodes the envelope.
func (e *logTestEnv) logsGET(session *http.Cookie, query string, want int) (int, logList, []byte) {
	e.t.Helper()
	url := e.server.URL + "/api/v1/logs"
	if query != "" {
		url += "?" + query
	}
	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodGet, url, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	if session != nil {
		req.AddCookie(session)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	if resp.StatusCode != want {
		e.t.Fatalf("GET /api/v1/logs?%s = %d, want %d (%s)", query, resp.StatusCode, want, raw)
	}
	var envelope struct {
		Code int     `json:"code"`
		Data logList `json:"data"`
	}
	if want == http.StatusOK {
		if err := json.Unmarshal(raw, &envelope); err != nil {
			e.t.Fatalf("decode %s: %v", raw, err)
		}
		if envelope.Code != 0 {
			e.t.Fatalf("envelope code = %d (%s)", envelope.Code, raw)
		}
		return resp.StatusCode, envelope.Data, raw
	}
	return resp.StatusCode, logList{}, raw
}

func TestSyncLogsRequireAdmin(t *testing.T) {
	env := newLogTestEnv(t)
	env.logsGET(nil, "", http.StatusUnauthorized)
	env.logsGET(env.member, "", http.StatusForbidden)
}

func TestSyncLogsReturnNewestFirst(t *testing.T) {
	env := newLogTestEnv(t)
	const path = "/dav/alice/zotero/ABCD2345.zip"
	env.dav(http.MethodPut, path, "payload", http.StatusCreated)
	env.dav(http.MethodGet, path, "", http.StatusOK)
	env.dav(http.MethodDelete, path, "", http.StatusNoContent)

	_, list, _ := env.logsGET(env.admin, "", http.StatusOK)
	if len(list.Entries) != 3 {
		t.Fatalf("got %d entries, want 3", len(list.Entries))
	}
	wantMethods := []string{http.MethodDelete, http.MethodGet, http.MethodPut}
	for i, want := range wantMethods {
		if list.Entries[i].Method != want {
			t.Errorf("entry %d method = %q, want %q (newest first)", i, list.Entries[i].Method, want)
		}
		if list.Entries[i].Username != "alice" {
			t.Errorf("entry %d username = %q", i, list.Entries[i].Username)
		}
		if list.Entries[i].Path != path {
			t.Errorf("entry %d path = %q, want %q", i, list.Entries[i].Path, path)
		}
		if list.Entries[i].RequestID == "" || list.Entries[i].CreatedAt == "" {
			t.Errorf("entry %d is missing request id or timestamp: %+v", i, list.Entries[i])
		}
	}
	// The GET row records the response bytes actually written.
	if list.Entries[1].FileSize != int64(len("payload")) {
		t.Errorf("GET file_size = %d, want %d", list.Entries[1].FileSize, len("payload"))
	}
	// Query strings must never reach the log.
	if strings.Contains(list.Entries[0].Path, "?") {
		t.Error("logged path contains a query string")
	}
}

func TestSyncLogsFailuresFilter(t *testing.T) {
	env := newLogTestEnv(t)
	const path = "/dav/alice/zotero/ABCD2345.zip"
	env.dav(http.MethodPut, path, "payload", http.StatusCreated)
	// 404 is a failure by status even though the client tolerates it.
	env.dav(http.MethodGet, "/dav/alice/zotero/MISSING1.zip", "", http.StatusNotFound)

	_, all, _ := env.logsGET(env.admin, "", http.StatusOK)
	if len(all.Entries) != 2 {
		t.Fatalf("unfiltered entries = %d, want 2", len(all.Entries))
	}
	_, failures, _ := env.logsGET(env.admin, "failures=1", http.StatusOK)
	if len(failures.Entries) != 1 {
		t.Fatalf("failures entries = %d, want 1: %+v", len(failures.Entries), failures.Entries)
	}
	if failures.Entries[0].Status != http.StatusNotFound {
		t.Errorf("failure row status = %d, want 404", failures.Entries[0].Status)
	}
	if _, ok := any(*failures.Entries[0].Aborted).(bool); !ok {
		t.Error("aborted should decode as a concrete boolean for new rows")
	}
}

func TestSyncLogsUserFilter(t *testing.T) {
	env := newLogTestEnv(t)
	env.dav(http.MethodPut, "/dav/alice/zotero/AAAA1111.zip", "a", http.StatusCreated)

	// A second account with its own DAV traffic.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut,
		env.server.URL+"/dav/alice2/zotero/BBBB2222.zip", strings.NewReader("bb"))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("alice2", davTestPassword)
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("alice2 PUT = %d", resp.StatusCode)
	}

	_, only, _ := env.logsGET(env.admin, "user=alice2", http.StatusOK)
	if len(only.Entries) != 1 {
		t.Fatalf("user=alice2 entries = %d, want 1", len(only.Entries))
	}
	if only.Entries[0].Username != "alice2" {
		t.Errorf("filtered username = %q", only.Entries[0].Username)
	}
	// An unknown account is simply empty, not an error.
	_, none, _ := env.logsGET(env.admin, "user=nobody", http.StatusOK)
	if len(none.Entries) != 0 {
		t.Errorf("user=nobody entries = %d, want 0", len(none.Entries))
	}
}

func TestSyncLogsLimitIsClamped(t *testing.T) {
	env := newLogTestEnv(t)
	for i := 0; i < 5; i++ {
		env.dav(http.MethodPut, "/dav/alice/zotero/KEY0000"+strconv.Itoa(i)+".zip", "x", http.StatusCreated)
	}
	// A normal limit is honoured and echoed.
	_, page, _ := env.logsGET(env.admin, "limit=2", http.StatusOK)
	if len(page.Entries) != 2 || page.Limit != 2 {
		t.Fatalf("limit=2 returned %d entries, echoed %d", len(page.Entries), page.Limit)
	}
	// An oversized limit is clamped rather than trusted. The echoed value must
	// match the clamp so a dashboard can page correctly.
	_, big, _ := env.logsGET(env.admin, "limit=999999", http.StatusOK)
	if big.Limit != 1000 {
		t.Errorf("limit=999999 echoed %d, want the 1000 clamp", big.Limit)
	}
	if len(big.Entries) != 5 {
		t.Errorf("clamped limit returned %d entries, want all 5", len(big.Entries))
	}
	// The default is applied when no limit is given.
	_, def, _ := env.logsGET(env.admin, "", http.StatusOK)
	if def.Limit != 200 {
		t.Errorf("default echoed limit = %d, want 200", def.Limit)
	}
}

func TestSyncLogsRejectInvalidParameters(t *testing.T) {
	env := newLogTestEnv(t)
	for _, query := range []string{"limit=0", "limit=-1", "limit=abc", "failures=2", "failures=yes"} {
		env.logsGET(env.admin, query, http.StatusBadRequest)
	}
}

func TestSyncLogsNullAbortedForLegacyRows(t *testing.T) {
	env := newLogTestEnv(t)
	env.dav(http.MethodPut, "/dav/alice/zotero/ABCD2345.zip", "x", http.StatusCreated)

	// Simulate a row written before the aborted column existed.
	db, err := sql.Open("sqlite", filepath.Join(env.dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO sync_logs(user_id, request_id, method, path, file_size, status_code, latency_ms, client_ip)
		SELECT id, 'legacy-row', 'GET', '/dav/alice/zotero/OLD.zip', 4, 200, 3, '127.0.0.1'
		FROM users WHERE username='alice'`); err != nil {
		t.Fatal(err)
	}

	_, list, _ := env.logsGET(env.admin, "limit=10", http.StatusOK)
	var legacy *logEntry
	for i := range list.Entries {
		if list.Entries[i].RequestID == "legacy-row" {
			legacy = &list.Entries[i]
		}
	}
	if legacy == nil {
		t.Fatal("legacy row not returned")
	}
	if legacy.Aborted != nil {
		t.Errorf("legacy aborted = %v, want null", *legacy.Aborted)
	}
}

func TestSyncLogsQueryStringNotLeaked(t *testing.T) {
	env := newLogTestEnv(t)
	// The DAV handler logs EscapedPath, so a secret in the query must not appear.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut,
		env.server.URL+"/dav/alice/zotero/ABCD2345.zip?token=super-secret", strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("alice", davTestPassword)
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	_, _, raw := env.logsGET(env.admin, "", http.StatusOK)
	if strings.Contains(string(raw), "super-secret") {
		t.Fatal("the query string leaked into the log response")
	}
	_ = errors.Is
}
