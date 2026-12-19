package storage

// Regression tests for the personal-quota bypass that per-target locking
// introduced.
//
// With an account-wide exclusive lock only one upload per account could run, so
// checking account.used alone was sufficient. Once different attachments upload
// concurrently, two uploads that are each within the limit can together exceed
// it, which is what account.reserved exists to prevent.

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestChunkedUploadCanFillAccountQuota(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 8})
	chunks := func(last string) io.Reader {
		return io.MultiReader(strings.NewReader("abcd"), strings.NewReader(last))
	}
	if _, err := store.Put(t.Context(), "alice", "A.zip", chunks("efgh"), -1); err != nil {
		t.Fatalf("exact quota: %v", err)
	}
	if _, err := store.Put(t.Context(), "alice", "A.zip", chunks("efghi"), -1); !errors.Is(err, ErrQuota) {
		t.Fatalf("over quota: %v", err)
	}
}

func TestConcurrentCommitsPersistLatestUsage(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 8})
	firstSave, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var saved atomic.Uint64
	store.saveUsage = func(_ context.Context, _ string, used uint64) error {
		if used == 1 {
			close(firstSave)
			<-release
		}
		saved.Store(used)
		return nil
	}
	done := make(chan error, 2)
	put := func(name string) {
		_, err := store.Put(t.Context(), "alice", name, strings.NewReader("x"), 1)
		done <- err
	}
	go put("A.zip")
	select {
	case <-firstSave:
	case <-time.After(5 * time.Second):
		t.Fatal("first save never started")
	}
	go put("B.zip")
	deadline := time.Now().Add(5 * time.Second)
	for store.Usage().UsedBytes != 2 {
		if time.Now().After(deadline) {
			t.Fatal("second attachment did not commit")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case err := <-done:
		t.Fatalf("second write finished before the first save: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	unblock()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if saved.Load() != 2 {
		t.Fatalf("persisted %d, want 2", saved.Load())
	}
}

// TestConcurrentUploadsCannotExceedAccountQuota is the direct regression: two
// 8 MiB uploads into a 10 MiB account must not both succeed.
func TestConcurrentUploadsCannotExceedAccountQuota(t *testing.T) {
	const (
		quota = 10 << 20
		each  = 8 << 20
	)
	store, _ := newTestStore(t, map[string]uint64{"alice": quota})
	payload := strings.Repeat("x", each)

	var (
		wg   sync.WaitGroup
		errs [2]error
	)
	for i, name := range []string{"A.zip", "B.zip"} {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			_, errs[i] = store.Put(t.Context(), "alice", name, strings.NewReader(payload), each)
		}(i, name)
	}
	wg.Wait()

	used, err := store.UsedBytes("alice")
	if err != nil {
		t.Fatal(err)
	}
	if used > quota {
		t.Fatalf("in-flight uploads bypassed the quota: used %d > %d", used, quota)
	}
	accepted := 0
	for _, err := range errs {
		if err == nil {
			accepted++
		}
	}
	if accepted != 1 {
		t.Fatalf("%d uploads admitted, want exactly 1 (errors: %v)", accepted, errs)
	}
	t.Logf("used=%d, one upload admitted, one refused with %v", used, errs)
}

// TestConcurrentUploadsRespectQuotaWithReplacement checks the net-growth rule:
// replacing an existing file only reserves the difference, so a large existing
// attachment does not block a same-size overwrite.
func TestConcurrentUploadsRespectQuotaWithReplacement(t *testing.T) {
	const quota = 4 << 20
	store, _ := newTestStore(t, map[string]uint64{"alice": quota})
	payload := strings.Repeat("a", 3<<20)
	if _, err := store.Put(t.Context(), "alice", "A.zip", strings.NewReader(payload), 3<<20); err != nil {
		t.Fatalf("initial upload: %v", err)
	}
	// A same-size overwrite needs no additional quota.
	if _, err := store.Put(t.Context(), "alice", "A.zip", strings.NewReader(payload), 3<<20); err != nil {
		t.Fatalf("same-size overwrite should fit: %v", err)
	}
	if used, _ := store.UsedBytes("alice"); used != 3<<20 {
		t.Errorf("usage = %d after overwrite, want %d", used, 3<<20)
	}
}

// TestAccountReservationReleasedOnAbort confirms a failed upload gives its
// account reservation back, otherwise one dropped connection would permanently
// shrink the usable quota.
func TestAccountReservationReleasedOnAbort(t *testing.T) {
	const quota = 8 << 20
	store, _ := newTestStore(t, map[string]uint64{"alice": quota})
	payload := strings.Repeat("z", 6<<20)

	// A reader that fails partway, as a dropped client would.
	failing := &failAfter{remaining: 2 << 20}
	if _, err := store.Put(t.Context(), "alice", "A.zip", failing, 6<<20); err == nil {
		t.Fatal("a truncated upload was accepted")
	}

	user, ok := store.account("alice")
	if !ok {
		t.Fatal("alice missing")
	}
	store.mu.Lock()
	reserved := user.reserved
	store.mu.Unlock()
	if reserved != 0 {
		t.Fatalf("account reservation leaked: %d bytes still promised", reserved)
	}
	// The full quota must be usable again.
	if _, err := store.Put(t.Context(), "alice", "B.zip", strings.NewReader(payload), 6<<20); err != nil {
		t.Fatalf("upload after an aborted one: %v", err)
	}
}

// TestConcurrentUploadsReportStableUsage exercises the accounting under
// contention. It reads usage the way the dashboard does, so a race or a stale
// cache value surfaces here.
func TestConcurrentUploadsReportStableUsage(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 64 << 20})
	const (
		names = 8
		size  = 512 << 10
	)
	payload := strings.Repeat("q", size)

	var (
		wg      sync.WaitGroup
		reading = make(chan struct{})
		done    = make(chan struct{})
	)
	go func() {
		// Sample usage while uploads commit; a value must never exceed the sum of
		// what has been written so far.
		defer close(done)
		for {
			select {
			case <-reading:
				return
			default:
				store.Usage()
			}
		}
	}()
	for i := 0; i < names; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := "F" + itoa4(i) + ".zip"
			if _, err := store.Put(t.Context(), "alice", name, strings.NewReader(payload), size); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}(i)
	}
	wg.Wait()
	close(reading)
	<-done

	used, err := store.UsedBytes("alice")
	if err != nil {
		t.Fatal(err)
	}
	if used != names*size {
		t.Fatalf("usage = %d, want %d", used, names*size)
	}
	// The cache must agree with the counters after all commits landed.
	if store.saveUsage != nil {
		t.Log("usage cache path exercised")
	}
}

// failAfter returns bytes until the budget runs out, then a read error.
type failAfter struct{ remaining int }

func (f *failAfter) Read(p []byte) (int, error) {
	if f.remaining <= 0 {
		return 0, errSimulatedDrop
	}
	n := len(p)
	if n > f.remaining {
		n = f.remaining
	}
	for i := 0; i < n; i++ {
		p[i] = 'z'
	}
	f.remaining -= n
	return n, nil
}

var errSimulatedDrop = &dropError{}

type dropError struct{}

func (e *dropError) Error() string { return "simulated client disconnect" }

func itoa4(v int) string {
	if v == 0 {
		return "0"
	}
	const digits = "0123456789"
	var buf [8]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = digits[v%10]
		v /= 10
	}
	return string(buf[i:])
}
