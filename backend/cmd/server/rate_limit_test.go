package main

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestAuthenticationRequestLimits(t *testing.T) {
	configureDAVTest(t, 20, 10)
	t.Setenv("TRUST_CADDY_PROXY", "false")
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	forwardedAddress := 0
	request := func(method, path, body, password string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), method, "https://app"+path, strings.NewReader(body))
		// A direct client cannot reset its bucket with a forwarded address.
		forwardedAddress++
		r.Header.Set("X-Real-IP", "2001:db8::"+strconv.FormatInt(int64(forwardedAddress), 16))
		if password != "" {
			r.SetBasicAuth("alice", password)
		}
		response := httptest.NewRecorder()
		app.handler.ServeHTTP(response, r)
		return response
	}
	assertThrottled := func(response *httptest.ResponseRecorder) {
		t.Helper()
		retry, err := strconv.Atoi(response.Header().Get("Retry-After"))
		if response.Code != http.StatusTooManyRequests || err != nil || retry < 1 {
			t.Fatalf("limited response = HTTP %d, Retry-After = %q", response.Code, response.Header().Get("Retry-After"))
		}
	}
	const login = "/api/v1/auth/login"
	for i := 0; i < 10; i++ {
		if response := request(http.MethodPost, login, "{", ""); response.Code != http.StatusBadRequest {
			t.Fatalf("login request %d returned %d, want 400", i+1, response.Code)
		}
	}
	assertThrottled(request(http.MethodPost, login, "{", ""))

	const dav = "/dav/alice/"
	if response := request(http.MethodOptions, dav, "", davTestPassword); response.Code != http.StatusOK {
		t.Fatalf("initial DAV check returned %d, want 200", response.Code)
	}
	var throttled *httptest.ResponseRecorder
	for i := 0; i < 24; i++ {
		response := request(http.MethodOptions, dav, "", "wrong-password")
		if response.Code != http.StatusUnauthorized {
			throttled = response
			break
		}
	}
	if throttled == nil {
		t.Fatal("DAV password checks were not rate limited")
	}
	assertThrottled(throttled)
	if response := request(http.MethodOptions, dav, "", davTestPassword); response.Code != http.StatusOK {
		t.Fatalf("cached DAV check returned %d during bcrypt throttling", response.Code)
	}

	for i := 0; i < 150; i++ {
		response := request(http.MethodOptions, dav, "", "")
		if response.Code != http.StatusUnauthorized {
			assertThrottled(response)
			return
		}
	}
	t.Fatal("unauthenticated DAV requests were not rate limited")
}
