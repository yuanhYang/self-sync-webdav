package main

// Coverage for the self-service endpoints, which exist to prove the package
// split works: an ordinary account reaches its own data through package self
// without any administrator route.

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

type profile struct {
	ID             int64  `json:"id"`
	Username       string `json:"username"`
	Role           string `json:"role"`
	QuotaBytes     uint64 `json:"quota_bytes"`
	UsedBytes      uint64 `json:"used_bytes"`
	RemainingBytes uint64 `json:"remaining_bytes"`
	HasWebLogin    bool   `json:"has_web_login"`
	HasDAVPassword bool   `json:"has_dav_password"`
	Sessions       int    `json:"sessions"`
	DavURL         string `json:"dav_url"`
}

// me calls GET /api/v1/me and decodes the profile.
func (e *accountEnv) me(session *http.Cookie, want int) (profile, []byte) {
	e.t.Helper()
	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodGet,
		e.server.URL+"/api/v1/me", nil)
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
		e.t.Fatalf("GET /me = %d, want %d (%s)", resp.StatusCode, want, raw)
	}
	var envelope struct {
		Code int     `json:"code"`
		Data profile `json:"data"`
	}
	if want == http.StatusOK {
		if err := json.Unmarshal(raw, &envelope); err != nil {
			e.t.Fatalf("decode %s: %v", raw, err)
		}
		return envelope.Data, raw
	}
	return profile{}, raw
}

func TestSelfProfileRequiresLogin(t *testing.T) {
	env := newAccountEnv(t)
	env.me(nil, http.StatusUnauthorized)
}

// TestSelfProfileReportsOwnAccount checks an ordinary account sees itself and its
// own numbers, without any administrator privilege.
func TestSelfProfileReportsOwnAccount(t *testing.T) {
	env := newAccountEnv(t)
	const password = "dave-password-123"
	if status := env.createAccount("dave", 10*mib, password); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveCookie := env.login("dave", password)

	got, raw := env.me(daveCookie, http.StatusOK)
	if got.Username != "dave" || got.Role != "user" {
		t.Fatalf("profile = %+v (%s)", got, raw)
	}
	if got.QuotaBytes != 10*mib {
		t.Errorf("quota = %d, want %d", got.QuotaBytes, 10*mib)
	}
	if got.UsedBytes != 0 || got.RemainingBytes != got.QuotaBytes {
		t.Errorf("usage = %d used / %d remaining", got.UsedBytes, got.RemainingBytes)
	}
	if !got.HasWebLogin {
		t.Error("a freshly created account with a password should report a web login")
	}
	if got.HasDAVPassword {
		t.Error("a new account has no DAV credential yet")
	}
	if got.Sessions != 1 {
		t.Errorf("sessions = %d, want 1", got.Sessions)
	}
	// The client appends "zotero/" itself, so the base must stop at the account.
	if got.DavURL != "/dav/dave/" {
		t.Errorf("dav_url = %q, want /dav/dave/", got.DavURL)
	}
}

// TestSelfProfileUsageMatchesAdminView keeps the two audiences consistent.
func TestSelfProfileUsageMatchesAdminView(t *testing.T) {
	env := newAccountEnv(t)
	const password = "dave-password-123"
	if status := env.createAccount("dave", 10*mib, password); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveID := env.userID("dave")
	status, envelope, raw := env.do(http.MethodPost,
		"/api/v1/users/"+itoaStr(daveID)+"/issue-dav-password", "", env.admin)
	if status != http.StatusOK {
		t.Fatalf("issue = %d (%s)", status, raw)
	}
	davPassword, _ := envelope["data"].(map[string]any)["dav_password"].(string)

	const payload = "0123456789"
	put, err := http.NewRequestWithContext(t.Context(), http.MethodPut,
		env.server.URL+"/dav/dave/zotero/ABCD2345.zip", strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	put.SetBasicAuth("dave", davPassword)
	resp, err := env.client.Do(put)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload = %d", resp.StatusCode)
	}

	daveCookie := env.login("dave", password)
	got, _ := env.me(daveCookie, http.StatusOK)
	if got.UsedBytes != uint64(len(payload)) {
		t.Errorf("self used_bytes = %d, want %d", got.UsedBytes, len(payload))
	}
	if got.RemainingBytes != got.QuotaBytes-got.UsedBytes {
		t.Errorf("remaining = %d, want %d", got.RemainingBytes, got.QuotaBytes-got.UsedBytes)
	}

	// The administrator listing must agree byte for byte.
	_, _, listing := env.do(http.MethodGet, "/api/v1/users", "", env.admin)
	want := `"username":"dave","role":"user","quota_bytes":10485760,"used_bytes":10`
	if !strings.Contains(string(listing), want) {
		t.Fatalf("admin listing disagrees with the profile: %s", listing)
	}
}

