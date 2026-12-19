package storage

// Reproduces the accounting drift described in the review.
//
// PurgeAccount subtracts the bytes it actually removed from s.committed, but the
// counter only ever held what the account was *believed* to store. When the disk
// holds more than the counter (the exact situation reconcileAccount exists to
// correct), the purge over-subtracts and the global total drifts below the true
// sum of every account. A later delete can then wrap uint64.

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestPurgeOverSubtractsWhenDiskExceedsCounter proves the drift is real.
func TestPurgeOverSubtractsWhenDiskExceedsCounter(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 4 << 20})
	if err := store.AddAccount(t.Context(), "bob", 4<<20); err != nil {
		t.Fatal(err)
	}
	putBytes(t, store, "alice", "A.zip", 100)
	putBytes(t, store, "bob", "B.zip", 900)

	// Simulate drift: alice's counter under-reports what the disk holds.
	store.mu.Lock()
	store.accounts["alice"].used = 10 // disk actually holds 100
	store.committed = 10 + 900
	before := store.committed
	store.mu.Unlock()

	released, err := store.PurgeAccount(t.Context(), "alice", nil)
	if err != nil {
		t.Fatalf("purge: %v", err)
	}

	store.mu.Lock()
	after := store.committed
	bobUsed := store.accounts["bob"].used
	store.mu.Unlock()

	t.Logf("released=%d  committed before=%d after=%d  bob holds %d", released, before, after, bobUsed)
	if after != bobUsed {
		t.Errorf("committed = %d but the only surviving account holds %d: "+
			"purge subtracted %d released bytes instead of the %d alice contributed",
			after, bobUsed, released, 10)
	}
}

// TestDeleteUnderflowsAfterPurgeDrift shows the consequence: the global counter
// can drop below a single account's usage, so that account's next delete wraps
// the unsigned value and refuses every upload.
func TestDeleteUnderflowsAfterPurgeDrift(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 4 << 20})
	if err := store.AddAccount(t.Context(), "bob", 4<<20); err != nil {
		t.Fatal(err)
	}
	putBytes(t, store, "alice", "A.zip", 100)
	putBytes(t, store, "bob", "B.zip", 900)

	// Drift large enough that the purge drives s.committed to zero while bob
	// still stores 900 bytes.
	store.mu.Lock()
	store.accounts["alice"].used = 1
	store.committed = 1
	store.mu.Unlock()

	if _, err := store.PurgeAccount(t.Context(), "alice", nil); err != nil {
		t.Fatalf("purge: %v", err)
	}
	store.mu.Lock()
	afterPurge := store.committed
	store.mu.Unlock()
	t.Logf("committed after purge = %d (bob still holds 900)", afterPurge)

	// Bob deletes. removeAttachment checks size > user.used, not s.committed.
	err := store.Delete(t.Context(), "bob", "B.zip")
	store.mu.Lock()
	final := store.committed
	recovery := store.recoveryRequired
	store.mu.Unlock()

	t.Logf("delete error=%v  committed=%d  recoveryRequired=%v", err, final, recovery)
	if final > 1<<40 {
		t.Fatalf("uint64 underflow: s.committed wrapped to %d; every future upload now fails", final)
	}
	if err == nil && final != 0 {
		t.Errorf("committed = %d after deleting the last attachment, want 0", final)
	}
}

// TestDeleteRefusesWhenGlobalCounterTooLow pins the invariant that should hold
// regardless of how the counter got there: a delete may never wrap it.
func TestDeleteRefusesWhenGlobalCounterTooLow(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 4 << 20})
	putBytes(t, store, "alice", "A.zip", 900)

	// Force the impossible state directly: account usage exceeds the global sum.
	store.mu.Lock()
	store.committed = 100 // less than the account's 900
	store.mu.Unlock()

	err := store.Delete(t.Context(), "alice", "A.zip")
	store.mu.Lock()
	final := store.committed
	store.mu.Unlock()

	t.Logf("delete of 900 bytes with committed=100: err=%v committed=%d", err, final)
	if final > 1<<40 {
		t.Fatalf("uint64 underflow: committed wrapped to %d", final)
	}
	if err != nil && !errors.Is(err, ErrRecoveryRequired) {
		t.Errorf("expected ErrRecoveryRequired for an inconsistent counter, got %v", err)
	}
}

func TestOverwriteRefusesDriftBeforeReplacingFile(t *testing.T) {
	store, dir := newTestStore(t, map[string]uint64{"alice": 1024})
	putBytes(t, store, "alice", "A.zip", 4)
	store.accounts["alice"].used = 1
	if _, err := store.Put(t.Context(), "alice", "A.zip", bytes.NewReader([]byte("changed")), 7); !errors.Is(err, ErrRecoveryRequired) {
		t.Fatalf("overwrite: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "alice", attachmentDir, "A.zip"))
	if err != nil || !bytes.Equal(body, make([]byte, 4)) {
		t.Fatalf("original changed: %x, %v", body, err)
	}
}

// putBytes uploads a zero-filled attachment of the given size.
func putBytes(t *testing.T, store *Store, owner, name string, size int) {
	t.Helper()
	if _, err := store.Put(t.Context(), owner, name, bytes.NewReader(make([]byte, size)), int64(size)); err != nil {
		t.Fatalf("put %s/%s (%d bytes): %v", owner, name, size, err)
	}
}
