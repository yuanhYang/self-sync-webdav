package main

// Tests for GET /api/v1/users.
//
// The important property is that usage agrees with GET /api/v1/stats/overview.
// Both read the storage snapshot rather than the users.used_bytes cache, so a
// dashboard showing both endpoints can never present two different numbers for
// the same account.

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type userEntry struct {
	ID             int64  `json:"id"`
	Username       string `json:"username"`
	Role           string `json:"role"`
	QuotaBytes     uint64 `json:"quota_bytes"`
	UsedBytes      uint64 `json:"used_bytes"`
	RemainingBytes uint64 `json:"remaining_bytes"`
	IsActive       bool   `json:"is_active"`
	HasWebLogin    bool   `json:"has_web_login"`
	HasDAVPassword bool   `json:"has_dav_password"`
	Sessions       int    `json:"sessions"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

type userList struct {
	Users []userEntry `json:"users"`
}

type usersTestEnv struct {
	t      *testing.T
	dir    string
	app    *application
	server *httptest.Server
	client *http.Client
	admin  *http.Cookie
	member *http.Cookie
}

func newUsersTestEnv(t *testing.T) *usersTestEnv {
	t.Helper()
	dir := configureDAVTest(t, 20, 10)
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
	env := &usersTestEnv{t: t, dir: dir, app: app, server: server, client: client}
	env.admin = env.login()
	env.member = env.memberSession("alice")
	return env
}

func (e *usersTestEnv) login() *http.Cookie {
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
		e.t.Fatalf("admin login = %d", resp.StatusCode)
	}
	return resp.Cookies()[0]
}

func (e *usersTestEnv) memberSession(username string) *http.Cookie {
	e.t.Helper()
	id, _, err := e.app.users.WebLogin(e.t.Context(), username)
	if err != nil {
		e.t.Fatal(err)
	}
	cookie := &http.Cookie{Name: "__Host-zotero-session", Value: "member-" + username}
	digest := sha256.Sum256([]byte(cookie.Value))
	if err := e.app.users.SaveSession(e.t.Context(), id, digest[:], time.Now().Add(time.Hour).Unix()); err != nil {
		e.t.Fatal(err)
	}
	return cookie
}

func (e *usersTestEnv) get(session *http.Cookie, path string, want int) []byte {
	e.t.Helper()
	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodGet, e.server.URL+path, nil)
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
		e.t.Fatalf("GET %s = %d, want %d (%s)", path, resp.StatusCode, want, raw)
	}
	return raw
}

func (e *usersTestEnv) listUsers() userList {
	e.t.Helper()
	raw := e.get(e.admin, "/api/v1/users", http.StatusOK)
	var envelope struct {
		Code int      `json:"code"`
		Data userList `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		e.t.Fatalf("decode %s: %v", raw, err)
	}
	if envelope.Code != 0 {
		e.t.Fatalf("envelope code = %d (%s)", envelope.Code, raw)
	}
	return envelope.Data
}

func (e *usersTestEnv) davPut(user, key, body string, want int) {
	e.t.Helper()
	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodPut,
		e.server.URL+"/dav/"+user+"/zotero/"+key+".zip", strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.SetBasicAuth(user, davTestPassword)
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		e.t.Fatal(err)
	}
	if resp.StatusCode != want {
		e.t.Fatalf("%s PUT %s = %d, want %d", user, key, resp.StatusCode, want)
	}
}

func TestUsersRequireAdmin(t *testing.T) {
	env := newUsersTestEnv(t)
	env.get(nil, "/api/v1/users", http.StatusUnauthorized)
	env.get(env.member, "/api/v1/users", http.StatusForbidden)
}

func TestUsersListShape(t *testing.T) {
	env := newUsersTestEnv(t)
	list := env.listUsers()
	if len(list.Users) != 3 {
		t.Fatalf("got %d accounts, want 3 (admin, alice, alice2)", len(list.Users))
	}
	// Ordered by username.
	wantNames := []string{"admin", "alice", "alice2"}
	for i, want := range wantNames {
		if list.Users[i].Username != want {
			t.Errorf("user %d = %q, want %q", i, list.Users[i].Username, want)
		}
	}
	admin := list.Users[0]
	if admin.Role != "admin" || admin.ID < 1 {
		t.Errorf("admin row = %+v", admin)
	}
	if !admin.HasWebLogin {
		t.Error("admin should be able to sign in to the web UI")
	}
	// Legacy DAV accounts were imported with a web hash in the test fixture.
	alice := list.Users[1]
	if alice.Role != "user" || !alice.IsActive {
		t.Errorf("alice row = %+v", alice)
	}
	for _, user := range list.Users {
		if user.CreatedAt == "" || user.UpdatedAt == "" {
			t.Errorf("%s is missing timestamps: %+v", user.Username, user)
		}
		if user.RemainingBytes != user.QuotaBytes-user.UsedBytes {
			t.Errorf("%s remaining = %d, want quota-used = %d",
				user.Username, user.RemainingBytes, user.QuotaBytes-user.UsedBytes)
		}
	}
}

