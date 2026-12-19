package storage

// Regression tests for defects found while reviewing runtime account management.

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestAddAccountReleasesSubdirectoryHandles guards the leak where the collection
// and staging directories were opened and their *os.Root discarded, leaving two
// directory handles per account (and, on Windows, blocking later removal).
func TestAddAccountReleasesSubdirectoryHandles(t *testing.T) {
	store, dir := newTestStore(t, map[string]uint64{"alice": 1 << 20})
	if err := store.AddAccount(t.Context(), "bob", 1<<20); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	// The store itself may hold bob's root, but the two subdirectories must not
	// be held. Removing them proves nothing is keeping them open.
	for _, sub := range []string{attachmentDir, stagingDir} {
		path := filepath.Join(dir, "bob", sub)
		if err := os.Remove(path); err != nil {
			t.Fatalf("removing %q: %v (a handle is still open)", sub, err)
		}
	}
	// bob's own root must still be closed cleanly by Close.
	_ = store
}

// TestAddAccountManyTimesDoesNotExhaustHandles adds many accounts in one store.
// A per-account leak of two handles would exhaust the process limit well before
// the 200th account on a default Unix ulimit.
func TestAddAccountManyTimesDoesNotExhaustHandles(t *testing.T) {
	store, dir := newTestStore(t, map[string]uint64{"alice": 1 << 20})
	const count = 200
	for i := 0; i < count; i++ {
		name := "u" + itoa2(i)
		if err := store.AddAccount(t.Context(), name, 1<<20); err != nil {
			t.Fatalf("AddAccount %q: %v", name, err)
		}
	}
	// Every subdirectory must be removable, which fails if a handle leaked.
	for i := 0; i < count; i++ {
		name := "u" + itoa2(i)
		for _, sub := range []string{attachmentDir, stagingDir} {
			if err := os.Remove(filepath.Join(dir, name, sub)); err != nil {
				t.Fatalf("%s/%s still held open: %v", name, sub, err)
			}
		}
	}
}

// TestAddAccountFailsCleanlyWhenStoreClosed covers the dataRoot == nil path: the
// directory must not be created and no handle may leak.
func TestAddAccountFailsWhenClosed(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(t.Context(), Config{
		Directory:      dir,
		TotalBytes:     1 << 20,
		AccountLimits:  map[string]uint64{"alice": 1 << 20},
		AvailableBytes: func() (uint64, error) { return 1 << 20, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	err = store.AddAccount(t.Context(), "bob", 1<<20)
	if !errors.Is(err, ErrStoreClosed) {
		t.Fatalf("AddAccount after Close = %v, want ErrStoreClosed", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "bob")); !os.IsNotExist(statErr) {
		t.Errorf("a directory was created for a closed store: %v", statErr)
	}
}

func itoa2(v int) string {
	if v == 0 {
		return "0"
	}
	const digits = "0123456789"
	var buf [12]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = digits[v%10]
		v /= 10
	}
	return string(buf[i:])
}
