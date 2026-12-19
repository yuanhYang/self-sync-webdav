package main

// Error responses must not carry filesystem detail. The review found three
// handlers concatenating err.Error() into the message; these tests pin the
// replacement behaviour so a future edit cannot reintroduce the leak.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFailedResponsesDoNotLeakPaths drives the operator endpoints into genuine
// failure and asserts the body names neither a path nor an OS error string.
func TestFailedResponsesDoNotLeakPaths(t *testing.T) {
	dir := configureDAVTest(t, 8*mib, 8*mib)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	}()
	server := httptest.NewTLSServer(app.handler)
	defer server.Close()
	client := server.Client()

	login, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		server.URL+"/api/v1/auth/login",
		strings.NewReader(`{"Username":"admin","Password":"test-only-web-password"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(login)
	if err != nil {
		t.Fatal(err)
	}
	cookies := resp.Cookies()
	resp.Body.Close()
	if len(cookies) == 0 {
		t.Fatal("login issued no session cookie")
	}
	session := cookies[0]

	call := func(method, path, body string) (int, string) {
		t.Helper()
		var reader *strings.Reader
		if body != "" {
			reader = strings.NewReader(body)
		} else {
			reader = strings.NewReader("")
		}
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(session)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		buf := make([]byte, 2048)
		n, _ := res.Body.Read(buf)
		return res.StatusCode, strings.TrimSpace(string(buf[:n]))
	}

	// A regular file standing in for a directory makes the snapshot fail after
	// the pre-flight checks, so the handler reaches its generic error branch.
	blockerDir := t.TempDir()
	blocker := filepath.Join(blockerDir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	destination, err := json.Marshal(filepath.Join(blocker, "sub"))
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"backup", http.MethodPost, "/api/v1/backup", `{"destination":` + string(destination) + `}`},
		{"backup-inside-data-dir", http.MethodPost, "/api/v1/backup", `{"destination":` + mustJSON(t, dir) + `}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := call(tc.method, tc.path, tc.body)
			if status < 400 {
				t.Fatalf("expected a failure, got HTTP %d: %s", status, body)
			}
			for _, secret := range []string{
				dir, blockerDir, blocker,
				"mkdir", "no such file", "cannot find", "Permission denied", "access is denied",
			} {
				if secret != "" && strings.Contains(body, secret) {
					t.Errorf("response leaked %q:\n%s", secret, body)
				}
			}
			// The generic message must still be present so the client can show it.
			if !strings.Contains(body, "message") {
				t.Errorf("response is not an envelope: %s", body)
			}
		})
	}
}

func mustJSON(t *testing.T, value string) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// TestCreateUserUsesSharedCredentialFlagName pins the field rename: a client
// reuses one type for the create response and the roster.
func TestCreateUserUsesSharedCredentialFlagName(t *testing.T) {
	configureDAVTest(t, 8*mib, 8*mib)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	}()
	server := httptest.NewTLSServer(app.handler)
	defer server.Close()
	client := server.Client()

	login, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		server.URL+"/api/v1/auth/login",
		strings.NewReader(`{"Username":"admin","Password":"test-only-web-password"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(login)
	if err != nil {
		t.Fatal(err)
	}
	session := resp.Cookies()[0]
	resp.Body.Close()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/api/v1/users",
		strings.NewReader(`{"username":"flagprobe","role":"user","quota_bytes":1048576,"web_password":""}`))
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(session)
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	buf := make([]byte, 1024)
	n, _ := res.Body.Read(buf)
	body := string(buf[:n])

	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create = HTTP %d: %s", res.StatusCode, body)
	}
	if strings.Contains(body, "has_web_password") {
		t.Errorf("create response still uses has_web_password:\n%s", body)
	}
	if !strings.Contains(body, "has_web_login") {
		t.Errorf("create response lacks has_web_login:\n%s", body)
	}
}