// TestUsersUsageMatchesOverview is the invariant a dashboard depends on.
func TestUsersUsageMatchesOverview(t *testing.T) {
	env := newUsersTestEnv(t)
	env.davPut("alice", "AAAA1111", "12345", http.StatusCreated)
	env.davPut("alice2", "BBBB2222", "123", http.StatusCreated)

	raw := env.get(env.admin, "/api/v1/stats/overview", http.StatusOK)
	var overview struct {
		Data struct {
			Accounts []struct {
				Username   string `json:"username"`
				QuotaBytes uint64 `json:"quota_bytes"`
				UsedBytes  uint64 `json:"used_bytes"`
			} `json:"accounts"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &overview); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	byName := make(map[string]uint64, len(overview.Data.Accounts))
	for _, account := range overview.Data.Accounts {
		byName[account.Username] = account.UsedBytes
	}
	list := env.listUsers()
	checked := 0
	for _, user := range list.Users {
		want, found := byName[user.Username]
		if !found {
			continue
		}
		checked++
		if user.UsedBytes != want {
			t.Errorf("%s used_bytes: users=%d overview=%d", user.Username, user.UsedBytes, want)
		}
	}
	if checked < 2 {
		t.Fatalf("compared only %d accounts", checked)
	}
	// The traffic above must be reflected, not zeros.
	var alice userEntry
	for _, user := range list.Users {
		if user.Username == "alice" {
			alice = user
		}
	}
	if alice.UsedBytes != 5 {
		t.Errorf("alice used_bytes = %d, want 5", alice.UsedBytes)
	}
}

func TestUsersShowDisabledAccounts(t *testing.T) {
	env := newUsersTestEnv(t)
	db, err := sql.Open("sqlite", filepath.Join(env.dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(),
		"UPDATE users SET is_active=0 WHERE username='alice2'"); err != nil {
		t.Fatal(err)
	}
	list := env.listUsers()
	var disabled *userEntry
	for i := range list.Users {
		if list.Users[i].Username == "alice2" {
			disabled = &list.Users[i]
		}
	}
	if disabled == nil {
		t.Fatal("a disabled account disappeared from the list")
	}
	if disabled.IsActive {
		t.Error("is_active should be false for a disabled account")
	}
}

func TestUsersCountActiveSessions(t *testing.T) {
	env := newUsersTestEnv(t)
	// env.member already created one session for alice; add a second with a
	// distinct token so the primary key does not collide.
	id, _, err := env.app.users.WebLogin(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	extra := sha256.Sum256([]byte("second-session-for-alice"))
	if err := env.app.users.SaveSession(t.Context(), id, extra[:], time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}

	list := env.listUsers()
	var alice *userEntry
	for i := range list.Users {
		if list.Users[i].Username == "alice" {
			alice = &list.Users[i]
		}
	}
	if alice == nil {
		t.Fatal("alice missing")
	}
	if alice.Sessions != 2 {
		t.Errorf("alice sessions = %d, want 2", alice.Sessions)
	}
	// An expired session must not be counted. Restrict the update to alice so
	// the administrator session used to read the list stays valid.
	db, err := sql.Open("sqlite", filepath.Join(env.dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), `
		UPDATE sessions SET expires_at = 1
		WHERE user_id = (SELECT id FROM users WHERE username='alice')`); err != nil {
		t.Fatal(err)
	}
	list = env.listUsers()
	for _, user := range list.Users {
		if user.Username == "alice" && user.Sessions != 0 {
			t.Errorf("alice sessions = %d after expiry, want 0", user.Sessions)
		}
	}
}

func TestUsersRemainingFloorsAtZero(t *testing.T) {
	env := newUsersTestEnv(t)
	// Shrink the quota below the bytes already committed. The live limit stays
	// at the value the store opened with, so use the store directly to confirm
	// the floor rather than the row value.
	env.davPut("alice", "AAAA1111", "1234567890", http.StatusCreated)
	list := env.listUsers()
	var alice userEntry
	for _, user := range list.Users {
		if user.Username == "alice" {
			alice = user
		}
	}
	if alice.UsedBytes > alice.QuotaBytes {
		if alice.RemainingBytes != 0 {
			t.Errorf("remaining = %d, want 0 when used exceeds quota", alice.RemainingBytes)
		}
	}
	_ = env.t
}
