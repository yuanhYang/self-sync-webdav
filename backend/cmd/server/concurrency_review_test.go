package main

// These tests probe the interaction between the DAV credential cache and the
// bcrypt concurrency semaphore. A correct password must never be answered with
// 429 just because several legitimate requests arrived at the same moment.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// hammer issues n concurrent authenticated OPTIONS requests and reports how
// many were accepted, throttled, or otherwise rejected.
func hammer(t *testing.T, server *httptest.Server, n int) (ok, throttled, other int) {
	t.Helper()
	start := make(chan struct{})
	results := make(chan int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, err := http.NewRequestWithContext(t.Context(), http.MethodOptions,
				server.URL+"/dav/alice/zotero/", nil)
			if err != nil {
				t.Error(err)
				results <- -1
				return
			}
			req.SetBasicAuth("alice", davTestPassword)
			<-start
			resp, err := server.Client().Do(req)
			if err != nil {
				t.Error(err)
				results <- -1
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			results <- resp.StatusCode
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	for status := range results {
		switch status {
		case http.StatusOK:
			ok++
		case http.StatusTooManyRequests:
			throttled++
		default:
			other++
		}
	}
	return ok, throttled, other
}

// TestDAVCorrectPasswordSurvivesColdCacheBurst reproduces what a desktop client
// does when it resumes syncing: several parallel requests arrive before the
// first bcrypt comparison has finished, so the verification cache is still cold.
func TestDAVCorrectPasswordSurvivesColdCacheBurst(t *testing.T) {
	configureDAVTest(t, 64*mib, 64*mib)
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

	const concurrent = 8
	ok, throttled, other := hammer(t, server, concurrent)
	if other > 0 {
		t.Fatalf("%d requests failed for a reason other than throttling", other)
	}
	if throttled > 0 {
		t.Errorf("%d of %d concurrent requests with the CORRECT password were rejected with 429 (accepted %d)",
			throttled, concurrent, ok)
	}
}

// TestDAVCredentialCacheServesWarmBurst checks the steady state: once the cache
// is populated, a burst must be answered without any bcrypt work.
func TestDAVCredentialCacheServesWarmBurst(t *testing.T) {
	configureDAVTest(t, 64*mib, 64*mib)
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

	if ok, throttled, other := hammer(t, server, 1); ok != 1 || throttled != 0 || other != 0 {
		t.Fatalf("priming request = ok %d, throttled %d, other %d", ok, throttled, other)
	}
	// The DAV limiter allows a 120-request burst.
	const burst = 100
	ok, throttled, other := hammer(t, server, burst)
	if other > 0 {
		t.Fatalf("%d warm requests failed unexpectedly", other)
	}
	if ok != burst {
		t.Errorf("warm burst accepted %d of %d (throttled %d)", ok, burst, throttled)
	}
}

// TestOverviewReservedBytesTracksInFlightUpload confirms the administrator
// dashboard accounts for a reservation while an upload is still streaming.
// Without it the 200 GB budget looks larger than it really is.
func TestOverviewReservedBytesTracksInFlightUpload(t *testing.T) {
	dir := configureDAVTest(t, 64*mib, 10*mib)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	finished := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(streamTestHeader) == "1" {
			defer close(finished)
		}
		app.handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	f := davUploadTest{t: t, ctx: t.Context(), dir: dir, server: server, finished: finished}
	const total = 10 * mib
	used := func() (uint64, uint64, uint64) {
		snapshot := app.store.Usage()
		return snapshot.UsedBytes, snapshot.ReservedBytes, snapshot.RemainingBudgetBytes
	}
	if usedBytes, reserved, remaining := used(); usedBytes != 0 || reserved != 0 || remaining != total {
		t.Fatalf("initial usage = used %d, reserved %d, remaining %d", usedBytes, reserved, remaining)
	}

	payload := make([]byte, 8*mib)
	finish := f.pauseUpload(payload, 3*mib, int64(len(payload)))

	usedBytes, reserved, remaining := used()
	if usedBytes != 0 {
		t.Errorf("in-flight upload already counted as committed usage: %d", usedBytes)
	}
	if reserved != uint64(len(payload)) {
		t.Errorf("reserved = %d, want the full declared %d", reserved, len(payload))
	}
	if remaining != total-uint64(len(payload)) {
		t.Errorf("remaining budget = %d, want %d", remaining, total-uint64(len(payload)))
	}

	finish(false)

	if usedBytes, reserved, remaining = used(); usedBytes != 0 || reserved != 0 || remaining != total {
		t.Errorf("after abort: used %d, reserved %d, remaining %d", usedBytes, reserved, remaining)
	}
}
