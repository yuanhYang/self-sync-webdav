package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAccountLifecycle(t *testing.T) {
	dir := t.TempDir()
	const web = "first-admin-secret"
	t.Setenv("DATA_DIR", dir)
	t.Setenv("ADMIN_INIT_USERNAME", "admin")
	t.Setenv("ADMIN_INIT_PASSWORD", web)
	t.Setenv("DAV_ACCOUNTS_FILE", "")
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	var server *httptest.Server
	var client *http.Client
	var app *application
	start := func() {
		t.Helper()
		var err error
		app, err = openApplication(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		server = httptest.NewUnstartedServer(app.handler)
		server.Config.ErrorLog = log.New(&logs, "", 0)
		server.StartTLS()
		client = server.Client()
		client.Jar, err = cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	stop := func() {
		server.Close()
		if err := app.Close(); err != nil {
			t.Fatal(err)
		}
	}
	start()
	t.Cleanup(func() {
		if server != nil {
			stop()
		}
	})
	call := func(method, path, body, davPass string, want int) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if davPass != "" {
			req.SetBasicAuth("admin", davPass)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s got %d want %d", method, path, res.StatusCode, want)
		}
		if strings.HasPrefix(path, "/api/") && res.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("credential response can be cached")
		}
		return res, data
	}
	login := func(pass string, status int) (*http.Response, []byte) {
		t.Helper()
		return call("POST", "/api/v1/auth/login", fmt.Sprintf(`{"username":"admin","password":%q}`, pass), "", status)
	}
	credential := func(path string) string {
		t.Helper()
		_, body := call("POST", path, "", "", 200)
		var result struct {
			Data struct {
				Password string `json:"dav_password"`
			}
		}
		if err := json.Unmarshal(body, &result); err != nil || result.Data.Password == "" {
			t.Fatal("missing one-time password")
		}
		return result.Data.Password
	}
	const davPath = "/dav/admin/"
	const wrong = "invalid-test-password"
	call("OPTIONS", davPath, "", web, 401)
	call("POST", "/api/v1/users/1/issue-dav-password", "", "", 401)
	login(wrong, 401)
	res, data := login(web, 200)
	var user struct {
		Data struct {
			ID int64 `json:"user_id"`
		}
	}
	if err := json.Unmarshal(data, &user); err != nil || user.Data.ID < 1 {
		t.Fatal("missing user ID")
	}
	cookies := res.Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("invalid session cookie")
	}
	base := fmt.Sprintf("/api/v1/users/%d/", user.Data.ID)
	issue, reset := base+"issue-dav-password", base+"reset-dav-password"
	call("POST", reset, "", "", 409)
	first := credential(issue)
	call("POST", issue, "", "", 409)
	call("OPTIONS", davPath, "", first, 200)
	second := credential(reset)
	if second == first {
		t.Fatal("reset reused credential")
	}
	call("OPTIONS", davPath, "", first, 401)
	call("OPTIONS", davPath, "", second, 200)
	login(second, 401)
	call("GET", reset, "", "", 405)

	stop()
	server = nil
	t.Setenv("ADMIN_INIT_PASSWORD", "different-init-password")
	t.Setenv("DAV_ACCOUNTS_FILE", filepath.Join(dir, "no-longer-mounted.json"))
	start()
	login("different-init-password", 401)
	login(web, 200)
	call("OPTIONS", davPath, "", first, 401)
	call("OPTIONS", davPath, "", second, 200)

	files, err := filepath.Glob(filepath.Join(dir, "accounts.sqlite*"))
	if err != nil || len(files) == 0 {
		t.Fatal("missing database files")
	}
	for _, secret := range []string{web, wrong, first, second, cookies[0].Value} {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("secret in application log")
		}
		for _, path := range files {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatal("plaintext secret persisted")
			}
		}
	}
}

func TestFailedBootstrapCanRetry(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	t.Setenv("ADMIN_INIT_PASSWORD", "")
	if app, err := openApplication(t.Context()); err == nil {
		app.Close()
		t.Fatal("bootstrapped without deployment secret")
	}
	t.Setenv("ADMIN_INIT_PASSWORD", "test-only-admin-password")
	t.Setenv("DAV_ACCOUNTS_FILE", filepath.Join(dir, "missing.json"))
	if app, err := openApplication(t.Context()); err == nil {
		app.Close()
		t.Fatal("accepted incomplete import")
	}
	t.Setenv("DAV_ACCOUNTS_FILE", "")
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
}
