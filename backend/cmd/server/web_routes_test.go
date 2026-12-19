package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestFrontendDeepLinksAndRouteBoundaries verifies the Phase 2 release routing
// contract: deep links serve HTML on GET/HEAD, missing assets answer 404, write
// methods on pages answer 405, and unknown /api or /dav routes keep backend
// responses instead of falling back to index.html.
func TestFrontendDeepLinksAndRouteBoundaries(t *testing.T) {
	env := newAccountEnv(t)

	for _, page := range []string{
		"/",
		"/login",
		"/register",
		"/forgot-password",
		"/me",
		"/admin/overview",
		"/admin/users",
		"/admin/logs",
		"/admin/ops",
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, env.server.URL+page, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := env.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", page, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("GET %s Content-Type = %q, want text/html", page, ct)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("GET %s Cache-Control = %q, want no-cache", page, cc)
		}
		if !strings.Contains(string(body), `<div id="root">`) {
			t.Errorf("GET %s missing SPA root mount: %s", page, body)
		}

		headReq, err := http.NewRequestWithContext(t.Context(), http.MethodHead, env.server.URL+page, nil)
		if err != nil {
			t.Fatal(err)
		}
		headResp, err := env.client.Do(headReq)
		if err != nil {
			t.Fatal(err)
		}
		headBody, _ := io.ReadAll(headResp.Body)
		headResp.Body.Close()
		if headResp.StatusCode != http.StatusOK || len(headBody) != 0 {
			t.Errorf("HEAD %s = %d (len=%d), want 200 empty body", page, headResp.StatusCode, len(headBody))
		}
	}

	// Missing JS asset returns 404, not SPA HTML.
	status, _, raw := env.do(http.MethodGet, "/assets/does-not-exist.js", "", nil)
	if status != http.StatusNotFound {
		t.Errorf("GET /assets/does-not-exist.js = %d, want 404", status)
	}
	if strings.Contains(string(raw), `<div id="root">`) {
		t.Errorf("missing JS asset fell back to index.html: %s", raw)
	}

	// Write method on SPA route returns 405.
	status, _, _ = env.do(http.MethodPost, "/login", `{}`, nil)
	if status != http.StatusMethodNotAllowed {
		t.Errorf("POST /login = %d, want 405", status)
	}

	// Unknown /api/* routes keep backend 404 and never return SPA HTML.
	for _, apiPath := range []string{"/api/v1/does-not-exist", "/api/unknown"} {
		status, _, raw = env.do(http.MethodGet, apiPath, "", env.admin)
		if status != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", apiPath, status)
		}
		if strings.Contains(string(raw), `<div id="root">`) {
			t.Errorf("GET %s leaked SPA HTML: %s", apiPath, raw)
		}
	}

	// Unauthenticated /dav/* retains 401 Basic Auth challenge.
	status, _, raw = env.do(http.MethodGet, "/dav/nobody/zotero/a.zip", "", nil)
	if status != http.StatusUnauthorized {
		t.Errorf("GET /dav/nobody/zotero/a.zip = %d, want 401", status)
	}
	if strings.Contains(string(raw), `<div id="root">`) {
		t.Errorf("DAV 401 leaked SPA HTML: %s", raw)
	}
}

func TestInitializingServesUIWhileBlockingBackend(t *testing.T) {
	var state applicationState
	routes := state.routes()

	// UI page loads during startup initialization so browser can display retry screen.
	uiRec := httptest.NewRecorder()
	routes.ServeHTTP(uiRec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if uiRec.Code != http.StatusOK {
		t.Fatalf("GET /login while initializing = %d, want 200", uiRec.Code)
	}

	// API and DAV still return 503 initializing.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/me"},
		{http.MethodPost, "/api/v1/auth/login"},
		{http.MethodGet, "/dav/alice/zotero/test.zip"},
	} {
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s while initializing = %d, want 503", tc.method, tc.path, rec.Code)
		}
	}
}
