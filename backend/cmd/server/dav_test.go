package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

const davTestPassword = "test-password"

func configureDAVTest(t *testing.T, accountQuota uint64, totalQuota uint64) string {
	t.Helper()
	dir := t.TempDir()
	hash, err := bcrypt.GenerateFromPassword([]byte(davTestPassword), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	config, err := json.Marshal(map[string]struct {
		PasswordHash string `json:"password_hash"`
		QuotaBytes   uint64 `json:"quota_bytes"`
	}{
		"alice":  {PasswordHash: string(hash), QuotaBytes: accountQuota},
		"alice2": {PasswordHash: string(hash), QuotaBytes: accountQuota},
	})
	if err != nil {
		t.Fatal(err)
	}
	accountsFile := filepath.Join(dir, "test-accounts.json")
	if err := os.WriteFile(accountsFile, config, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DAV_ACCOUNTS_FILE", accountsFile)
	t.Setenv("DATA_DIR", dir)
	t.Setenv("TOTAL_QUOTA_BYTES", strconv.FormatUint(totalQuota, 10))
	t.Setenv("MIN_FREE_BYTES", "0")
	t.Setenv("ADMIN_INIT_USERNAME", "admin")
	t.Setenv("ADMIN_INIT_PASSWORD", "test-only-web-password")
	return dir
}

func TestWebDAVHTTP(t *testing.T) {
	dir := configureDAVTest(t, 20, 10)
	password := davTestPassword
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if app != nil {
			app.Close()
		}
	}()
	server := httptest.NewServer(app.handler)
	defer server.Close()

	request := func(method, path, user string, body io.Reader, headers map[string]string, want int) (http.Header, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		if user != "" {
			req.SetBasicAuth(user, password)
		}
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s = %d, want %d (%s)", method, path, res.StatusCode, want, data)
		}
		return res.Header, string(data)
	}

	const owner = "/dav/alice"
	const attachment = owner + "/zotero/zotero-test-file.prop"
	header, _ := request("OPTIONS", owner+"/zotero/", "", nil, nil, http.StatusUnauthorized)
	if header.Get("WWW-Authenticate") == "" {
		t.Fatal("401 is missing Basic Auth challenge")
	}
	header, _ = request("OPTIONS", owner+"/zotero/", "alice", nil, nil, http.StatusOK)
	if header.Get("DAV") != "1" {
		t.Fatal("missing WebDAV class 1 header")
	}
	_, root := request("PROPFIND", owner+"/", "alice", nil, map[string]string{"Depth": "1"}, http.StatusMultiStatus)
	if !strings.Contains(root, owner+"/zotero/") || strings.Contains(root, ".staging") {
		t.Fatalf("unexpected DAV home listing: %s", root)
	}

	// The store creates the Zotero directory on startup. A fresh or removed
	// directory can also be recreated through the DAV collection operation.
	if err := os.Remove(filepath.Join(dir, "alice", "zotero")); err != nil {
		t.Fatal(err)
	}
	request("MKCOL", owner+"/zotero/", "alice", nil, nil, http.StatusCreated)
	request("MKCOL", owner+"/zotero/", "alice", nil, nil, http.StatusMethodNotAllowed)
	request("GET", attachment, "alice", nil, nil, http.StatusNotFound)
	created, _ := request("PUT", attachment, "alice", strings.NewReader("old"), nil, http.StatusCreated)
	request("GET", attachment, "alice2", nil, nil, http.StatusUnauthorized)
	request("GET", owner+"/zotero/%2e%2e/.staging/file", "alice", nil, nil, http.StatusNotFound)
	request("GET", owner+"/zotero%2fzotero-test-file.prop", "alice", nil, nil, http.StatusNotFound)

	for _, depth := range []string{"", "0", "1"} {
		var headers map[string]string
		if depth != "" {
			headers = map[string]string{"Depth": depth}
		}
		_, listing := request("PROPFIND", owner+"/zotero/", "alice", nil, headers, http.StatusMultiStatus)
		if strings.Contains(listing, "zotero-test-file.prop") != (depth == "1") {
			t.Errorf("PROPFIND depth %s returned unexpected contents", depth)
		}
	}
	request("PROPFIND", owner+"/zotero/", "alice", nil, map[string]string{"Depth": "infinity"}, http.StatusForbidden)
	header, _ = request("HEAD", attachment, "alice", nil, nil, http.StatusOK)
	tag := header.Get("ETag")
	if tag == "" || tag != created.Get("ETag") || header.Get("Content-Length") != "3" {
		t.Fatalf("unexpected HEAD headers: %v", header)
	}

	request("PUT", attachment, "alice", strings.NewReader("again"), map[string]string{"If-None-Match": "*"}, http.StatusPreconditionFailed)
	request("PUT", attachment, "alice", strings.NewReader("too long"), nil, http.StatusInsufficientStorage)
	unknownLength := io.NopCloser(strings.NewReader("too long"))
	request("PUT", attachment, "alice", unknownLength, nil, http.StatusInsufficientStorage)
	_, data := request("GET", attachment, "alice", nil, nil, http.StatusOK)
	if data != "old" {
		t.Fatalf("failed upload changed attachment: %q", data)
	}

	updated, _ := request("PUT", attachment, "alice", strings.NewReader("new"), map[string]string{"If-Match": tag}, http.StatusNoContent)
	header, data = request("GET", attachment, "alice", nil, nil, http.StatusOK)
	if updated.Get("ETag") == "" || updated.Get("ETag") != header.Get("ETag") {
		t.Fatalf("PUT validator %q, GET %q", updated.Get("ETag"), header.Get("ETag"))
	}
	if data != "new" {
		t.Fatalf("successful overwrite returned %q", data)
	}
	request("DELETE", attachment, "alice", nil, nil, http.StatusNoContent)
	request("GET", attachment, "alice", nil, nil, http.StatusNotFound)
	request("DELETE", attachment, "alice", nil, nil, http.StatusNotFound)

	other := "/dav/alice2/zotero/ABCD1234.zip"
	request("PUT", other, "alice2", strings.NewReader("1234567890"), nil, http.StatusCreated)
	// A stale commissioning file must never undo a credential reset on restart.
	id, _, err := app.users.WebLogin(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := bcrypt.GenerateFromPassword([]byte("new-dav-credential"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.users.Rotate(t.Context(), id, string(rotated), true); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
	app, err = openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	server = httptest.NewServer(app.handler)
	defer server.Close()
	request("OPTIONS", owner+"/", "alice", nil, nil, 401)
	password = "new-dav-credential"
	request("OPTIONS", owner+"/", "alice", nil, nil, 200)
}
