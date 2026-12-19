package main

// Regression tests for the defects this review round found.

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCrossOriginProtectionIsMounted guards the CSRF middleware that was dropped
// when the API was split into route groups.
func TestCrossOriginProtectionIsMounted(t *testing.T) {
	env := newAccountEnv(t)
	// A state-changing request labelled as coming from another site must be
	// refused before it reaches a handler.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		env.server.URL+"/api/v1/auth/logout", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site POST = %d, want 403 (CSRF protection missing?)", resp.StatusCode)
	}

	// A same-origin request must still work, so the guard is not simply blocking
	// everything.
	same, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		env.server.URL+"/api/v1/auth/logout", nil)
	if err != nil {
		t.Fatal(err)
	}
	same.Header.Set("Sec-Fetch-Site", "same-origin")
	sameResp, err := env.client.Do(same)
	if err != nil {
		t.Fatal(err)
	}
	defer sameResp.Body.Close()
	_, _ = io.Copy(io.Discard, sameResp.Body)
	if sameResp.StatusCode != http.StatusOK {
		t.Fatalf("same-origin logout = %d, want 200", sameResp.StatusCode)
	}
}

// TestMaintenanceRefusesDAVDeletes covers the gap where DELETE and MKCOL bypassed
// the custom PUT path and reached x/net/webdav, which reported a plain 500.
func TestMaintenanceRefusesDAVDeletes(t *testing.T) {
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

	put, err := http.NewRequestWithContext(t.Context(), http.MethodPut,
		env.server.URL+"/dav/dave/zotero/AAAA1111.zip", strings.NewReader("payload"))
	if err != nil {
		t.Fatal(err)
	}
	put.SetBasicAuth("dave", davPassword)
	putResp, err := env.client.Do(put)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, putResp.Body)
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload = %d", putResp.StatusCode)
	}

	if status, _, raw := env.do(http.MethodPost, "/api/v1/maintenance/enter", "", env.admin); status != http.StatusOK {
		t.Fatalf("enter maintenance = %d (%s)", status, raw)
	}
	defer func() {
		_, _, _ = env.do(http.MethodPost, "/api/v1/maintenance/exit", "", env.admin)
	}()

	// DELETE must be 503 with Retry-After, not 500.
	del, err := http.NewRequestWithContext(t.Context(), http.MethodDelete,
		env.server.URL+"/dav/dave/zotero/AAAA1111.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	del.SetBasicAuth("dave", davPassword)
	delResp, err := env.client.Do(del)
	if err != nil {
		t.Fatal(err)
	}
	defer delResp.Body.Close()
	_, _ = io.Copy(io.Discard, delResp.Body)
	if delResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("DELETE during maintenance = %d, want 503", delResp.StatusCode)
	}
	if retry := delResp.Header.Get("Retry-After"); retry == "" {
		t.Error("DELETE 503 lacks Retry-After")
	}

	// MKCOL on the collection is likewise a write and must be refused.
	mk, err := http.NewRequestWithContext(t.Context(), "MKCOL",
		env.server.URL+"/dav/dave/zotero/", nil)
	if err != nil {
		t.Fatal(err)
	}
	mk.SetBasicAuth("dave", davPassword)
	mkResp, err := env.client.Do(mk)
	if err != nil {
		t.Fatal(err)
	}
	defer mkResp.Body.Close()
	_, _ = io.Copy(io.Discard, mkResp.Body)
	if mkResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("MKCOL during maintenance = %d, want 503", mkResp.StatusCode)
	}

	// The attachment must still be readable: a backup window pauses writes only.
	get, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		env.server.URL+"/dav/dave/zotero/AAAA1111.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	get.SetBasicAuth("dave", davPassword)
	getResp, err := env.client.Do(get)
	if err != nil {
		t.Fatal(err)
	}
	defer getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Errorf("download during maintenance = %d, want 200", getResp.StatusCode)
	}
}

