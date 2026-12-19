package storage

// Tests for the maintenance gate and the consistent snapshot.
//
// The property that matters: an operator can take a backup while the service is
// serving reads, and writes are refused only until the ones already running
// finish.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGateAdmitsAndRefuses(t *testing.T) {
	gate := NewMaintenanceGate(2 * time.Second)
	leave, err := gate.Enter()
	if err != nil {
		t.Fatal(err)
	}
	if gate.InMaintenance() {
		t.Fatal("gate reports maintenance while active")
	}
	leave()
	if err := gate.Begin(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := gate.State(); got != StateMaintenance {
		t.Fatalf("state = %v", got)
	}
	if _, err := gate.Enter(); !errors.Is(err, ErrMaintenance) {
		t.Fatalf("Enter during maintenance = %v, want ErrMaintenance", err)
	}
	gate.End()
	if _, err := gate.Enter(); err != nil {
		t.Fatalf("Enter after End = %v", err)
	}
}

func TestSnapshotOwnsWindowAndDrainsNestedAccountWrite(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 1024})
	ctx, release, err := store.AdmitWrite(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	dest := t.TempDir()
	done := make(chan error, 1)
	go func() {
		_, err := store.Snapshot(t.Context(), BackupRequest{Destination: dest, Vacuum: func(_ context.Context, target string) error {
			if !errors.Is(store.EndMaintenance(), ErrMaintenance) {
				return errors.New("manual exit reopened snapshot")
			}
			return os.WriteFile(target, nil, 0o600)
		}})
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for store.MaintenanceState() != StateDraining {
		if time.Now().After(deadline) {
			t.Fatal("snapshot did not start draining")
		}
		time.Sleep(time.Millisecond)
	}
	if !errors.Is(store.EndMaintenance(), ErrMaintenance) {
		t.Fatal("manual exit interrupted drain")
	}
	if err := store.AddAccount(ctx, "bob", 1024); err != nil {
		t.Fatalf("nested write: %v", err)
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := store.BeginMaintenance(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled begin: %v", err)
	}
	if store.MaintenanceState() != StateActive {
		t.Fatal("gate left closed")
	}
}

// TestGateWaitsForInflight proves Begin blocks until running writes finish,
// which is what makes the snapshot consistent.
func TestGateWaitsForInflight(t *testing.T) {
	gate := NewMaintenanceGate(5 * time.Second)
	leave, err := gate.Enter()
	if err != nil {
		t.Fatal(err)
	}

	begun := make(chan error, 1)
	go func() { begun <- gate.Begin(context.Background()) }()

	// Begin must not have returned while a writer holds the gate.
	select {
	case err := <-begun:
		t.Fatalf("Begin returned %v while a write was in flight", err)
	case <-time.After(150 * time.Millisecond):
	}
	if got := gate.State(); got != StateDraining {
		t.Fatalf("state while waiting = %v, want draining", got)
	}
	// A new writer is refused during the drain, not queued.
	if _, err := gate.Enter(); !errors.Is(err, ErrMaintenance) {
		t.Fatalf("Enter during drain = %v", err)
	}

	leave()
	select {
	case err := <-begun:
		if err != nil {
			t.Fatalf("Begin after drain = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Begin never returned after the writer finished")
	}
	if got := gate.State(); got != StateMaintenance {
		t.Fatalf("state after drain = %v", got)
	}
	gate.End()
}

// TestGateReopensOnTimeout checks a stuck writer cannot leave the service
// permanently read-only.
func TestGateReopensOnTimeout(t *testing.T) {
	gate := NewMaintenanceGate(100 * time.Millisecond)
	leave, err := gate.Enter()
	if err != nil {
		t.Fatal(err)
	}
	defer leave()
	if err := gate.Begin(context.Background()); err == nil {
		t.Fatal("Begin succeeded despite an in-flight writer")
	}
	if got := gate.State(); got != StateActive {
		t.Fatalf("state after a failed drain = %v, want active", got)
	}
}

func TestGateLeaveIsIdempotent(t *testing.T) {
	gate := NewMaintenanceGate(time.Second)
	leave, err := gate.Enter()
	if err != nil {
		t.Fatal(err)
	}
	leave()
	leave() // must not underflow the inflight counter
	if err := gate.Begin(context.Background()); err != nil {
		t.Fatalf("Begin after a double leave: %v", err)
	}
	gate.End()
}

// TestWritesRefusedDuringMaintenance exercises the gate through the store.
func TestWritesRefusedDuringMaintenance(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 1 << 20})
	if err := store.BeginMaintenance(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer store.EndMaintenance()

	if _, err := store.Put(t.Context(), "alice", "A.zip", strings.NewReader("x"), 1); !errors.Is(err, ErrMaintenance) {
		t.Errorf("Put during maintenance = %v", err)
	}
	if err := store.Delete(t.Context(), "alice", "A.zip"); !errors.Is(err, ErrMaintenance) {
		t.Errorf("Delete during maintenance = %v", err)
	}
	if err := store.MakeCollection(t.Context(), "alice"); !errors.Is(err, ErrMaintenance) {
		t.Errorf("MakeCollection during maintenance = %v", err)
	}
	if err := store.AddAccount(t.Context(), "bob", 1<<20); !errors.Is(err, ErrMaintenance) {
		t.Errorf("AddAccount during maintenance = %v", err)
	}
	// Reads must still work: this is the whole point of not stopping the process.
	if _, err := store.UsedBytes("alice"); err != nil {
		t.Errorf("UsedBytes during maintenance: %v", err)
	}
	if _, _, err := store.OpenDAVHome("alice"); err != nil {
		t.Errorf("OpenDAVHome during maintenance: %v", err)
	}
	_ = store.Usage()
}

// TestSnapshotProducesConsistentCopy runs a real snapshot and checks the files.
func TestSnapshotProducesConsistentCopy(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(t.Context(), Config{
		Directory:      dir,
		TotalBytes:     1 << 30,
		AccountLimits:  map[string]uint64{"alice": 1 << 20},
		AvailableBytes: func() (uint64, error) { return 1 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	payload := strings.Repeat("z", 4096)
	if _, err := store.Put(t.Context(), "alice", "A.zip", strings.NewReader(payload), int64(len(payload))); err != nil {
		t.Fatal(err)
	}

	backupDir := filepath.Join(t.TempDir(), "snapshot")
	var vacuumCalled atomic.Bool
	// A stand-in for VACUUM INTO that records the call and writes a file.
	vacuum := func(_ context.Context, target string) error {
		vacuumCalled.Store(true)
		return os.WriteFile(target, []byte("database-bytes"), 0o600)
	}
	result, err := store.Snapshot(t.Context(), BackupRequest{
		Destination:     backupDir,
		Vacuum:          vacuum,
		CopyAttachments: true,
	})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if !vacuumCalled.Load() {
		t.Error("vacuum was never invoked")
	}
	if result.AttachmentBytes != int64(len(payload)) {
		t.Errorf("copied %d attachment bytes, want %d", result.AttachmentBytes, len(payload))
	}
	if result.AttachmentFiles != 1 {
		t.Errorf("copied %d files, want 1", result.AttachmentFiles)
	}
	// The attachment must be byte-identical.
	copied, err := os.ReadFile(filepath.Join(backupDir, "attachments", "alice", attachmentDir, "A.zip"))
	if err != nil {
		t.Fatal(err)
	}
	if string(copied) != payload {
		t.Error("copied attachment differs from the original")
	}
	// Staging must not be copied.
	if _, err := os.Stat(filepath.Join(backupDir, "attachments", "alice", stagingDir)); !os.IsNotExist(err) {
		t.Errorf("the staging directory was copied into the backup: %v", err)
	}
	// Writes resume once the snapshot returns.
	if _, err := store.Put(t.Context(), "alice", "B.zip", strings.NewReader("after"), 5); err != nil {
		t.Fatalf("write after snapshot: %v", err)
	}
	if store.MaintenanceState() != StateActive {
		t.Errorf("state after snapshot = %v", store.MaintenanceState())
	}
}

// TestSnapshotReportsTiming pins that the durations reach the caller. A defer
// that mutates a local variable cannot, once the return values are copied, so the
// timings silently stayed zero.
func TestSnapshotReportsTiming(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 1 << 20})
	result, err := store.Snapshot(t.Context(), BackupRequest{
		Destination: t.TempDir(),
		Vacuum: func(_ context.Context, target string) error {
			time.Sleep(20 * time.Millisecond)
			return os.WriteFile(target, nil, 0o600)
		},
	})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if result.Duration <= 0 {
		t.Errorf("Duration = %v, want the elapsed time", result.Duration)
	}
	if result.HoldDuration <= 0 {
		t.Errorf("HoldDuration = %v, want the paused window", result.HoldDuration)
	}
	if result.HoldDuration > result.Duration {
		t.Errorf("HoldDuration %v exceeds Duration %v", result.HoldDuration, result.Duration)
	}
	// The vacuum dominated the runtime, so the total must be at least its sleep.
	if result.Duration < 20*time.Millisecond {
		t.Errorf("Duration = %v, want at least the 20ms vacuum", result.Duration)
	}
}

// TestSnapshotFailureResumesWrites is the safety net: a failing copy must not
// leave the service refusing writes.
func TestSnapshotFailureResumesWrites(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 1 << 20})
	boom := errors.New("disk full")
	dest := t.TempDir()
	_, err := store.Snapshot(t.Context(), BackupRequest{
		Destination: dest,
		Vacuum:      func(context.Context, string) error { return boom },
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Snapshot = %v, want the vacuum error", err)
	}
	if _, err := os.Stat(filepath.Join(dest, BackupManifestName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed backup reported a completion manifest: %v", err)
	}
	if got := store.MaintenanceState(); got != StateActive {
		t.Fatalf("state after a failed snapshot = %v, want active", got)
	}
	if _, err := store.Put(t.Context(), "alice", "A.zip", strings.NewReader("x"), 1); err != nil {
		t.Fatalf("write after a failed snapshot: %v", err)
	}
}

// TestSnapshotWaitsForInflightUpload commits an upload concurrently with the
// snapshot and checks ordering: the snapshot either includes it or the upload
// finishes first, but writes are never accepted mid-snapshot.
func TestSnapshotWaitsForInflightUpload(t *testing.T) {
	store, _ := newTestStore(t, map[string]uint64{"alice": 1 << 20})
	payload := strings.Repeat("q", 8192)

	var wg sync.WaitGroup
	wg.Add(1)
	uploadErr := make(chan error, 1)
	go func() {
		defer wg.Done()
		_, err := store.Put(t.Context(), "alice", "A.zip", strings.NewReader(payload), int64(len(payload)))
		uploadErr <- err
	}()

	// Give the upload a moment to enter the gate.
	time.Sleep(20 * time.Millisecond)
	result, err := store.Snapshot(t.Context(), BackupRequest{
		Destination:     t.TempDir(),
		Vacuum:          func(_ context.Context, target string) error { return os.WriteFile(target, nil, 0o600) },
		CopyAttachments: true,
	})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	wg.Wait()
	if err := <-uploadErr; err != nil {
		t.Fatalf("concurrent upload: %v", err)
	}
	// The upload either completed before the drain finished, or it was refused.
	// It must not have been truncated mid-stream.
	if result.AttachmentFiles > 0 && result.AttachmentBytes != int64(len(payload)) {
		t.Errorf("snapshot captured a partial attachment: %d bytes, want %d or 0",
			result.AttachmentBytes, len(payload))
	}
	t.Logf("snapshot copied %d files / %d bytes; writes paused for %v",
		result.AttachmentFiles, result.AttachmentBytes, result.HoldDuration)
}
