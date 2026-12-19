package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDataDirectoryLockProtectsStagedFiles(t *testing.T) {
	dir := configureDAVTest(t, 20, 10)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if app != nil {
			checkClose(t, app)
		}
	}()
	staged := filepath.Join(dir, "alice", ".staging", ".tmp-active-upload")
	if err := os.WriteFile(staged, []byte("partial upload"), 0600); err != nil {
		t.Fatal(err)
	}
	contender, err := openApplication(t.Context())
	if contender != nil {
		checkClose(t, contender)
		t.Fatal("a second application opened the same data directory")
	}
	if !errors.Is(err, errDataDirectoryLocked) {
		t.Fatalf("second startup = %v, want an exclusive lock error", err)
	}
	if _, err := os.Stat(staged); err != nil {
		t.Fatalf("second startup touched the staging file: %v", err)
	}
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
	app, err = openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restart did not remove the abandoned staging file: %v", err)
	}
}
