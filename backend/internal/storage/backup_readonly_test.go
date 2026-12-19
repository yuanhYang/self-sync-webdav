package storage

// A snapshot copies the data directory and must not write to it.
//
// openDirectory creates the directory it opens, which is what made an earlier
// version of copyAttachments materialise a missing zotero/ during the snapshot
// window. These tests pin that the backup is strictly read-only.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSnapshotDoesNotCreateMissingCollection is the direct regression.
func TestSnapshotDoesNotCreateMissingCollection(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(t.Context(), Config{
		Directory:      dir,
		TotalBytes:     1 << 30,
		AccountLimits:  map[string]uint64{"alice": 1 << 20, "bob": 1 << 20},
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

	// An account whose collection was removed, as an emptied account would be.
	aliceCollection := filepath.Join(dir, "alice", attachmentDir)
	if err := os.RemoveAll(aliceCollection); err != nil {
		t.Fatal(err)
	}
	// A second account that does have an attachment, so the copy path runs.
	if _, err := store.Put(t.Context(), "bob", "B.zip", strings.NewReader("payload"), 7); err != nil {
		t.Fatal(err)
	}

	snapshotDir := t.TempDir()
	result, err := store.Snapshot(t.Context(), BackupRequest{
		Destination:     snapshotDir,
		Vacuum:          func(_ context.Context, target string) error { return os.WriteFile(target, nil, 0o600) },
		CopyAttachments: true,
	})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if _, statErr := os.Stat(aliceCollection); !os.IsNotExist(statErr) {
		t.Fatalf("the snapshot created alice's collection: %v", statErr)
	}
	if result.AttachmentFiles != 1 {
		t.Errorf("copied %d files, want 1 (only bob has an attachment)", result.AttachmentFiles)
	}
	// Bob's attachment must have been copied.
	copied := filepath.Join(snapshotDir, "attachments", "bob", attachmentDir, "B.zip")
	if _, err := os.Stat(copied); err != nil {
		t.Errorf("bob's attachment is missing from the snapshot: %v", err)
	}
}

// TestSnapshotLeavesDataDirectoryUnchanged compares a full listing before and
// after, so any write during the window is caught, not just the known one.
func TestSnapshotLeavesDataDirectoryUnchanged(t *testing.T) {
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
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := store.Put(t.Context(), "alice", "A.zip", strings.NewReader("abc"), 3); err != nil {
		t.Fatal(err)
	}

	before := listTree(t, dir)
	if _, err := store.Snapshot(t.Context(), BackupRequest{
		Destination:     t.TempDir(),
		Vacuum:          func(_ context.Context, target string) error { return os.WriteFile(target, nil, 0o600) },
		CopyAttachments: true,
	}); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	after := listTree(t, dir)

	if len(before) != len(after) {
		t.Fatalf("the data directory gained or lost entries: %d -> %d\nbefore: %v\nafter: %v",
			len(before), len(after), before, after)
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			t.Errorf("entry disappeared: %s", path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			t.Errorf("entry appeared during the backup: %s", path)
		}
	}
}

// TestOpenExistingDirectoryRefusesMissing documents the helper's contract.
func TestOpenExistingDirectoryRefusesMissing(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if _, err := openExistingDirectory(root, "absent"); !os.IsNotExist(err) {
		t.Fatalf("openExistingDirectory(absent) = %v, want ErrNotExist", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "absent")); !os.IsNotExist(err) {
		t.Error("openExistingDirectory created the directory it was asked to open")
	}
	// An existing directory opens normally.
	if err := os.Mkdir(filepath.Join(dir, "present"), 0o700); err != nil {
		t.Fatal(err)
	}
	opened, err := openExistingDirectory(root, "present")
	if err != nil {
		t.Fatalf("openExistingDirectory(present) = %v", err)
	}
	if err := opened.Close(); err != nil {
		t.Error(err)
	}
	// A regular file is refused rather than treated as a directory.
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openExistingDirectory(root, "file.txt"); err == nil {
		t.Error("openExistingDirectory accepted a regular file")
	}
}

// listTree records every path under base, relative to it.
func listTree(t *testing.T, base string) map[string]bool {
	t.Helper()
	out := make(map[string]bool)
	err := filepath.Walk(base, func(path string, _ os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(base, path)
		if err != nil {
			return err
		}
		if rel != "." {
			out[rel] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
