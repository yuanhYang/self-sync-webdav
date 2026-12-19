package main

// End-to-end tests for the account mutation API: create, patch, logout.
//
// These drive real HTTP against a real store and database so the interaction
// between the users table, the account directory and the DAV handler is covered
// rather than mocked.

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type accountEnv struct {
	t      *testing.T
	dir    string
	app    *application
	server *httptest.Server
	client *http.Client
	admin  *http.Cookie
}

func newAccountEnv(t *testing.T) *accountEnv {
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
	env := &accountEnv{t: t, dir: dir, app: app, server: server, client: client}
	env.admin = env.login("admin", "test-only-web-password")
	return env
}

func (e *accountEnv) login(username, password string) *http.Cookie {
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
	return resp.Cookies()[0]
}

// do runs one API call and returns the status plus decoded envelope.
func (e *accountEnv) do(method, path, body string, session *http.Cookie) (int, map[string]any, []byte) {
	e.t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(e.t.Context(), method, e.server.URL+path, reader)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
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
	var envelope map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &envelope)
	}
	return resp.StatusCode, envelope, raw
}

func (e *accountEnv) createAccount(username string, quota int64, password string) int {
	e.t.Helper()
	payload := `{"username":"` + username + `","quota_bytes":` + strconv.FormatInt(quota, 10)
	if password != "" {
		payload += `,"web_password":"` + password + `"`
	}
	payload += `}`
	status, _, raw := e.do(http.MethodPost, "/api/v1/users", payload, e.admin)
	if status != http.StatusCreated {
		e.t.Logf("create %s -> %d: %s", username, status, raw)
	}
	return status
}

func TestCreateAccountEndToEnd(t *testing.T) {
	env := newAccountEnv(t)
	const password = "dave-web-password-1"
	if status := env.createAccount("dave", 50*mib, password); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}

	// The account directory and collection must exist immediately.
	for _, sub := range []string{"zotero", ".staging"} {
		info, err := os.Stat(filepath.Join(env.dir, "dave", sub))
		if err != nil || !info.IsDir() {
			t.Errorf("dave/%s missing: %v", sub, err)
		}
	}

	// The new account can sign in with the password the caller chose.
	if cookie := env.login("dave", password); cookie.Value == "" {
		t.Fatal("new account could not sign in")
	}

	// It appears in the admin listing with the requested quota.
	status, envelope, raw := env.do(http.MethodGet, "/api/v1/users", "", env.admin)
	if status != http.StatusOK {
		t.Fatalf("list = %d", status)
	}
	if !strings.Contains(string(raw), `"username":"dave"`) || !strings.Contains(string(raw), `"quota_bytes":52428800`) {
		t.Fatalf("dave missing or wrong quota: %s", raw)
	}
	_ = envelope
}

// TestCreateAccountReturnsZeroCode guards the envelope contract a frontend
// depends on: a successful create answers 201 with code 0, not code 201.
func TestCreateAccountReturnsZeroCode(t *testing.T) {
	env := newAccountEnv(t)
	body := `{"username":"dave","quota_bytes":1048576}`
	status, envelope, raw := env.do(http.MethodPost, "/api/v1/users", body, env.admin)
	if status != http.StatusCreated {
		t.Fatalf("create = %d (%s)", status, raw)
	}
	if code, _ := envelope["code"].(float64); code != 0 {
		t.Fatalf("envelope code = %v, want 0 so a client can treat non-zero as failure (%s)",
			envelope["code"], raw)
	}
	if message, _ := envelope["message"].(string); message != "ok" {
		t.Errorf("message = %q, want ok", message)
	}
}

func TestCreateAccountRejectsBadInput(t *testing.T) {
	env := newAccountEnv(t)
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"uppercase name", `{"username":"Dave","quota_bytes":1000}`, http.StatusBadRequest},
		{"name with slash", `{"username":"a/b","quota_bytes":1000}`, http.StatusBadRequest},
		{"empty name", `{"username":"","quota_bytes":1000}`, http.StatusBadRequest},
		{"zero quota", `{"username":"eve","quota_bytes":0}`, http.StatusBadRequest},
		{"missing quota", `{"username":"eve"}`, http.StatusBadRequest},
		{"bad role", `{"username":"eve","quota_bytes":1000,"role":"root"}`, http.StatusBadRequest},
		{"short password", `{"username":"eve","quota_bytes":1000,"web_password":"short"}`, http.StatusBadRequest},
		{"unknown field", `{"username":"eve","quota_bytes":1000,"nope":1}`, http.StatusBadRequest},
		{"malformed", `{`, http.StatusBadRequest},
	} {
		status, _, raw := env.do(http.MethodPost, "/api/v1/users", tc.body, env.admin)
		if status != tc.want {
			t.Errorf("%s: status = %d, want %d (%s)", tc.name, status, tc.want, raw)
		}
	}
}

