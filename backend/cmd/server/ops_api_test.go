package main

// End-to-end coverage for the operator backup and maintenance endpoints, using
// the real VACUUM INTO against a live database.

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"self-sync-webdav/backend/internal/storage"
)

type opsEnv struct {
	*accountEnv
}

func newOpsEnv(t *testing.T) *opsEnv {
	return &opsEnv{accountEnv: newAccountEnv(t)}
}

// TestBackupProducesRestorableDatabase runs a real VACUUM INTO and then opens the
// copy, which is the only way to prove the snapshot is a valid database.
func TestBackupProducesRestorableDatabase(t *testing.T) {
	env := newOpsEnv(t)
	if status := env.createAccount("dave", 10*mib, "dave-password-123"); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	// Give the database some state worth copying.
	body := `{"username":"eve","quota_bytes":1048576}`
	if status, _, raw := env.do(http.MethodPost, "/api/v1/users", body, env.admin); status != http.StatusCreated {
		t.Fatalf("create eve = %d (%s)", status, raw)
	}
	const archive = "original attachment bytes"
	const fileName = "ABCD1234.zip"
	if _, err := env.app.store.Put(t.Context(), "alice", fileName, strings.NewReader(archive), int64(len(archive))); err != nil {
		t.Fatal(err)
	}

	dest := filepath.Join(t.TempDir(), "snapshot")
	status, envelope, raw := env.do(http.MethodPost, "/api/v1/backup",
		`{"destination":"`+jsonEscape(dest)+`","copy_attachments":true}`, env.admin)
	if status != http.StatusOK {
		t.Fatalf("backup = %d (%s)", status, raw)
	}
	data, _ := envelope["data"].(map[string]any)
	dbPath, _ := data["database_path"].(string)
	if dbPath == "" {
		t.Fatalf("no database_path in %s", raw)
	}
	if data["manifest_path"] != filepath.Join(dest, storage.BackupManifestName) {
		t.Fatalf("wrong manifest path in %s", raw)
	}
	if count, err := storage.VerifyBackup(t.Context(), dest, ""); err != nil || count != 2 {
		t.Fatalf("snapshot verification = %d, %v", count, err)
	}

	// Restore into an empty directory and verify the layout the app will open.
	restored := t.TempDir()
	if err := os.CopyFS(restored, os.DirFS(filepath.Join(dest, "attachments"))); err != nil {
		t.Fatal(err)
	}
	dbBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(restored, "accounts.sqlite"), dbBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if count, err := storage.VerifyBackup(t.Context(), dest, restored); err != nil || count != 2 {
		t.Fatalf("restored volume verification = %d, %v", count, err)
	}
	for _, test := range []struct {
		root, path, target string
	}{
		{dest, "attachments/alice/zotero/extra_dir", ""},
		{restored, "alice/zotero/extra_dir", restored},
		{restored, "alice/.staging", restored},
	} {
		dir := filepath.Join(test.root, filepath.FromSlash(test.path))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := storage.VerifyBackup(t.Context(), dest, test.target); err == nil || !strings.Contains(err.Error(), "unexpected backup directory") {
			t.Fatalf("unexpected directory %q was not rejected: %v", test.path, err)
		}
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(restored, "alice", "zotero", fileName)
	if err := os.WriteFile(file, []byte(strings.Repeat("x", len(archive))), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.VerifyBackup(t.Context(), dest, restored); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("same-size corrupt attachment was not rejected: %v", err)
	}
	if err := os.WriteFile(file, []byte(archive), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DATA_DIR", restored)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	server := httptest.NewTLSServer(app.handler)
	defer server.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/dav/alice/zotero/"+fileName, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("alice", davTestPassword)
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || string(got) != archive {
		t.Fatalf("restored DAV attachment: status %d, bytes %q, error %v", resp.StatusCode, got, err)
	}

	// The copy must be a readable database containing both accounts.
	copied, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	defer copied.Close()
	var integrity string
	if err := copied.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("SQLite integrity check: %q, %v", integrity, err)
	}
	var count int
	if err := copied.QueryRow("SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		t.Fatalf("query backup: %v", err)
	}
	if count < 3 {
		t.Errorf("backup holds %d users, want at least 3", count)
	}
	var name string
	if err := copied.QueryRow("SELECT username FROM users WHERE username='dave'").Scan(&name); err != nil {
		t.Errorf("dave missing from the backup: %v", err)
	}

	// Writes are accepted again afterwards.
	if status := env.createAccount("frank", 10*mib, "frank-password-1"); status != http.StatusCreated {
		t.Fatalf("create after backup = %d", status)
	}
}

// TestBackupRefusesExistingTarget guards against silently merging snapshots.
func TestBackupRefusesExistingTarget(t *testing.T) {
	env := newOpsEnv(t)
	dest := filepath.Join(t.TempDir(), "snapshot")
	if status, _, raw := env.do(http.MethodPost, "/api/v1/backup",
		`{"destination":"`+jsonEscape(dest)+`"}`, env.admin); status != http.StatusOK {
		t.Fatalf("first backup = %d (%s)", status, raw)
	}
	if count, err := storage.VerifyBackup(t.Context(), dest, ""); err != nil || count != 1 {
		t.Fatalf("database-only verification = %d, %v", count, err)
	}
	if _, err := storage.VerifyBackup(t.Context(), dest, t.TempDir()); err == nil || !strings.Contains(err.Error(), "database-only") {
		t.Fatalf("database-only backup accepted as a full restore: %v", err)
	}
	if status, _, raw := env.do(http.MethodPost, "/api/v1/backup",
		`{"destination":"`+jsonEscape(dest)+`"}`, env.admin); status != http.StatusConflict {
		t.Fatalf("second backup into the same directory = %d, want 409 (%s)", status, raw)
	}
	if err := os.Mkdir(filepath.Join(dest, "attachments"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.VerifyBackup(t.Context(), dest, ""); err == nil || !strings.Contains(err.Error(), "unexpected attachments entry") {
		t.Fatalf("database-only verification accepted an empty attachments tree: %v", err)
	}

	occupied := t.TempDir()
	if err := os.Mkdir(filepath.Join(occupied, "attachments"), 0o700); err != nil {
		t.Fatal(err)
	}
	if status, _, raw := env.do(http.MethodPost, "/api/v1/backup",
		`{"destination":"`+jsonEscape(occupied)+`"}`, env.admin); status != http.StatusConflict {
		t.Fatalf("backup into a directory with an existing attachments tree = %d, want 409 (%s)", status, raw)
	}
	if _, err := os.Stat(filepath.Join(occupied, "database.sqlite")); !os.IsNotExist(err) {
		t.Fatalf("database written to rejected destination: %v", err)
	}
}

func TestBackupRejectsLinkedDataDirectory(t *testing.T) {
	env := newOpsEnv(t)
	alias := filepath.Join(t.TempDir(), "data-link")
	if err := os.Symlink(env.dir, alias); err != nil {
		t.Skipf("create directory link: %v", err)
	}
	dest := filepath.Join(alias, "missing", "snapshot")
	status, _, raw := env.do(http.MethodPost, "/api/v1/backup",
		`{"destination":"`+jsonEscape(dest)+`"}`, env.admin)
	if status != http.StatusBadRequest {
		t.Fatalf("linked destination = %d (%s)", status, raw)
	}
	if _, err := os.Stat(filepath.Join(env.dir, "missing")); !os.IsNotExist(err) {
		t.Fatalf("destination created: %v", err)
	}
}

func TestBackupRejectsBadInput(t *testing.T) {
	env := newOpsEnv(t)
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"missing destination", `{}`, http.StatusBadRequest},
		{"relative destination", `{"destination":"relative/path"}`, http.StatusBadRequest},
		{"empty destination", `{"destination":""}`, http.StatusBadRequest},
		{"malformed", `{`, http.StatusBadRequest},
		{"unknown field", `{"destination":"/tmp/x","nope":1}`, http.StatusBadRequest},
	} {
		status, _, raw := env.do(http.MethodPost, "/api/v1/backup", tc.body, env.admin)
		if status != tc.want {
			t.Errorf("%s: status = %d, want %d (%s)", tc.name, status, tc.want, raw)
		}
	}
}

// TestBackupRequiresAdmin keeps the operator surface administrator-only.
func TestBackupRequiresAdmin(t *testing.T) {
	env := newOpsEnv(t)
	if status, _, _ := env.do(http.MethodPost, "/api/v1/backup", `{"destination":"/tmp/x"}`, nil); status != http.StatusUnauthorized {
		t.Errorf("backup without a session = %d, want 401", status)
	}
	if status, _, _ := env.do(http.MethodGet, "/api/v1/maintenance", "", nil); status != http.StatusUnauthorized {
		t.Errorf("maintenance status without a session = %d, want 401", status)
	}
}

// TestMaintenanceEndpointRefusesWrites drives the operator window end to end: a
// DAV upload must be refused with 503 and Retry-After, and accepted again after
// the window closes.
func TestMaintenanceEndpointRefusesWrites(t *testing.T) {
	env := newOpsEnv(t)
	const password = "dave-password-123"
	if status := env.createAccount("dave", 10*mib, password); status != http.StatusCreated {
		t.Fatalf("create = %d", status)
	}
	daveID := env.userID("dave")
	status, envelope, raw := env.do(http.MethodPost,
		"/api/v1/users/"+itoaStr(daveID)+"/issue-dav-password", "", env.admin)
	if status != http.StatusOK {
		t.Fatalf("issue dav password = %d (%s)", status, raw)
	}
	davPassword, _ := envelope["data"].(map[string]any)["dav_password"].(string)

	// Confirm the upload works before the window.
	put := func(body string) *http.Response {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPut,
			env.server.URL+"/dav/dave/zotero/AAAA1111.zip", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("dave", davPassword)
		resp, err := env.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp
	}
	if resp := put("first"); resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload before maintenance = %d", resp.StatusCode)
	}

	// Enter maintenance.
	if status, _, raw := env.do(http.MethodPost, "/api/v1/maintenance/enter", "", env.admin); status != http.StatusOK {
		t.Fatalf("enter maintenance = %d (%s)", status, raw)
	}
	// The gate must report the window it just entered. A new variable is declared
	// here on purpose: reusing an outer status would silently check the previous
	// request's result.
	if status, envelope, raw := env.do(http.MethodGet, "/api/v1/maintenance", "", env.admin); status != http.StatusOK {
		t.Fatalf("maintenance status = %d (%s)", status, raw)
	} else if data, ok := envelope["data"].(map[string]any); !ok || data["state"] != "maintenance" {
		t.Fatalf("maintenance state = %v, want maintenance (%s)", envelope["data"], raw)
	}

	// A write is refused with 503 and a Retry-After.
	resp := put("during")
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("upload during maintenance = %d, want 503", resp.StatusCode)
	}
	if retry := resp.Header.Get("Retry-After"); retry == "" {
		t.Error("503 during maintenance lacks Retry-After")
	}
	// Reads keep working: the earlier attachment is still downloadable.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		env.server.URL+"/dav/dave/zotero/AAAA1111.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("dave", davPassword)
	getResp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Errorf("download during maintenance = %d, want 200", getResp.StatusCode)
	}

	// Leaving maintenance restores writes.
	if status, _, raw := env.do(http.MethodPost, "/api/v1/maintenance/exit", "", env.admin); status != http.StatusOK {
		t.Fatalf("exit maintenance = %d (%s)", status, raw)
	}
	if resp := put("after"); resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload after maintenance = %d", resp.StatusCode)
	}
}

func TestMaintenanceRejectsUnknownAction(t *testing.T) {
	env := newOpsEnv(t)
	for _, action := range []string{"start", "stop", "on"} {
		if status, _, _ := env.do(http.MethodPost, "/api/v1/maintenance/"+action, "", env.admin); status != http.StatusBadRequest {
			t.Errorf("action %q = %d, want 400", action, status)
		}
	}
	// Entering twice conflicts rather than silently nesting.
	if status, _, _ := env.do(http.MethodPost, "/api/v1/maintenance/enter", "", env.admin); status != http.StatusOK {
		t.Fatal("first enter failed")
	}
	defer func() {
		_, _, _ = env.do(http.MethodPost, "/api/v1/maintenance/exit", "", env.admin)
	}()
	if status, _, _ := env.do(http.MethodPost, "/api/v1/maintenance/enter", "", env.admin); status != http.StatusConflict {
		t.Errorf("second enter = %d, want 409", status)
	}
}

func jsonEscape(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return value
	}
	return strings.Trim(string(encoded), `"`)
}

var _ = os.Stat
