package storage

// Tests for runtime account management: adding an account, changing a quota,
// and the periodic reconciliation sweep.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func newTestStore(t *testing.T, limits map[string]uint64) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := Open(t.Context(), Config{
		Directory:      dir,
		TotalBytes:     1 << 30,
		AccountLimits:  limits,
		AvailableBytes: func() (uint64, error) { return 1 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store, dir
}

func TestAddAccountCreatesDirectories(t *testing.T) {
	store, dir := newTestStore(t, map[string]uint64{"alice": 1 << 20})
	if err := store.AddAccount(t.Context(), "bob", 2<<20); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	// The collection and staging directories must already exist so the first
	// DAV request does not race with their creation.
	for _, sub := range []string{attachmentDir, stagingDir} {
		info, err := os.Stat(filepath.Join(dir, "bob", sub))
		if err != nil || !info.IsDir() {
			t.Errorf("bob/%s missing: %v", sub, err)
		}
	}
	used, err := store.UsedBytes("bob")
	if err != nil || used != 0 {
		t.Fatalf("new account usage = %d, %v", used, err)
	}

	snapshot := store.Usage()
	var found bool
	for _, account := range snapshot.Accounts {
		if account.Username == "bob" && account.QuotaBytes == 2<<20 {
			found = true
		}
	}
	if !found {
		t.Errorf("added account missing from usage snapshot: %+v", snapshot.Accounts)
	}
}

func TestAddAccountRejectsInvalidInput(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 1 << 20})
	for _, tc := range []struct {
		name  string
		owner string
		limit uint64
		want  error
	}{
		{"empty name", "", 1, ErrInvalidName},
		{"path traversal", "../evil", 1, ErrInvalidName},
		{"slash", "a/b", 1, ErrInvalidName},
		{"zero limit", "carol", 0, ErrInvalidQuota},
		{"existing", "alice", 1, ErrAccountExists},
	} {
		err := store.AddAccount(t.Context(), tc.owner, tc.limit)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: AddAccount = %v, want %v", tc.name, err, tc.want)
		}
	}
}

// TestAddAccountConcurrentSameName ensures only one caller wins.
func TestAddAccountConcurrentSameName(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 1 << 20})
	const workers = 8
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := store.AddAccount(t.Context(), "bob", 1<<20)
			switch {
			case err == nil:
				successes.Add(1)
			case errors.Is(err, ErrAccountExists):
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := successes.Load(); got != 1 {
		t.Fatalf("%d concurrent AddAccount calls succeeded, want exactly 1", got)
	}
}

// TestAddAccountDuringUpload keeps a transfer running on one account while a new
// account is registered, to confirm the two do not interfere.
func TestAddAccountDuringUpload(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 1 << 20})
	payload := strings.Repeat("x", 64<<10)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := store.Put(t.Context(), "alice", "A.zip", strings.NewReader(payload), int64(len(payload))); err != nil {
			t.Errorf("upload during AddAccount: %v", err)
		}
	}()
	if err := store.AddAccount(t.Context(), "bob", 1<<20); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	wg.Wait()
	if used, err := store.UsedBytes("alice"); err != nil || used != uint64(len(payload)) {
		t.Fatalf("alice usage = %d, %v", used, err)
	}
}

func TestUpdateQuotaAppliesAndPersists(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 1 << 20})
	if _, err := store.Put(t.Context(), "alice", "A.zip", strings.NewReader("12345"), 5); err != nil {
		t.Fatal(err)
	}

	var persisted atomic.Uint64
	err := store.UpdateQuota(t.Context(), "alice", 10<<20, func(context.Context) error {
		persisted.Add(1)
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateQuota: %v", err)
	}
	if persisted.Load() != 1 {
		t.Fatalf("persist called %d times, want 1", persisted.Load())
	}
	for _, account := range store.Usage().Accounts {
		if account.Username == "alice" && account.QuotaBytes != 10<<20 {
			t.Errorf("limit = %d, want %d", account.QuotaBytes, uint64(10<<20))
		}
	}
}