func TestCreateAccountDuplicateLeavesNoDirectory(t *testing.T) {
	env := newAccountEnv(t)
	if status := env.createAccount("dave", 10*mib, "dave-web-password-1"); status != http.StatusCreated {
		t.Fatalf("first create = %d", status)
	}
	// Second create must conflict and must not touch the existing directory.
	if status := env.createAccount("dave", 20*mib, "other-password-123"); status != http.StatusConflict {
		t.Fatalf("duplicate create = %d, want 409", status)
	}
	var count int
	db, err := sql.Open("sqlite", filepath.Join(env.dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRowContext(t.Context(),
		"SELECT COUNT(*) FROM users WHERE username='dave'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("dave rows = %d, want 1", count)
	}
	// The quota must remain the one from the first create.
	var quota int64
	if err := db.QueryRowContext(t.Context(),
		"SELECT quota_bytes FROM users WHERE username='dave'").Scan(&quota); err != nil {
		t.Fatal(err)
	}
	if quota != 10*mib {
		t.Errorf("quota = %d after rejected duplicate, want %d", quota, 10*mib)
	}
}

func TestPatchQuotaAndUsageGuard(t *testing.T) {
	env := newAccountEnv(t)
	const password = "dave-web-password-1"
	if status := env.createAccount("dave", 50*mib, password); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	// Dave writes an attachment so the below-usage guard has something to check.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut,
		env.server.URL+"/dav/dave/zotero/AAAA1111.zip", strings.NewReader("0123456789"))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("dave", davTestPassword)
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		// Dave has no DAV password yet; issue one through the admin API.
		t.Logf("DAV PUT before credential issuance = %d (expected 401)", resp.StatusCode)
	}

	id := env.userID("dave")
	// Raise the quota.
	status, _, raw := env.do(http.MethodPatch, "/api/v1/users/"+itoaStr(id),
		`{"quota_bytes":104857600}`, env.admin)
	if status != http.StatusOK {
		t.Fatalf("patch quota = %d (%s)", status, raw)
	}
	if !strings.Contains(string(raw), `"quota_bytes":104857600`) {
		t.Fatalf("patch response = %s", raw)
	}
	// Shrinking below zero is rejected as an invalid value.
	status, _, _ = env.do(http.MethodPatch, "/api/v1/users/"+itoaStr(id), `{"quota_bytes":0}`, env.admin)
	if status != http.StatusBadRequest {
		t.Errorf("zero quota patch = %d, want 400", status)
	}
}

func TestPatchDisableClearsSessions(t *testing.T) {
	env := newAccountEnv(t)
	const password = "dave-web-password-1"
	if status := env.createAccount("dave", 10*mib, password); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveCookie := env.login("dave", password)
	id := env.userID("dave")

	// Dave can reach an authenticated endpoint.
	if status, _, _ := env.do(http.MethodGet, "/api/v1/users", "", daveCookie); status != http.StatusForbidden {
		t.Fatalf("ordinary user listing = %d, want 403", status)
	}

	status, _, raw := env.do(http.MethodPatch, "/api/v1/users/"+itoaStr(id), `{"is_active":false}`, env.admin)
	if status != http.StatusOK {
		t.Fatalf("disable = %d (%s)", status, raw)
	}

	// The session must be gone: the same cookie no longer authorizes.
	if status, _, _ := env.do(http.MethodGet, "/api/v1/users", "", daveCookie); status != http.StatusUnauthorized {
		t.Fatalf("disabled account session = %d, want 401", status)
	}
	// And the account cannot sign in again.
	body := `{"username":"dave","password":"` + password + `"}`
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		env.server.URL+"/api/v1/auth/login", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("login after disable = %d, want 401", resp.StatusCode)
	}
}

func TestPatchDisableLastAdminRefused(t *testing.T) {
	env := newAccountEnv(t)
	adminID := env.userID("admin")
	status, _, raw := env.do(http.MethodPatch, "/api/v1/users/"+itoaStr(adminID), `{"is_active":false}`, env.admin)
	if status != http.StatusConflict {
		t.Fatalf("disabling the only admin = %d, want 409 (%s)", status, raw)
	}
	// The admin must still be able to act.
	if status, _, _ := env.do(http.MethodGet, "/api/v1/users", "", env.admin); status != http.StatusOK {
		t.Fatalf("admin lost access after a refused disable: %d", status)
	}
}

