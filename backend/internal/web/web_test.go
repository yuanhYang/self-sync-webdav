package web_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"self-sync-webdav/backend/internal/web"
)

func TestEmbeddedDefaultHandlerHasIndex(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	rec := httptest.NewRecorder()
	web.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /login = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", cc)
	}
}

func TestWebHandlerRoutingAndCaching(t *testing.T) {
	fakeDist := fstest.MapFS{
		"index.html":            {Data: []byte("<!doctype html><title>SPA</title>")},
		"favicon.svg":           {Data: []byte("<svg></svg>")},
		"assets/app-abc123.js":  {Data: []byte("console.log('ok')")},
		"assets/app-abc123.css": {Data: []byte("body{margin:0}")},
	}
	handler, err := web.NewHandler(fakeDist)
	if err != nil {
		t.Fatal(err)
	}

	// 1. All six SPA routes + root support GET and HEAD with revalidation cache.
	for _, route := range []string{
		"/",
		"/login",
		"/me",
		"/admin/overview",
		"/admin/users",
		"/admin/logs",
		"/admin/ops",
	} {
		getRec := httptest.NewRecorder()
		handler.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, route, nil))
		if getRec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", route, getRec.Code)
		}
		if cc := getRec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("GET %s Cache-Control = %q, want no-cache", route, cc)
		}
		if !strings.Contains(getRec.Body.String(), "<title>SPA</title>") {
			t.Errorf("GET %s did not return index.html", route)
		}

		etag := getRec.Header().Get("ETag")
		if etag == "" {
			t.Errorf("GET %s missing ETag", route)
		}

		// Conditional revalidation returns 304.
		condReq := httptest.NewRequest(http.MethodGet, route, nil)
		condReq.Header.Set("If-None-Match", etag)
		condRec := httptest.NewRecorder()
		handler.ServeHTTP(condRec, condReq)
		if condRec.Code != http.StatusNotModified {
			t.Errorf("conditional GET %s = %d, want 304", route, condRec.Code)
		}

		// HEAD returns 200 with empty body.
		headRec := httptest.NewRecorder()
		handler.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, route, nil))
		if headRec.Code != http.StatusOK {
			t.Errorf("HEAD %s = %d, want 200", route, headRec.Code)
		}
		if headRec.Body.Len() != 0 {
			t.Errorf("HEAD %s wrote %d body bytes, want 0", route, headRec.Body.Len())
		}
	}

	// 2. Hashed assets under /assets/ get immutable long-term caching.
	jsRec := httptest.NewRecorder()
	handler.ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, "/assets/app-abc123.js", nil))
	if jsRec.Code != http.StatusOK {
		t.Fatalf("GET /assets/app-abc123.js = %d, want 200", jsRec.Code)
	}
	if ct := jsRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Errorf("JS Content-Type = %q, want text/javascript", ct)
	}
	if cc := jsRec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Errorf("JS Cache-Control = %q, want immutable", cc)
	}

	// 3. Unhashed root asset gets no-cache.
	svgRec := httptest.NewRecorder()
	handler.ServeHTTP(svgRec, httptest.NewRequest(http.MethodGet, "/favicon.svg", nil))
	if svgRec.Code != http.StatusOK || svgRec.Header().Get("Content-Type") != "image/svg+xml" {
		t.Errorf("GET /favicon.svg = %d (%s)", svgRec.Code, svgRec.Header().Get("Content-Type"))
	}
	if cc := svgRec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("SVG Cache-Control = %q, want no-cache", cc)
	}

	// 4. Missing JS, directory paths, unknown routes, and backend prefixes return 404 (not HTML!).
	for _, missing := range []string{
		"/assets/missing.js",
		"/assets/",
		"/assets",
		"/unknown-route",
		"/admin",
		"/admin/unknown",
		"/api/v1/unknown",
		"/dav/alice/",
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, missing, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", missing, rec.Code)
		}
		body, _ := io.ReadAll(rec.Body)
		if strings.Contains(string(body), "<title>SPA</title>") {
			t.Errorf("GET %s leaked SPA index.html on 404", missing)
		}
	}

	// 5. Write methods on SPA pages or static assets return 405 Method Not Allowed.
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(method, "/login", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s /login = %d, want 405", method, rec.Code)
		}
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
			t.Errorf("%s /login Allow = %q, want GET, HEAD", method, allow)
		}
	}
}
