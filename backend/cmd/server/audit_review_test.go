package main

// Operational review of the audit pipeline added in 3a43865.
//
// Every authenticated WebDAV request now performs TWO SQLite round-trips on a
// pool limited to ONE connection (repository.Open calls SetMaxOpenConns(1)):
//   1. lookups.DAVHash  -- read the current bcrypt hash
//   2. RecordSync       -- insert the audit row
// Both share the same connection. The tests cover request throughput and retention.

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TestAuditPathThroughput measures how many authenticated DAV requests a single
// instance sustains when every one of them also writes an audit row.
func TestAuditPathThroughput(t *testing.T) {
	configureDAVTest(t, 256*mib, 256*mib)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(app.handler)
	t.Cleanup(server.Close)

	// Prime the credential cache so we measure the audit path, not bcrypt.
	prime, err := http.NewRequestWithContext(t.Context(), http.MethodOptions,
		server.URL+"/dav/alice/zotero/", nil)
	if err != nil {
		t.Fatal(err)
	}
	prime.SetBasicAuth("alice", davTestPassword)
	resp, err := server.Client().Do(prime)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	const total, workers = 400, 8
	start := time.Now()
	var wg sync.WaitGroup
	codes := make(chan int, total)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < total/workers; j++ {
				req, err := http.NewRequestWithContext(t.Context(), http.MethodOptions,
					server.URL+"/dav/alice/zotero/", nil)
				if err != nil {
					t.Error(err)
					return
				}
				req.SetBasicAuth("alice", davTestPassword)
				resp, err := server.Client().Do(req)
				if err != nil {
					t.Error(err)
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				codes <- resp.StatusCode
			}
		}()
	}
	wg.Wait()
	close(codes)
	elapsed := time.Since(start)

	bad := 0
	throttled := 0
	for code := range codes {
		switch code {
		case http.StatusOK:
		case http.StatusTooManyRequests:
			throttled++
		default:
			bad++
		}
	}
	rps := float64(total-throttled) / elapsed.Seconds()
	// The DAV limiter allows a 120-request burst at 30/s per client IP, so a
	// 400-request burst is EXPECTED to be partly throttled. Only failures other
	// than 429 would indicate a problem with the audit path.
	t.Logf("%d requests in %v: %d ok, %d throttled (429 by design), %d other failures; ~%.0f req/s admitted",
		total, elapsed.Round(time.Millisecond), total-throttled-bad, throttled, bad, rps)
	if bad > 0 {
		t.Errorf("%d requests failed for a reason other than the DAV rate limiter", bad)
	}
}

func TestAuditPrunesExpiredRowsOnStartup(t *testing.T) {
	dir := configureDAVTest(t, 20, 10)
	first, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "accounts.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO sync_logs(user_id, request_id, method, path, file_size, status_code, aborted, latency_ms, client_ip, created_at)
		SELECT id, 'expired', 'GET', '/dav/alice/', 0, 200, 0, 0, '127.0.0.1', datetime('now', '-31 days')
		FROM users WHERE username = 'alice'`); err != nil {
		t.Fatal(err)
	}

	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, app)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var rows int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sync_logs").Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if rows == 0 {
			return
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("startup retention did not remove the expired audit row")
		}
	}
}
