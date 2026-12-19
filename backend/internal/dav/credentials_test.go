package dav

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/bcrypt"

	"self-sync-webdav/backend/internal/httpguard"
)

func TestVerificationCacheSkipsPasswordWork(t *testing.T) {
	const password = "test-password"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	key := &[sha256.Size]byte{1}
	g := httpguard.New(false)
	ip := netip.MustParseAddr("192.0.2.1")
	var cache verifiedPassword
	if valid, retry, err := cache.verify(t.Context(), key, g, ip, string(hash), password); !valid || retry != 0 || err != nil {
		t.Fatalf("initial verification = %t, retry %v, error %v", valid, retry, err)
	}
	for g.DAVPassword.RetryAfter(ip) == 0 {
	}
	if valid, retry, err := cache.verify(t.Context(), key, g, ip, string(hash), password); !valid || retry != 0 || err != nil {
		t.Fatalf("cached verification = %t, retry %v, error %v", valid, retry, err)
	}
	if valid, retry, err := cache.verify(t.Context(), key, g, ip, string(hash), "different"); valid || retry <= 0 || err != nil {
		t.Fatalf("mismatched verification = %t, retry %v, error %v", valid, retry, err)
	}
	if valid, retry, err := cache.verify(t.Context(), key, g, ip, "rotated-hash", password); valid || retry <= 0 || err != nil {
		t.Fatalf("rotated verification = %t, retry %v, error %v", valid, retry, err)
	}
}

func TestVerificationCacheExpires(t *testing.T) {
	tag := [sha256.Size]byte{1}
	now := time.Now()
	cache := verifiedPassword{tag: tag, expires: now.Add(verificationTTL)}
	if !cache.matches(tag, now.Add(verificationTTL-time.Nanosecond)) {
		t.Fatal("cached result expired early")
	}
	if cache.matches(tag, now.Add(verificationTTL)) {
		t.Fatal("cached result was accepted after its deadline")
	}
}

func TestCancelDuringMergedPasswordCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Hold one shared verification open so both requests take the wait path.
		key := &[sha256.Size]byte{1}
		tag := credentialTag(key, "hash", "password")
		check := &passwordCheck{done: make(chan struct{})}
		cache := verifiedPassword{inFlight: map[[sha256.Size]byte]*passwordCheck{tag: check}}
		guard := httpguard.New(false)
		ip := netip.MustParseAddr("192.0.2.1")
		type result struct {
			valid bool
			retry time.Duration
			err   error
		}
		wait := func(ctx context.Context) <-chan result {
			done := make(chan result, 1)
			go func() {
				valid, retry, err := cache.verify(ctx, key, guard, ip, "hash", "password")
				done <- result{valid, retry, err}
			}()
			return done
		}
		ctx, cancel := context.WithCancel(t.Context())
		canceled := wait(ctx)
		survivor := wait(t.Context())
		synctest.Wait()
		if len(canceled) != 0 || len(survivor) != 0 {
			t.Error("a waiter returned before cancellation or verification")
		}
		cancel()
		synctest.Wait()
		select {
		case got := <-canceled:
			if got.valid || got.retry != 0 || !errors.Is(got.err, context.Canceled) {
				t.Errorf("canceled waiter returned %+v", got)
			}
		default:
			t.Error("canceled waiter still waiting for verification")
		}
		if len(survivor) != 0 || cache.inFlight[tag] != check {
			t.Error("canceling one waiter disturbed the shared check")
		}
		check.valid = true
		close(check.done)
		if got := <-survivor; !got.valid || got.retry != 0 || got.err != nil {
			t.Errorf("remaining waiter returned %+v", got)
		}
	})
}

func TestDAVPasswordCapacityReturnsServiceUnavailable(t *testing.T) {
	g := httpguard.New(false)
	for g.TryStartPasswordCheck() {
		defer g.FinishPasswordCheck()
	}
	handler := New(nil, 1, func(context.Context, string) (string, error) {
		return "unreached-hash", nil
	}, g, nil)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodOptions, "/dav/alice/zotero/", nil)
	request.SetBasicAuth("alice", "test-password")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable || response.Header().Get("Retry-After") != "1" {
		t.Fatalf("busy verifier responded with %d, Retry-After %q", response.Code, response.Header().Get("Retry-After"))
	}
}

func TestInterruptedAuthenticationReturnsTimeout(t *testing.T) {
	for _, cause := range []error{context.DeadlineExceeded, context.Canceled} {
		lookup := func(context.Context, string) (string, error) { return "", cause }
		h := New(nil, 16, lookup, nil, nil)
		req := httptest.NewRequest("OPTIONS", "/dav/alice/", nil)
		req.SetBasicAuth("alice", "test")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusRequestTimeout {
			t.Errorf("%v: status %d", cause, w.Code)
		}
	}
}
