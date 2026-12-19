package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"modernc.org/sqlite"
)

const (
	crashExitCode = 86
	oldAttachment = "original attachment"
	newAttachment = "the complete replacement attachment"
)

type exitOnRead struct{}

func (exitOnRead) Read([]byte) (int, error) {
	os.Exit(crashExitCode)
	return 0, io.EOF
}

// Runs in a disposable child process. os.Exit skips handler and application cleanup.
func TestDAVCrashWorker(t *testing.T) {
	args := flag.Args()
	if len(args) != 2 || args[0] != "dav-crash-worker" {
		t.Skip("subprocess for TestDAVCrashRecovery")
	}
	var replacing atomic.Bool
	if args[1] == "after-rename" {
		sqlite.RegisterConnectionHook(func(conn sqlite.ExecQuerierContext, _ string) error {
			conn.(sqlite.HookRegisterer).RegisterPreUpdateHook(func(change sqlite.SQLitePreUpdateData) {
				if replacing.Load() && change.TableName == "users" {
					os.Exit(crashExitCode)
				}
			})
			return nil
		})
	}
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, app)
	put := func(body io.Reader, length int) int {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/dav/alice/zotero/test.zip", body)
		req.ContentLength = int64(length)
		req.SetBasicAuth("alice", davTestPassword)
		w := httptest.NewRecorder()
		app.handler.ServeHTTP(w, req)
		return w.Code
	}
	if status := put(strings.NewReader(oldAttachment), len(oldAttachment)); status != http.StatusCreated {
		t.Fatalf("initial PUT returned %d", status)
	}
	var body io.Reader = strings.NewReader(newAttachment)
	if args[1] == "before-rename" {
		body = io.MultiReader(strings.NewReader(newAttachment[:len(newAttachment)/2]), exitOnRead{})
	}
	replacing.Store(true)
	t.Fatalf("overwrite returned %d without hitting the crash point", put(body, len(newAttachment)))
}

func TestDAVCrashRecovery(t *testing.T) {
	for _, phase := range []string{"before-rename", "after-rename"} {
		t.Run(phase, func(t *testing.T) {
			const budget = 128
			dir := configureDAVTest(t, budget, budget)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDAVCrashWorker$", "--", "dav-crash-worker", phase)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != crashExitCode {
				t.Fatalf("worker failed to hit %s: %v\n%s", phase, err, output)
			}

			f := davUploadTest{t: t, ctx: ctx, dir: dir}
			want := newAttachment
			if phase == "before-rename" {
				want = oldAttachment
				entries := f.stagingEntries()
				if len(entries) != 1 {
					t.Fatalf("expected one interrupted staging file, got %v", entries)
				}
				partial, err := os.ReadFile(filepath.Join(dir, "alice", ".staging", entries[0].Name()))
				if err != nil || string(partial) != newAttachment[:len(newAttachment)/2] {
					t.Fatalf("staged prefix = %q, error %v", partial, err)
				}
			}
			path := filepath.Join(dir, "alice", "zotero", "test.zip")
			if got, err := os.ReadFile(path); err != nil || string(got) != want {
				t.Fatalf("committed file before restart = %q, error %v", got, err)
			}
			db, err := sql.Open("sqlite", filepath.Join(dir, "accounts.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer checkClose(t, db)
			checkCache := func(want int) {
				t.Helper()
				var got int
				err := db.QueryRowContext(ctx, "SELECT used_bytes FROM users WHERE username='alice'").Scan(&got)
				if err != nil || got != want {
					t.Fatalf("cached bytes = %d, want %d, error %v", got, want, err)
				}
			}
			checkCache(len(oldAttachment))

			app, err := openApplication(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer checkClose(t, app)
			f.server = httptest.NewServer(app.handler)
			defer f.server.Close()
			got := f.request(http.MethodGet, "alice", nil, http.StatusOK)
			if sha256.Sum256(got) != sha256.Sum256([]byte(want)) {
				t.Fatal("recovered attachment has the wrong SHA-256")
			}
			if entries := f.stagingEntries(); len(entries) != 0 {
				t.Fatalf("restart left staging files: %v", entries)
			}
			checkCache(len(want))
			remaining := budget - len(want)
			usage := app.store.Usage()
			if usage.UsedBytes != uint64(len(want)) || usage.ReservedBytes != 0 || usage.RemainingBudgetBytes != uint64(remaining) {
				t.Fatalf("incorrect usage after restart: %+v", usage)
			}
			f.request(http.MethodPut, "alice2", bytes.NewReader(make([]byte, remaining+1)), http.StatusInsufficientStorage)
			f.request(http.MethodPut, "alice2", bytes.NewReader(make([]byte, remaining)), http.StatusCreated)
		})
	}
}
