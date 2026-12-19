package main

// Coverage for the two account lifecycle additions: web password reset and
// attachment reclamation.

import (
	"database/sql"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// TestResetWebPasswordRotatesAndClearsSessions covers the reset contract: the old
// password stops working, the new one works, and any existing session dies.
func TestResetWebPasswordRotatesAndClearsSessions(t *testing.T) {
	env := newAccountEnv(t)
	const oldPassword = "dave-password-123"
	if status := env.createAccount("dave", 10*mib, oldPassword); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveCookie := env.login("dave", oldPassword)
	daveID := env.userID("dave")

	// Reset without supplying a password: the server generates and returns one.
	status, envelope, raw := env.do(http.MethodPost,
		"/api/v1/users/"+itoaStr(daveID)+"/reset-web-password", `{}`, env.admin)
	if status != http.StatusOK {
		t.Fatalf("reset = %d (%s)", status, raw)
	}
	data, _ := envelope["data"].(map[string]any)
	generated, _ := data["web_password"].(string)
	if len(generated) < 12 {
		t.Fatalf("generated password is too short: %q", generated)
	}

	// The old session must be dead.
	if status, _, _ := env.do(http.MethodGet, "/api/v1/users", "", daveCookie); status != http.StatusUnauthorized {
		t.Errorf("session after reset = %d, want 401", status)
	}
	// The old password must be refused.
	if code := loginCode(t, env, "dave", oldPassword); code != http.StatusUnauthorized {
		t.Errorf("old password = %d, want 401", code)
	}
	// The generated one must work.
	if code := loginCode(t, env, "dave", generated); code != http.StatusOK {
		t.Errorf("generated password = %d, want 200", code)
	}
}

// TestResetWebPasswordWithSuppliedValue covers the operator choosing a password.
func TestResetWebPasswordWithSuppliedValue(t *testing.T) {
	env := newAccountEnv(t)
	if status := env.createAccount("dave", 10*mib, "dave-password-123"); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveID := env.userID("dave")
	const chosen = "operator-chosen-pw"
	status, envelope, raw := env.do(http.MethodPost,
		"/api/v1/users/"+itoaStr(daveID)+"/reset-web-password",
		`{"password":"`+chosen+`"}`, env.admin)
	if status != http.StatusOK {
		t.Fatalf("reset = %d (%s)", status, raw)
	}
	data, _ := envelope["data"].(map[string]any)
	if _, echoed := data["web_password"]; echoed {
		t.Error("a caller-supplied password must not be echoed back")
	}
	if code := loginCode(t, env, "dave", chosen); code != http.StatusOK {
		t.Errorf("chosen password = %d, want 200", code)
	}
}

func TestResetWebPasswordRejectsWeakValue(t *testing.T) {
	env := newAccountEnv(t)
	if status := env.createAccount("dave", 10*mib, "dave-password-123"); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveID := env.userID("dave")
	status, _, _ := env.do(http.MethodPost,
		"/api/v1/users/"+itoaStr(daveID)+"/reset-web-password",
		`{"password":"short"}`, env.admin)
	if status != http.StatusBadRequest {
		t.Errorf("short password = %d, want 400", status)
	}
}

func TestResetWebPasswordUnknownAccount(t *testing.T) {
	env := newAccountEnv(t)
	status, _, _ := env.do(http.MethodPost,
		"/api/v1/users/99999/reset-web-password", `{}`, env.admin)
	if status != http.StatusNotFound {
		t.Errorf("unknown account = %d, want 404", status)
	}
}

// TestPurgeRequiresDisabledAccount is the safety property: a live library must
// never be deleted underneath its Zotero client.
func TestPurgeRequiresDisabledAccount(t *testing.T) {
	env := newAccountEnv(t)
	if status := env.createAccount("dave", 10*mib, "dave-password-123"); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveID := env.userID("dave")
	status, _, raw := env.do(http.MethodDelete,
		"/api/v1/users/"+itoaStr(daveID)+"/attachments", `{"confirm":"dave"}`, env.admin)
	if status != http.StatusConflict {
		t.Fatalf("purge of an active account = %d, want 409 (%s)", status, raw)
	}
}

func TestPurgeRequiresMatchingConfirmation(t *testing.T) {
	env := newAccountEnv(t)
	if status := env.createAccount("dave", 10*mib, "dave-password-123"); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveID := env.userID("dave")
	// Disable first so the active check passes.
	if status, _, raw := env.do(http.MethodPatch, "/api/v1/users/"+itoaStr(daveID),
		`{"is_active":false}`, env.admin); status != http.StatusOK {
		t.Fatalf("disable = %d (%s)", status, raw)
	}
	for _, body := range []string{`{}`, `{"confirm":"wrong"}`, `{"confirm":""}`, `{"confirm":"DAVE"}`} {
		status, _, _ := env.do(http.MethodDelete,
			"/api/v1/users/"+itoaStr(daveID)+"/attachments", body, env.admin)
		if status != http.StatusBadRequest {
			t.Errorf("confirm %s = %d, want 400", body, status)
		}
	}
}

// TestPurgeReleasesBytesAndBudget walks the full reclamation: upload, disable,
// purge, and confirm the file is gone and the budget recovered.
func TestPurgeReleasesBytesAndBudget(t *testing.T) {
	env := newAccountEnv(t)
	const password = "dave-password-123"
	if status := env.createAccount("dave", 2*mib, password); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveID := env.userID("dave")
	status, envelope, raw := env.do(http.MethodPost,
		"/api/v1/users/"+itoaStr(daveID)+"/issue-dav-password", "", env.admin)
	if status != http.StatusOK {
		t.Fatalf("issue dav password = %d (%s)", status, raw)
	}
	davPassword, _ := envelope["data"].(map[string]any)["dav_password"].(string)

	// Fill most of the 2 MiB quota.
	payload := strings.Repeat("p", 1<<20)
	for _, key := range []string{"AAAA1111", "BBBB2222"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPut,
			env.server.URL+"/dav/dave/zotero/"+key+".zip", strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("dave", davPassword)
		resp, err := env.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("%s upload = %d", key, resp.StatusCode)
		}
	}

	before := env.overviewUsed()
	if before < 2*(1<<20) {
		t.Fatalf("overview used = %d before purge", before)
	}

	// Disable, then reclaim.
	if status, _, raw := env.do(http.MethodPatch, "/api/v1/users/"+itoaStr(daveID),
		`{"is_active":false}`, env.admin); status != http.StatusOK {
		t.Fatalf("disable = %d (%s)", status, raw)
	}
	status, envelope, raw = env.do(http.MethodDelete,
		"/api/v1/users/"+itoaStr(daveID)+"/attachments", `{"confirm":"dave"}`, env.admin)
	if status != http.StatusOK {
		t.Fatalf("purge = %d (%s)", status, raw)
	}
	released, _ := envelope["data"].(map[string]any)["released_bytes"].(float64)
	if int64(released) != 2*(1<<20) {
		t.Errorf("released %v bytes, want %d", released, 2*(1<<20))
	}

	// The files must be gone from disk.
	entries, err := filepath.Glob(filepath.Join(env.dir, "dave", "zotero", "*.zip"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("%d attachments remain on disk: %v", len(entries), entries)
	}
	// The global budget must have recovered.
	if after := env.overviewUsed(); after != 0 {
		t.Errorf("overview used = %d after purge, want 0", after)
	}

	// The account still exists and can be re-enabled with an empty library.
	if status, _, raw := env.do(http.MethodPatch, "/api/v1/users/"+itoaStr(daveID),
		`{"is_active":true}`, env.admin); status != http.StatusOK {
		t.Fatalf("re-enable = %d (%s)", status, raw)
	}
	db, err := sql.Open("sqlite", filepath.Join(env.dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var used int64
	if err := db.QueryRowContext(t.Context(),
		"SELECT used_bytes FROM users WHERE id=?", daveID).Scan(&used); err != nil {
		t.Fatal(err)
	}
	if used != 0 {
		t.Errorf("used_bytes cache = %d after purge, want 0", used)
	}
}

// overviewUsed reads the global committed bytes from the overview endpoint.
func (e *accountEnv) overviewUsed() uint64 {
	e.t.Helper()
	_, envelope, raw := e.do(http.MethodGet, "/api/v1/stats/overview", "", e.admin)
	data, _ := envelope["data"].(map[string]any)
	used, ok := data["used_bytes"].(float64)
	if !ok {
		e.t.Fatalf("overview has no used_bytes: %s", raw)
	}
	return uint64(used)
}

// loginCode posts a login and returns its status.
func loginCode(t *testing.T, env *accountEnv, username, password string) int {
	t.Helper()
	body := `{"username":"` + username + `","password":"` + password + `"}`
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
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}