func TestUpdateQuotaRejectsBelowUsage(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 100})
	if _, err := store.Put(t.Context(), "alice", "A.zip", strings.NewReader("0123456789"), 10); err != nil {
		t.Fatal(err)
	}
	called := false
	err := store.UpdateQuota(t.Context(), "alice", 5, func(context.Context) error {
		called = true
		return nil
	})
	if !errors.Is(err, ErrQuotaBelowUsage) {
		t.Fatalf("UpdateQuota = %v, want ErrQuotaBelowUsage", err)
	}
	if called {
		t.Error("persist ran even though the quota was rejected")
	}
	// The limit must be unchanged.
	for _, account := range store.Usage().Accounts {
		if account.Username == "alice" && account.QuotaBytes != 100 {
			t.Errorf("limit changed to %d after a rejected update", account.QuotaBytes)
		}
	}
}

func TestUpdateQuotaPersistFailureLeavesLimit(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 1 << 20})
	boom := errors.New("database unavailable")
	err := store.UpdateQuota(t.Context(), "alice", 2<<20, func(context.Context) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("UpdateQuota = %v, want the persist error", err)
	}
	for _, account := range store.Usage().Accounts {
		if account.Username == "alice" && account.QuotaBytes != 1<<20 {
			t.Errorf("limit changed to %d despite a failed persist", account.QuotaBytes)
		}
	}
}

func TestUpdateQuotaUnknownAccount(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 1 << 20})
	if err := store.UpdateQuota(t.Context(), "ghost", 1, nil); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("UpdateQuota on unknown account = %v", err)
	}
}

// TestReconcileAllCorrectsDrift writes a file behind the store's back, as if it
// had been copied in externally, and checks the counters are corrected.
func TestReconcileAllCorrectsDrift(t *testing.T) {
	store, dir := newTestStore(t, map[string]uint64{"alice": 100 << 20})
	const planted = "planted-behind-the-store"
	if err := os.WriteFile(filepath.Join(dir, "alice", attachmentDir, "STRAY.zip"), []byte(planted), 0o600); err != nil {
		t.Fatal(err)
	}
	if used, _ := store.UsedBytes("alice"); used != 0 {
		t.Fatalf("precondition: usage = %d, want 0", used)
	}
	if err := store.ReconcileAll(t.Context()); err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	used, err := store.UsedBytes("alice")
	if err != nil || used != uint64(len(planted)) {
		t.Fatalf("after reconcile usage = %d, %v; want %d", used, err, len(planted))
	}
	if snapshot := store.Usage(); snapshot.UsedBytes != uint64(len(planted)) {
		t.Errorf("global committed = %d, want %d", snapshot.UsedBytes, len(planted))
	}
}

// TestReconcileAllHandlesShrink covers the unsigned-underflow path: the disk
// holds fewer bytes than the counters believed.
func TestReconcileAllHandlesShrink(t *testing.T) {
	store, dir := newTestStore(t, map[string]uint64{"alice": 100 << 20})
	payload := strings.Repeat("y", 32<<10)
	if _, err := store.Put(t.Context(), "alice", "A.zip", strings.NewReader(payload), int64(len(payload))); err != nil {
		t.Fatal(err)
	}
	if used, _ := store.UsedBytes("alice"); used != uint64(len(payload)) {
		t.Fatalf("precondition: usage = %d", used)
	}
	// Remove the file and its accounting, leaving the counter stale.
	if err := os.Remove(filepath.Join(dir, "alice", attachmentDir, "A.zip")); err != nil {
		t.Fatal(err)
	}
	if err := store.ReconcileAll(t.Context()); err != nil {
		t.Fatalf("ReconcileAll after removal: %v", err)
	}
	used, err := store.UsedBytes("alice")
	if err != nil || used != 0 {
		t.Fatalf("usage = %d, %v; want 0", used, err)
	}
	if snapshot := store.Usage(); snapshot.UsedBytes != 0 {
		t.Errorf("global committed = %d, want 0 (no underflow to a huge value)", snapshot.UsedBytes)
	}
}