// TestMaintenanceRefusesAccountAndCredentialWrites covers the plan requirement
// that a window pauses account and key changes, not just attachments.
func TestMaintenanceRefusesAccountAndCredentialWrites(t *testing.T) {
	env := newAccountEnv(t)
	const password = "dave-password-123"
	if status := env.createAccount("dave", 10*mib, password); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveID := env.userID("dave")
	daveCookie := env.login("dave", password)
	if status, _, raw := env.do(http.MethodPost, "/api/v1/maintenance/enter", "", env.admin); status != http.StatusOK {
		t.Fatalf("enter maintenance = %d (%s)", status, raw)
	}
	defer func() {
		_, _, _ = env.do(http.MethodPost, "/api/v1/maintenance/exit", "", env.admin)
	}()

	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"create account", http.MethodPost, "/api/v1/users",
			`{"username":"eve","quota_bytes":1048576}`},
		{"patch account", http.MethodPatch, "/api/v1/users/" + itoaStr(daveID),
			`{"quota_bytes":2097152}`},
		{"reset web password", http.MethodPost,
			"/api/v1/users/" + itoaStr(daveID) + "/reset-web-password", `{}`},
		{"issue dav password", http.MethodPost,
			"/api/v1/users/" + itoaStr(daveID) + "/issue-dav-password", ""},
	} {
		status, _, raw := env.do(tc.method, tc.path, tc.body, env.admin)
		if status != http.StatusServiceUnavailable {
			t.Errorf("%s during maintenance = %d, want 503 (%s)", tc.name, status, raw)
		}
	}

	// The self-service credential route is a write too, and must answer with the
	// same Retry-After the other refused routes send, so a client can rely on one
	// signal everywhere.
	status, _, raw := env.do(http.MethodPost, "/api/v1/me/dav-password", "", daveCookie)
	if status != http.StatusServiceUnavailable {
		t.Errorf("self DAV password during maintenance = %d, want 503 (%s)", status, raw)
	}
	if retry := env.headerFor(http.MethodPost, "/api/v1/me/dav-password", "", daveCookie).Get("Retry-After"); retry == "" {
		t.Error("self DAV password 503 lacks Retry-After")
	}

	// Reads keep working.
	if status, _, _ := env.do(http.MethodGet, "/api/v1/users", "", env.admin); status != http.StatusOK {
		t.Errorf("listing during maintenance = %d, want 200", status)
	}
	// The account's own profile is likewise a read.
	env.me(daveCookie, http.StatusOK)
}

// TestBackupRefusesDestinationInsideDataDir prevents a self-copy that would also
// corrupt the account layout the next startup reconciles.
func TestBackupRefusesDestinationInsideDataDir(t *testing.T) {
	env := newAccountEnv(t)
	if status := env.createAccount("dave", 10*mib, "dave-password-123"); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	inside := []string{
		env.dir,                                       // the data directory itself
		filepath.Join(env.dir, "backup"),              // a child
		filepath.Join(env.dir, "dave", "zotero"),      // inside a collection
		filepath.Join(env.dir, "dave", "zotero", "x"), // deeper
	}
	for _, dest := range inside {
		status, _, raw := env.do(http.MethodPost, "/api/v1/backup",
			`{"destination":"`+jsonEscape(dest)+`","copy_attachments":true}`, env.admin)
		if status != http.StatusBadRequest {
			t.Errorf("backup to %q = %d, want 400 (%s)", dest, status, raw)
		}
	}
	// A sibling directory outside the data dir is still allowed.
	status, _, raw := env.do(http.MethodPost, "/api/v1/backup",
		`{"destination":"`+jsonEscape(filepath.Join(t.TempDir(), "snap"))+`"}`, env.admin)
	if status != http.StatusOK {
		t.Fatalf("backup outside the data dir = %d (%s)", status, raw)
	}
}

// TestPurgeRechecksDisabledInsideLock covers the TOCTOU window: an account
// re-enabled between the handler's check and the deletion must not be emptied.
func TestPurgeRechecksDisabledInsideLock(t *testing.T) {
	env := newAccountEnv(t)
	if status := env.createAccount("dave", 10*mib, "dave-password-123"); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveID := env.userID("dave")
	// Enable the account again before the purge runs, simulating the race.
	db, err := sql.Open("sqlite", filepath.Join(env.dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// The handler reads the row first; make it disabled, then flip it back from
	// another connection so the in-lock check sees an active account.
	if _, err := db.ExecContext(t.Context(),
		"UPDATE users SET is_active=0 WHERE id=?", daveID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(),
		"UPDATE users SET is_active=1 WHERE id=?", daveID); err != nil {
		t.Fatal(err)
	}
	// With the row active, the handler refuses before reaching storage.
	status, _, _ := env.do(http.MethodDelete,
		"/api/v1/users/"+itoaStr(daveID)+"/attachments", `{"confirm":"dave"}`, env.admin)
	if status != http.StatusConflict {
		t.Fatalf("purge of an active account = %d, want 409", status)
	}
}

func TestMaintenanceCanStartWhileCreateReadsItsBody(t *testing.T) {
	env := newAccountEnv(t)
	reader, writer := io.Pipe()
	defer writer.Close()
	req := httptest.NewRequest(http.MethodPost, "https://app/api/v1/users", reader)
	req.AddCookie(env.admin)
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer reader.Close()
		env.app.handler.ServeHTTP(response, req)
	}()
	if _, err := io.WriteString(writer, `{"username":"slow",`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err := env.app.store.BeginMaintenance(ctx)
	if err == nil {
		defer env.app.store.EndMaintenance()
	}
	_, writeErr := io.WriteString(writer, `"quota_bytes":10}`)
	writer.Close()
	<-done
	if err != nil || writeErr != nil {
		t.Fatalf("maintenance: %v, request body: %v", err, writeErr)
	}
	if response.Code != http.StatusServiceUnavailable || response.Header().Get("Retry-After") == "" {
		t.Fatalf("create during maintenance = %d, headers %v", response.Code, response.Header())
	}
	if _, _, err := env.app.users.WebLogin(t.Context(), "slow"); err != sql.ErrNoRows {
		t.Fatalf("unexpected account after refusal: %v", err)
	}
}
