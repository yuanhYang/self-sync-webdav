package main

// End-to-end verification of the configurable request read timeout (168fcea).
// These tests use the real serveOnListener path with a real listener so the
// net/http ReadTimeout, not a test double, decides the outcome.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// startServerWithTimeout boots the real server stack with a chosen read timeout
// and returns the base URL plus a shutdown function.
func startServerWithTimeout(t *testing.T, readTimeout time.Duration) string {
	t.Helper()
	configureDAVTest(t, 64*mib, 64*mib)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + listener.Addr().String()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- serveOnListener(ctx, listener, openApplication, readTimeout, 5*time.Second)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("server did not shut down")
		}
	})
	// Wait for readiness.
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(base + readyPath)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return base
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("server never became ready")
	return ""
}

// TestReadTimeoutReturns408ThenCloses proves the configured read timeout is
// actually applied: a stalled upload is cut off and the client gets 408.
func TestReadTimeoutReturns408ThenCloses(t *testing.T) {
	base := startServerWithTimeout(t, 400*time.Millisecond)
	addr := strings.TrimPrefix(base, "http://")

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Warm auth is not needed: ReadTimeout applies before auth completes.
	head := "PUT /dav/alice/zotero/AAAA1111.zip HTTP/1.1\r\n" +
		"Host: " + addr + "\r\n" +
		"Authorization: Basic YWxpY2U6dGVzdC1wYXNzd29yZA==\r\n" +
		"Content-Length: 8388608\r\n\r\n"
	if _, err := conn.Write([]byte(head)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(make([]byte, 512)); err != nil {
		t.Fatal(err)
	}
	// Stall. The server must cut us off near the deadline, not hang.
	start := time.Now()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 256)
	n, err := conn.Read(buf)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("read after stall: %v", err)
	}
	response := string(buf[:n])
	t.Logf("after %v the server replied: %q", elapsed.Round(time.Millisecond), firstLine(response))
	if !strings.HasPrefix(response, "HTTP/1.1 408") {
		t.Fatalf("expected 408, got %q", firstLine(response))
	}
	// It must fire near the configured budget, not much later.
	if elapsed > 3*time.Second {
		t.Errorf("timeout fired after %v, far beyond the 400ms budget", elapsed)
	}
}

// TestReadTimeoutScalesWithConfig pins that a larger configured value genuinely
// lengthens the window. A slow but steady upload must survive a short-lived
// stall when the budget is generous.
func TestReadTimeoutScalesWithConfig(t *testing.T) {
	base := startServerWithTimeout(t, 3*time.Second)
	addr := strings.TrimPrefix(base, "http://")

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	head := "PUT /dav/alice/zotero/BBBB2222.zip HTTP/1.1\r\n" +
		"Host: " + addr + "\r\n" +
		"Authorization: Basic YWxpY2U6dGVzdC1wYXNzd29yZA==\r\n" +
		"Content-Length: 8\r\n\r\n"
	if _, err := conn.Write([]byte(head)); err != nil {
		t.Fatal(err)
	}
	// Pause ~1s, well inside a 3s budget, then finish the body.
	time.Sleep(time.Second)
	if _, err := conn.Write([]byte("12345678")); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 256)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read final response: %v", err)
	}
	response := string(buf[:n])
	t.Logf("completed upload reply: %q", firstLine(response))
	if strings.HasPrefix(response, "HTTP/1.1 408") {
		t.Fatal("a 1s pause exhausted a 3s read budget")
	}
	if !strings.HasPrefix(response, "HTTP/1.1 201") && !strings.HasPrefix(response, "HTTP/1.1 401") {
		t.Fatalf("unexpected result: %q", firstLine(response))
	}
}

// TestRequestReadTimeoutValidation covers the parser, including the Caddy margin
// overflow guard.
func TestRequestReadTimeoutValidation(t *testing.T) {
	for _, tc := range []struct {
		value   string
		want    time.Duration
		wantErr bool
	}{
		{"", 10 * time.Minute, false},
		{"45m", 45 * time.Minute, false},
		{"1h30m", 90 * time.Minute, false},
		{"10m1m", 11 * time.Minute, false}, // what Caddy receives; Go must accept it too
		{"0s", 0, true},
		{"-5m", 0, true},
		{"600", 0, true},
		{"abc", 0, true},
		{"2562047h47m", 0, true},
	} {
		os.Setenv("REQUEST_READ_TIMEOUT", tc.value)
		got, err := requestReadTimeout()
		os.Unsetenv("REQUEST_READ_TIMEOUT")
		if tc.wantErr {
			if err == nil {
				t.Errorf("%q: expected an error", tc.value)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%q: got (%v, %v), want %v", tc.value, got, err, tc.want)
		}
	}
}

// TestReadTimeoutDoesNotAffectHealthCheck guards the trap where a very short
// read timeout breaks the container healthcheck path.
func TestReadTimeoutDoesNotAffectHealthCheck(t *testing.T) {
	base := startServerWithTimeout(t, 2*time.Second)
	client := &http.Client{Timeout: 3 * time.Second}
	for _, path := range []string{healthPath, readyPath} {
		resp, err := client.Get(base + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s = %d (%s)", path, resp.StatusCode, body)
		}
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimRight(s[:i], "\r")
	}
	return strings.TrimRight(s, "\r")
}

var _ = errors.Join
var _ = fmt.Sprint
var _ = filepath.Join