// TestReconcileAllDoesNotRaiseQuota is the boundary the design settled on: above
// quota is reported, never silently absorbed by growing the limit.
func TestReconcileAllDoesNotRaiseQuota(t *testing.T) {
	store, dir := newTestStore(t, map[string]uint64{"alice": 10})
	const planted = "far more than ten bytes"
	if err := os.WriteFile(filepath.Join(dir, "alice", attachmentDir, "BIG.zip"), []byte(planted), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.ReconcileAll(t.Context()); err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	if used, _ := store.UsedBytes("alice"); used != uint64(len(planted)) {
		t.Errorf("usage = %d, want %d reported as-is", used, len(planted))
	}
	for _, account := range store.Usage().Accounts {
		if account.Username == "alice" && account.QuotaBytes != 10 {
			t.Errorf("quota silently raised to %d", account.QuotaBytes)
		}
	}
}

// TestReconcileAllClearsStaleStaging confirms the sweep removes leftovers. It is
// safe precisely because writeMu is held for the account during the sweep.
func TestReconcileAllClearsStaleStaging(t *testing.T) {
	store, dir := newTestStore(t, map[string]uint64{"alice": 1 << 20})
	staging := filepath.Join(dir, "alice", stagingDir)
	if err := os.WriteFile(filepath.Join(staging, temporaryPrefix+"stale"), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.ReconcileAll(t.Context()); err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("staging still holds %d entries", len(entries))
	}
}

// TestReconcileAllConcurrentWithUploads runs sweeps while uploads commit, to
// exercise the lock order under contention.
func TestReconcileAllConcurrentWithUploads(t *testing.T) {
	store, dir := newTestStore(t, map[string]uint64{"alice": 1 << 20, "bob": 1 << 20})
	payload := strings.Repeat("z", 4<<10)

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for _, owner := range []string{"alice", "bob"} {
		wg.Add(1)
		go func(owner string) {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				name := owner + "-" + string(rune('a'+i%20)) + ".zip"
				if _, err := store.Put(t.Context(), owner, name, strings.NewReader(payload), int64(len(payload))); err != nil {
					t.Errorf("%s upload: %v", owner, err)
					return
				}
			}
		}(owner)
	}
	for i := 0; i < 20; i++ {
		if err := store.ReconcileAll(t.Context()); err != nil {
			t.Errorf("concurrent ReconcileAll: %v", err)
			break
		}
	}
	close(stop)
	wg.Wait()

	// After settling, a final sweep must leave the counters consistent with the
	// files on disk. Verification re-reads the directories directly.
	if err := store.ReconcileAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"alice", "bob"} {
		used, err := store.UsedBytes(owner)
		if err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(filepath.Join(dir, owner, attachmentDir))
		if err != nil {
			t.Fatal(err)
		}
		entries, readErr := fs.ReadDir(root.FS(), ".")
		closeErr := root.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			t.Fatal(err)
		}
		var total uint64
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil {
				t.Fatal(err)
			}
			total += uint64(info.Size())
		}
		if used != total {
			t.Errorf("%s usage = %d, on-disk total = %d", owner, used, total)
		}
	}
}

func TestPurgeLeavesUnexpectedEntriesAndReportsPartialRemoval(t *testing.T) {
	store, config := fixture(t, 16, nil)
	putString(t, store, "alice", "one.zip", "123")
	dir := filepath.Join(config.Directory, "alice", attachmentDir, "unexpected")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	released, err := store.PurgeAccount(t.Context(), "alice", nil)
	if err == nil || released != 3 {
		t.Fatalf("purge removed %d bytes, error %v", released, err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
	assertUsage(t, store, "alice", 0)
}