// TestSelfDAVPasswordRotation lets an account replace its own credential.
func TestSelfDAVPasswordRotation(t *testing.T) {
	env := newAccountEnv(t)
	const password = "dave-password-123"
	if status := env.createAccount("dave", 10*mib, password); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveCookie := env.login("dave", password)

	// No credential yet: the profile says so.
	before, _ := env.me(daveCookie, http.StatusOK)
	if before.HasDAVPassword {
		t.Fatal("precondition: dave already has a DAV password")
	}

	// Issue one through the self-service route.
	status, envelope, raw := env.do(http.MethodPost, "/api/v1/me/dav-password", "", daveCookie)
	if status != http.StatusOK {
		t.Fatalf("rotate = %d (%s)", status, raw)
	}
	data, _ := envelope["data"].(map[string]any)
	first, _ := data["dav_password"].(string)
	// 16 characters over a 31-symbol alphabet is roughly 79 bits.
	if len(first) < 16 {
		t.Fatalf("issued password is too short: %q", first)
	}
	if data["dav_url"] != "/dav/dave/" {
		t.Errorf("dav_url = %v", data["dav_url"])
	}

	// It must work over DAV.
	options, err := http.NewRequestWithContext(t.Context(), http.MethodOptions,
		env.server.URL+"/dav/dave/zotero/", nil)
	if err != nil {
		t.Fatal(err)
	}
	options.SetBasicAuth("dave", first)
	optResp, err := env.client.Do(options)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, optResp.Body)
	_ = optResp.Body.Close()
	if optResp.StatusCode != http.StatusOK {
		t.Fatalf("DAV with the issued password = %d", optResp.StatusCode)
	}

	// Rotating again invalidates the previous one.
	status, envelope, raw = env.do(http.MethodPost, "/api/v1/me/dav-password", "", daveCookie)
	if status != http.StatusOK {
		t.Fatalf("second rotate = %d (%s)", status, raw)
	}
	second, _ := envelope["data"].(map[string]any)["dav_password"].(string)
	if second == first {
		t.Fatal("rotation produced the same password")
	}
	options2, err := http.NewRequestWithContext(t.Context(), http.MethodOptions,
		env.server.URL+"/dav/dave/zotero/", nil)
	if err != nil {
		t.Fatal(err)
	}
	options2.SetBasicAuth("dave", first)
	staleResp, err := env.client.Do(options2)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, staleResp.Body)
	_ = staleResp.Body.Close()
	if staleResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the previous password still works: %d", staleResp.StatusCode)
	}

	// The profile now reports a credential.
	after, _ := env.me(daveCookie, http.StatusOK)
	if !after.HasDAVPassword {
		t.Error("profile still reports no DAV password after issuing one")
	}
}

// TestSelfCannotReachAdminRoutes is the boundary the split is meant to keep: a
// signed-in ordinary account gets 403 everywhere under /api/v1 that is
// administrator-only.
func TestSelfCannotReachAdminRoutes(t *testing.T) {
	env := newAccountEnv(t)
	const password = "dave-password-123"
	if status := env.createAccount("dave", 10*mib, password); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveCookie := env.login("dave", password)
	daveID := env.userID("dave")

	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/v1/users", ""},
		{http.MethodPost, "/api/v1/users", `{"username":"x","quota_bytes":1}`},
		{http.MethodPatch, "/api/v1/users/" + itoaStr(daveID), `{"is_active":false}`},
		{http.MethodGet, "/api/v1/stats/overview", ""},
		{http.MethodGet, "/api/v1/logs", ""},
		{http.MethodPost, "/api/v1/backup", `{"destination":"/tmp/x"}`},
		{http.MethodPost, "/api/v1/maintenance/enter", ""},
		{http.MethodDelete, "/api/v1/users/" + itoaStr(daveID) + "/attachments", `{"confirm":"dave"}`},
		{http.MethodPost, "/api/v1/users/" + itoaStr(daveID) + "/reset-web-password", `{}`},
	} {
		status, _, raw := env.do(tc.method, tc.path, tc.body, daveCookie)
		if status != http.StatusForbidden {
			t.Errorf("%s %s = %d, want 403 (%s)", tc.method, tc.path, status, raw)
		}
	}
}

// TestSelfProfileReflectsQuotaChange proves the profile reads the live store
// limit, not a stale row, after an administrator changes it.
func TestSelfProfileReflectsQuotaChange(t *testing.T) {
	env := newAccountEnv(t)
	const password = "dave-password-123"
	if status := env.createAccount("dave", 10*mib, password); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveID := env.userID("dave")
	if status, _, raw := env.do(http.MethodPatch, "/api/v1/users/"+itoaStr(daveID),
		`{"quota_bytes":33554432}`, env.admin); status != http.StatusOK {
		t.Fatalf("patch = %d (%s)", status, raw)
	}
	daveCookie := env.login("dave", password)
	got, _ := env.me(daveCookie, http.StatusOK)
	if got.QuotaBytes != 32*mib {
		t.Errorf("profile quota = %d, want %d after an administrator raised it", got.QuotaBytes, 32*mib)
	}
	// The row must agree, so the two are not diverging silently.
	db, err := sql.Open("sqlite", filepath.Join(env.dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var row int64
	if err := db.QueryRowContext(t.Context(),
		"SELECT quota_bytes FROM users WHERE id=?", daveID).Scan(&row); err != nil {
		t.Fatal(err)
	}
	if row != 32*mib {
		t.Errorf("row quota = %d, want %d", row, 32*mib)
	}
}