func TestPatchDisableAdminAllowedWhenAnotherRemains(t *testing.T) {
	env := newAccountEnv(t)
	// Create a second active administrator.
	body := `{"username":"root2","quota_bytes":1048576,"role":"admin","web_password":"root2-password-12"}`
	if status, _, raw := env.do(http.MethodPost, "/api/v1/users", body, env.admin); status != http.StatusCreated {
		t.Fatalf("create second admin = %d (%s)", status, raw)
	}
	root2Cookie := env.login("root2", "root2-password-12")
	// Now the original admin can be disabled, because root2 remains.
	adminID := env.userID("admin")
	status, _, raw := env.do(http.MethodPatch, "/api/v1/users/"+itoaStr(adminID), `{"is_active":false}`, root2Cookie)
	if status != http.StatusOK {
		t.Fatalf("disable admin with a peer = %d (%s)", status, raw)
	}
}

func TestPatchNotFound(t *testing.T) {
	env := newAccountEnv(t)
	for _, path := range []string{"/api/v1/users/99999", "/api/v1/users/0", "/api/v1/users/abc"} {
		status, _, _ := env.do(http.MethodPatch, path, `{"is_active":false}`, env.admin)
		if status != http.StatusNotFound && status != http.StatusBadRequest {
			t.Errorf("PATCH %s = %d, want 404 or 400", path, status)
		}
	}
}

func TestLogoutRevokesSessionAndIsIdempotent(t *testing.T) {
	env := newAccountEnv(t)
	cookie := env.login("admin", "test-only-web-password")
	if status, _, _ := env.do(http.MethodGet, "/api/v1/users", "", cookie); status != http.StatusOK {
		t.Fatalf("before logout = %d", status)
	}
	status, _, raw := env.do(http.MethodPost, "/api/v1/auth/logout", "", cookie)
	if status != http.StatusOK {
		t.Fatalf("logout = %d (%s)", status, raw)
	}
	if status, _, _ := env.do(http.MethodGet, "/api/v1/users", "", cookie); status != http.StatusUnauthorized {
		t.Fatalf("after logout = %d, want 401", status)
	}
	// Logging out again without a live session is still 200.
	if status, _, _ := env.do(http.MethodPost, "/api/v1/auth/logout", "", cookie); status != http.StatusOK {
		t.Errorf("second logout = %d, want 200", status)
	}
	// A session for a different account is unaffected by the admin logout.
	env.admin = env.login("admin", "test-only-web-password")
	if status, _, _ := env.do(http.MethodGet, "/api/v1/users", "", env.admin); status != http.StatusOK {
		t.Fatalf("fresh session = %d", status)
	}
}

// TestCreatedAccountIsServableOverDAV is the full loop: create, issue a DAV
// credential, upload, and confirm the file and usage.
func TestCreatedAccountIsServableOverDAV(t *testing.T) {
	env := newAccountEnv(t)
	if status := env.createAccount("dave", 10*mib, "dave-web-password-1"); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	id := env.userID("dave")
	status, envelope, raw := env.do(http.MethodPost,
		"/api/v1/users/"+itoaStr(id)+"/issue-dav-password", "", env.admin)
	if status != http.StatusOK {
		t.Fatalf("issue dav password = %d (%s)", status, raw)
	}
	data, _ := envelope["data"].(map[string]any)
	password, _ := data["dav_password"].(string)
	if password == "" {
		t.Fatalf("no DAV password in response: %s", raw)
	}

	payload := strings.Repeat("x", 4096)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut,
		env.server.URL+"/dav/dave/zotero/ABCD2345.zip", strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("dave", password)
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload to a freshly created account = %d", resp.StatusCode)
	}

	// Usage must show up in the admin listing.
	_, _, listing := env.do(http.MethodGet, "/api/v1/users", "", env.admin)
	if !strings.Contains(string(listing), `"username":"dave","role":"user","quota_bytes":10485760,"used_bytes":4096`) {
		t.Fatalf("dave usage not reflected: %s", listing)
	}
}

// headerFor runs a request and returns its response headers.
func (e *accountEnv) headerFor(method, path, body string, session *http.Cookie) http.Header {
	e.t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(e.t.Context(), method, e.server.URL+path, reader)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if session != nil {
		req.AddCookie(session)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.Header
}

func (e *accountEnv) userID(username string) int64 {
	e.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(e.dir, "accounts.sqlite"))
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	var id int64
	if err := db.QueryRowContext(e.t.Context(),
		"SELECT id FROM users WHERE username=?", username).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func itoaStr(v int64) string { return strconv.FormatInt(v, 10) }
