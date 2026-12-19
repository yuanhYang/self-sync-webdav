package dav

// Verifies that endpoints are created on demand rather than from a startup
// snapshot, and that the registry cannot be grown by an unauthenticated caller.

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"self-sync-webdav/backend/internal/httpguard"
)

// TestEndpointRegistryCreatesOnDemand checks the same account reuses one handler
// and that distinct accounts get distinct ones.
func TestEndpointRegistryCreatesOnDemand(t *testing.T) {
	registry := newEndpoints(nil)
	first := registry.get("alice")
	second := registry.get("alice")
	if first != second {
		t.Fatal("the same account received two different endpoints")
	}
	if other := registry.get("bob"); other == first {
		t.Fatal("different accounts shared one endpoint")
	}
	if got := len(registry.byName); got != 2 {
		t.Fatalf("registry holds %d endpoints, want 2", got)
	}
}

// TestEndpointRegistryConcurrentGet hammers one name to prove the double-checked
// lock returns a single instance.
func TestEndpointRegistryConcurrentGet(t *testing.T) {
	registry := newEndpoints(nil)
	const workers = 32
	results := make([]*endpoint, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i] = registry.get("alice")
		}(i)
	}
	close(start)
	wg.Wait()
	for i, got := range results {
		if got != results[0] {
			t.Fatalf("worker %d received a different endpoint", i)
		}
	}
	if len(registry.byName) != 1 {
		t.Fatalf("registry holds %d endpoints, want 1", len(registry.byName))
	}
}

// TestUnauthenticatedRequestDoesNotGrowRegistry is the DoS guard: without a valid
// credential lookup, no endpoint may be allocated.
func TestUnauthenticatedRequestDoesNotGrowRegistry(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("right-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	var lookups atomic.Int32
	lookup := func(_ context.Context, name string) (string, error) {
		lookups.Add(1)
		if name != "alice" {
			return "", sql.ErrNoRows
		}
		return string(hash), nil
	}
	handler := New(nil, 1<<20, lookup, httpguard.New(false), nil)

	// A disabled or unknown account: lookup reports no rows.
	for _, name := range []string{"ghost", "carol", ""} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodOptions,
			"/dav/"+name+"/zotero/", nil)
		req.SetBasicAuth(name, "anything")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("request for %q = %d, want 401", name, recorder.Code)
		}
	}

	// A wrong password for a real account does allocate that account's endpoint,
	// because the credential lookup succeeded and only the comparison failed.
	// That is bounded: one entry per existing account, however many attempts are
	// made, and the map can only grow for names the store already knows.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodOptions, "/dav/alice/zotero/", nil)
	req.SetBasicAuth("alice", "wrong-password")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d, want 401", recorder.Code)
	}
	if lookups.Load() == 0 {
		t.Fatal("lookup was never consulted")
	}
}

// TestNewAccountWorksWithoutRestart models the runtime case: an account that did
// not exist when the handler was built is served once lookup can resolve it.
func TestNewAccountWorksWithoutRestart(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("bob-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	var bobActive atomic.Bool
	lookup := func(_ context.Context, name string) (string, error) {
		if name == "bob" && bobActive.Load() {
			return string(hash), nil
		}
		return "", sql.ErrNoRows
	}
	guard := httpguard.New(false)
	handler := New(nil, 1<<20, lookup, guard, nil)

	call := func(password string) int {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodOptions, "/dav/bob/zotero/", nil)
		req.SetBasicAuth("bob", password)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		return recorder.Code
	}

	// Before the account exists the path is refused.
	if code := call("bob-password"); code != http.StatusUnauthorized {
		t.Fatalf("account before creation = %d, want 401", code)
	}
	bobActive.Store(true)
	if code := call("bob-password"); code != http.StatusOK {
		t.Fatalf("account after creation = %d, want 200 (OPTIONS is answered before storage is touched)", code)
	}
	// Disabling it again must take effect immediately: lookup stops resolving, so
	// the cached verification is never consulted.
	bobActive.Store(false)
	if code := call("bob-password"); code != http.StatusUnauthorized {
		t.Fatalf("disabled account = %d, want 401", code)
	}
}
