package storage

// Verifies that the write lock no longer serialises an entire account.
//
// Before this change a 512 KiB upload held an account-wide exclusive mutex for
// its whole duration, so an unrelated 4-byte write waited hundreds of
// milliseconds. These tests pin the new behaviour so a regression is caught.

import (
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// slowReader yields a fixed total in chunks, pausing between them so a test can
// observe a transfer that is still running.
type slowReader struct {
	total, chunk int
	pause        time.Duration
}

func (s *slowReader) Read(p []byte) (int, error) {
	if s.total <= 0 {
		return 0, io.EOF
	}
	n := s.chunk
	if n > s.total {
		n = s.total
	}
	if n > len(p) {
		n = len(p)
	}
	s.total -= n
	time.Sleep(s.pause)
	for i := 0; i < n; i++ {
		p[i] = 'x'
	}
	return n, nil
}

// TestDifferentTargetsUploadConcurrently is the regression test for the
// account-wide lock: a slow upload of one attachment must not delay another.
func TestDifferentTargetsUploadConcurrently(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 100 << 20})

	slow := &slowReader{total: 512 << 10, chunk: 32 << 10, pause: 20 * time.Millisecond}
	slowDone := make(chan error, 1)
	go func() {
		_, err := store.Put(t.Context(), "alice", "A.zip", slow, 512<<10)
		slowDone <- err
	}()
	// Let the slow upload enter its write section.
	time.Sleep(60 * time.Millisecond)

	start := time.Now()
	if _, err := store.Put(t.Context(), "alice", "B.zip", strings.NewReader("tiny"), 4); err != nil {
		t.Fatalf("second upload: %v", err)
	}
	elapsed := time.Since(start)
	t.Logf("B.zip completed in %v while A.zip streamed", elapsed)
	if elapsed > 100*time.Millisecond {
		t.Fatalf("a second target waited %v for an unrelated upload", elapsed)
	}
	if err := <-slowDone; err != nil {
		t.Fatalf("slow upload: %v", err)
	}
}

// TestSameTargetSerializes proves the per-target lock still prevents two writers
// of one name from interleaving.
func TestSameTargetSerializes(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 100 << 20})

	var (
		mu       sync.Mutex
		order    []string
		wg       sync.WaitGroup
		payloadA = &slowReader{total: 256 << 10, chunk: 16 << 10, pause: 10 * time.Millisecond}
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := store.Put(t.Context(), "alice", "same.zip", payloadA, 256<<10); err != nil {
			t.Errorf("writer A: %v", err)
		}
		mu.Lock()
		order = append(order, "A")
		mu.Unlock()
	}()
	time.Sleep(30 * time.Millisecond)
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := store.Put(t.Context(), "alice", "same.zip", strings.NewReader("bbb"), 3); err != nil {
			t.Errorf("writer B: %v", err)
		}
		mu.Lock()
		order = append(order, "B")
		mu.Unlock()
	}()
	wg.Wait()

	// The final content must be one complete version, never a mix.
	file, err := store.OpenAttachment("alice", "same.zip")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(file)
	closeErr := file.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := closeErr; err != nil {
		t.Fatal(err)
	}
	if len(data) != 3 && len(data) != 256<<10 {
		t.Fatalf("final attachment is %d bytes, want one complete version", len(data))
	}
	t.Logf("completion order %v, final size %d", order, len(data))
}

// TestTargetLockTableDoesNotGrow checks the per-name table is cleaned up, so a
// long-running instance with many attachments does not accumulate entries.
func TestTargetLockTableDoesNotGrow(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 100 << 20})
	for i := 0; i < 50; i++ {
		name := "F" + itoa3(i) + ".zip"
		if _, err := store.Put(t.Context(), "alice", name, strings.NewReader("x"), 1); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	user, ok := store.account("alice")
	if !ok {
		t.Fatal("alice missing")
	}
	user.targetsMu.Lock()
	size := len(user.targets)
	user.targetsMu.Unlock()
	if size != 0 {
		t.Fatalf("the target lock table retains %d entries after all writers left", size)
	}
}

// TestReconcileWaitsForAllWriters confirms a sweep still excludes every writer,
// which is what makes clearing staging during it safe.
func TestReconcileWaitsForAllWriters(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 10 << 20})

	slow := &slowReader{total: 128 << 10, chunk: 16 << 10, pause: 15 * time.Millisecond}
	done := make(chan error, 1)
	go func() {
		_, err := store.Put(t.Context(), "alice", "A.zip", slow, 128<<10)
		done <- err
	}()
	time.Sleep(30 * time.Millisecond)

	// The sweep must not run while the upload is inside its write section.
	if err := store.ReconcileAll(t.Context()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("upload: %v", err)
	}
	// After both, the counters must match the files on disk.
	used, err := store.UsedBytes("alice")
	if err != nil {
		t.Fatal(err)
	}
	if used != 128<<10 {
		t.Errorf("usage = %d after reconcile following an upload, want %d", used, 128<<10)
	}
}

func itoa3(v int) string {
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
