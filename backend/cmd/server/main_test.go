package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type statusResponse struct {
	Code int
	Data struct{ Status string }
}

func checkClose(t *testing.T, closer io.Closer) {
	t.Helper()
	if err := closer.Close(); err != nil {
		t.Error(err)
	}
}

func TestHealth(t *testing.T) {
	var state applicationState
	recorder := httptest.NewRecorder()
	state.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, healthPath, nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	var body statusResponse
	if err := json.NewDecoder(recorder.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Code != 0 || body.Data.Status != "ok" {
		t.Errorf("unexpected health response: %+v", body)
	}
}

func TestRequestReadTimeout(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{"", 10 * time.Minute},
		{"45m", 45 * time.Minute},
		{"1h30m", 90 * time.Minute},
		{"0s", 0},
		{"-1m", 0},
		{"600", 0},
		{"2562047h47m", 0}, // The duration plus Caddy's margin overflows.
	} {
		t.Setenv("REQUEST_READ_TIMEOUT", tc.value)
		timeout, err := requestReadTimeout()
		if tc.want == 0 {
			if err == nil || !strings.Contains(err.Error(), "REQUEST_READ_TIMEOUT") {
				t.Errorf("%q: expected a configuration error, got %v", tc.value, err)
			}
		} else if err != nil || timeout != tc.want {
			t.Errorf("%q: got (%s, %v), want %s", tc.value, timeout, err, tc.want)
		}
	}
}

func TestServerReadiness(t *testing.T) {
	dir := configureDAVTest(t, 20, 10)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	baseURL := "http://" + listener.Addr().String()
	ctx, cancel := context.WithCancel(t.Context())
	startInitialization := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- serveOnListener(ctx, listener, func(ctx context.Context) (*application, error) {
			select {
			case <-startInitialization:
				return openApplication(ctx)
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}, defaultRequestReadTimeout, 10*time.Second)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(12 * time.Second):
			t.Error("server did not shut down")
		}
	})

	client := &http.Client{Timeout: 2 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	requestStatus := func(method, path string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, baseURL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer checkClose(t, response.Body)
		var body statusResponse
		if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, body.Data.Status
	}
	expectStatus := func(method, path string, wantCode int, wantState string) {
		t.Helper()
		if code, state := requestStatus(method, path); code != wantCode || state != wantState {
			t.Fatalf("%s %s = %d %q, want %d %q", method, path, code, state, wantCode, wantState)
		}
	}
	expectStatus(http.MethodGet, healthPath, http.StatusOK, "ok")
	expectStatus(http.MethodGet, readyPath, http.StatusServiceUnavailable, "initializing")
	expectStatus(http.MethodGet, "/dav/alice/zotero/test.zip", http.StatusServiceUnavailable, "initializing")
	expectStatus(http.MethodPost, "/api/v1/auth/login", http.StatusServiceUnavailable, "initializing")
	close(startInitialization)
	deadline := time.Now().Add(10 * time.Second)
	for {
		code, state := requestStatus(http.MethodGet, readyPath)
		if code == http.StatusOK && state == "ok" {
			break
		}
		if code != http.StatusServiceUnavailable || state != "initializing" || time.Now().After(deadline) {
			t.Fatalf("application did not become ready: %d %q", code, state)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// An attachment added out of band disagrees with the store's usage count.
	const name = "unexpected.zip"
	if err := os.WriteFile(filepath.Join(dir, "alice", "zotero", name), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, baseURL+"/dav/alice/zotero/"+name, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("alice", davTestPassword)
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	checkClose(t, response.Body)
	if response.StatusCode < 400 {
		t.Fatalf("DELETE with inconsistent usage = %d, want failure", response.StatusCode)
	}
	expectStatus(http.MethodGet, readyPath, http.StatusServiceUnavailable, "recovery_required")
	expectStatus(http.MethodGet, healthPath, http.StatusOK, "ok")
}
