package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStorageOverview(t *testing.T) {
	configureDAVTest(t, 20, 10)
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
	client.Timeout = 5 * time.Second

	call := func(method, path, body, owner string, session *http.Cookie, want int) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if owner != "" {
			req.SetBasicAuth(owner, davTestPassword)
		}
		if session != nil {
			req.AddCookie(session)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(resp.Body)
		if err := errors.Join(readErr, resp.Body.Close()); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want {
			t.Fatalf("%s %s = %d, want %d (%s)", method, path, resp.StatusCode, want, data)
		}
		return resp, data
	}

	const path = "/api/v1/stats/overview"
	call(http.MethodGet, path, "", "", nil, http.StatusUnauthorized)
	login, _ := call(http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"test-only-web-password"}`, "", nil, http.StatusOK)
	cookies := login.Cookies()
	if len(cookies) != 1 {
		t.Fatal("administrator login did not issue a session cookie")
	}
	admin := cookies[0]
	// Legacy DAV users have no web password. Seed an ordinary user's session
	// to test role enforcement using the same session path as a web login.
	id, _, err := app.users.WebLogin(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	user := &http.Cookie{Name: admin.Name, Value: "ordinary-user-test-session"}
	digest := sha256.Sum256([]byte(user.Value))
	if err := app.users.SaveSession(t.Context(), id, digest[:], time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	call(http.MethodGet, path, "", "", user, http.StatusForbidden)

	type account struct {
		Username   string `json:"username"`
		QuotaBytes uint64 `json:"quota_bytes"`
		UsedBytes  uint64 `json:"used_bytes"`
	}
	checkUsage := func(alice, alice2 uint64) {
		t.Helper()
		resp, body := call(http.MethodGet, path, "", "", admin, http.StatusOK)
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("administrator usage response can be cached")
		}
		var overview struct {
			Code int `json:"code"`
			Data struct {
				Total     uint64    `json:"total_quota_bytes"`
				Used      uint64    `json:"used_bytes"`
				Reserved  uint64    `json:"reserved_bytes"`
				Remaining uint64    `json:"remaining_budget_bytes"`
				Accounts  []account `json:"accounts"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &overview); err != nil {
			t.Fatal(err)
		}
		wantAccounts := []account{{"admin", 10, 0}, {"alice", 20, alice}, {"alice2", 20, alice2}}
		data := overview.Data
		if overview.Code != 0 || data.Total != 10 || data.Used != alice+alice2 || data.Reserved != 0 ||
			data.Remaining != 10-alice-alice2 || !slices.Equal(data.Accounts, wantAccounts) {
			t.Fatalf("overview for alice=%d and alice2=%d: %s", alice, alice2, body)
		}
	}

	const alicePath = "/dav/alice/zotero/ABCD1234.zip"
	const alice2Path = "/dav/alice2/zotero/WXYZ1234.zip"
	checkUsage(0, 0)
	call(http.MethodPut, alicePath, "1234", "alice", nil, http.StatusCreated)
	call(http.MethodPut, alice2Path, "xyz", "alice2", nil, http.StatusCreated)
	checkUsage(4, 3)
	call(http.MethodPut, alicePath, "1", "alice", nil, http.StatusNoContent)
	checkUsage(1, 3)
	call(http.MethodDelete, alice2Path, "", "alice2", nil, http.StatusNoContent)
	checkUsage(1, 0)
}
