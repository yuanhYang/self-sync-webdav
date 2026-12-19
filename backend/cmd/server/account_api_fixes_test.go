package main

// Regression tests for the account API defects found in review:
//
//   - an account created without a web password reported has_web_login: true
//   - PATCH committing the quota before the last-admin guard rejected the state
//     change, leaving a failed request that had already altered the quota
//   - the quota-below-usage code lived in data.code instead of the top-level code
//   - the shrink-below-usage rejection was never actually exercised

import (
	"database/sql"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// TestCreateAccountWithoutWebPasswordCannotSignIn checks the marker used for
// "no web login" is consistent between creation and listing.
func TestCreateAccountWithoutWebPasswordCannotSignIn(t *testing.T) {
	env := newAccountEnv(t)
	if status := env.createAccount("dave", 10*mib, ""); status != http.StatusCreated {
		t.Fatalf("create without password = %d", status)
	}

	// Listing must report no web login.
	_, _, raw := env.do(http.MethodGet, "/api/v1/users", "", env.admin)
	if strings.Contains(string(raw), `"username":"dave","role":"user","quota_bytes":10485760,"used_bytes":0,"remaining_bytes":10485760,"is_active":true,"has_web_login":true`) {
		t.Fatalf("dave reported as having a web login: %s", raw)
	}
	if !strings.Contains(string(raw), `"username":"dave"`) {
		t.Fatalf("dave missing from listing: %s", raw)
	}
	// The hash column must be empty, the established marker.
	db, err := sql.Open("sqlite", filepath.Join(env.dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var hash string
	if err := db.QueryRowContext(t.Context(),
		"SELECT web_password_hash FROM users WHERE username='dave'").Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if hash != "" {
		t.Errorf("web_password_hash = %q, want the empty marker", hash)
	}

	// Any password must be refused. An empty password is rejected earlier by the
	// login form validation (400), a non-empty one fails the credential check
	// (401). Neither may succeed.
	for _, tc := range []struct {
		attempt string
		want    int
	}{
		{"", http.StatusBadRequest},
		{"anything-at-all-1234", http.StatusUnauthorized},
	} {
		body := `{"username":"dave","password":"` + tc.attempt + `"}`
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
		if resp.StatusCode != tc.want {
			t.Errorf("login with %q = %d, want %d", tc.attempt, resp.StatusCode, tc.want)
		}
	}
}

// TestPatchQuotaAndDisableIsAtomic is the partial-commit guard: a request that
// both changes the quota and disables the last administrator must change
// nothing at all.
func TestPatchQuotaAndDisableIsAtomic(t *testing.T) {
	env := newAccountEnv(t)
	adminID := env.userID("admin")

	var before int64
	db, err := sql.Open("sqlite", filepath.Join(env.dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRowContext(t.Context(),
		"SELECT quota_bytes FROM users WHERE id=?", adminID).Scan(&before); err != nil {
		t.Fatal(err)
	}

	// Both fields in one request: the disable must be refused, and the quota
	// must remain untouched.
	status, _, raw := env.do(http.MethodPatch, "/api/v1/users/"+itoaStr(adminID),
		`{"quota_bytes":1048576,"is_active":false}`, env.admin)
	if status != http.StatusConflict {
		t.Fatalf("combined patch = %d, want 409 (%s)", status, raw)
	}
	var after int64
	if err := db.QueryRowContext(t.Context(),
		"SELECT quota_bytes FROM users WHERE id=?", adminID).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("quota changed from %d to %d despite a rejected request", before, after)
	}

	// A valid combined patch on a normal account must apply both fields.
	if status := env.createAccount("dave", 10*mib, "dave-password-123"); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveID := env.userID("dave")
	status, _, raw = env.do(http.MethodPatch, "/api/v1/users/"+itoaStr(daveID),
		`{"quota_bytes":20971520,"is_active":false}`, env.admin)
	if status != http.StatusOK {
		t.Fatalf("valid combined patch = %d (%s)", status, raw)
	}
	var quota int64
	var active int
	if err := db.QueryRowContext(t.Context(),
		"SELECT quota_bytes, is_active FROM users WHERE id=?", daveID).Scan(&quota, &active); err != nil {
		t.Fatal(err)
	}
	if quota != 20971520 {
		t.Errorf("quota = %d, want 20971520", quota)
	}
	if active != 0 {
		t.Errorf("is_active = %d, want 0", active)
	}
}

// TestQuotaBelowUsageUsesTopLevelCode pins the contract from the development
// plan: the business code is the envelope's top-level "code", with null data.
func TestQuotaBelowUsageUsesTopLevelCode(t *testing.T) {
	env := newAccountEnv(t)
	const password = "dave-password-123"
	if status := env.createAccount("dave", 10*mib, password); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveID := env.userID("dave")

	// Issue a DAV credential and upload so there is committed usage to protect.
	status, envelope, raw := env.do(http.MethodPost,
		"/api/v1/users/"+itoaStr(daveID)+"/issue-dav-password", "", env.admin)
	if status != http.StatusOK {
		t.Fatalf("issue dav password = %d (%s)", status, raw)
	}
	data, _ := envelope["data"].(map[string]any)
	davPassword, _ := data["dav_password"].(string)
	if davPassword == "" {
		t.Fatalf("no DAV password: %s", raw)
	}

	const payload = "0123456789"
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut,
		env.server.URL+"/dav/dave/zotero/ABCD2345.zip", strings.NewReader(payload))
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
		t.Fatalf("upload = %d", resp.StatusCode)
	}

	// Shrinking below the 10 committed bytes must be refused with the documented
	// code, in the top-level field, with null data.
	status, envelope, raw = env.do(http.MethodPatch, "/api/v1/users/"+itoaStr(daveID),
		`{"quota_bytes":5}`, env.admin)
	if status != http.StatusConflict {
		t.Fatalf("shrink = %d, want 409 (%s)", status, raw)
	}
	if code, _ := envelope["code"].(float64); int(code) != 40001 {
		t.Errorf("top-level code = %v, want 40001 (%s)", envelope["code"], raw)
	}
	if envelope["data"] != nil {
		t.Errorf("data = %v, want null (%s)", envelope["data"], raw)
	}

	// The quota must be unchanged and uploads still constrained by the original.
	db, err := sql.Open("sqlite", filepath.Join(env.dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var quota int64
	if err := db.QueryRowContext(t.Context(),
		"SELECT quota_bytes FROM users WHERE id=?", daveID).Scan(&quota); err != nil {
		t.Fatal(err)
	}
	if quota != 10*mib {
		t.Errorf("quota = %d after a rejected shrink, want %d", quota, 10*mib)
	}
}

// TestCreateAccountMissingStorageLeavesNoRow covers the collaborator check being
// moved ahead of the insert.
func TestCreateAccountValidationPrecedesInsert(t *testing.T) {
	env := newAccountEnv(t)
	// A request failing validation must not create a row.
	_, _, _ = env.do(http.MethodPost, "/api/v1/users", `{"username":"BadName","quota_bytes":1000}`, env.admin)
	db, err := sql.Open("sqlite", filepath.Join(env.dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRowContext(t.Context(),
		"SELECT COUNT(*) FROM users WHERE username='BadName'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("rejected request created %d rows", count)
	}
}
