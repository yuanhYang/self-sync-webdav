package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	mib              = 1 << 20
	streamTestHeader = "X-Test-Streaming-Upload"
)

type davUploadTest struct {
	t        *testing.T
	ctx      context.Context
	dir      string
	server   *httptest.Server
	finished chan struct{}
}

func newDAVUploadTest(t *testing.T) davUploadTest {
	t.Helper()
	dir := configureDAVTest(t, 16*mib, 10*mib)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	finished := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(streamTestHeader) == "1" {
			defer close(finished)
		}
		app.handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	return davUploadTest{t: t, ctx: ctx, dir: dir, server: server, finished: finished}
}

func (f davUploadTest) request(method, owner string, body io.Reader, want int) []byte {
	f.t.Helper()
	req, err := http.NewRequestWithContext(f.ctx, method, f.server.URL+"/dav/"+owner+"/zotero/test.zip", body)
	if err != nil {
		f.t.Fatal(err)
	}
	req.SetBasicAuth(owner, davTestPassword)
	resp, err := f.server.Client().Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer checkClose(f.t, resp.Body)
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		f.t.Fatal(err)
	}
	if resp.StatusCode != want {
		f.t.Fatalf("%s %s = %d, want %d (%s)", method, owner, resp.StatusCode, want, data)
	}
	return data
}

// pauseUpload returns after Alice's initial body bytes have reached the staging file.
// Calling the returned function either sends the remainder or disconnects the client.
func (f davUploadTest) pauseUpload(payload []byte, staged int, declared int64) func(commit bool) {
	f.t.Helper()
	ctx, cancel := context.WithCancel(f.ctx)
	reader, writer := io.Pipe()
	f.t.Cleanup(func() {
		cancel()
		checkClose(f.t, writer)
	})
	body := struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(payload[:staged]), reader), reader}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, f.server.URL+"/dav/alice/zotero/test.zip", body)
	if err != nil {
		f.t.Fatal(err)
	}
	req.ContentLength = declared
	req.Header.Set(streamTestHeader, "1")
	req.SetBasicAuth("alice", davTestPassword)
	type outcome struct {
		status int
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		resp, err := f.server.Client().Do(req)
		if err != nil {
			done <- outcome{err: err}
			return
		}
		_, err = io.Copy(io.Discard, resp.Body)
		done <- outcome{status: resp.StatusCode, err: errors.Join(err, resp.Body.Close())}
	}()
	f.waitForStagedBytes(int64(staged))

	return func(commit bool) {
		f.t.Helper()
		if commit {
			if staged < len(payload) {
				if _, err := writer.Write(payload[staged:]); err != nil {
					f.t.Fatal(err)
				}
			}
			checkClose(f.t, writer)
		} else {
			cancel()
			// Unblock the transport's body writer without sending a successful EOF.
			if err := writer.CloseWithError(context.Canceled); err != nil {
				f.t.Fatal(err)
			}
		}
		select {
		case result := <-done:
			if commit && (result.err != nil || result.status != http.StatusCreated) {
				f.t.Fatalf("completed upload = HTTP %d, %v; want HTTP 201", result.status, result.err)
			}
			if !commit && !errors.Is(result.err, context.Canceled) {
				f.t.Fatalf("disconnected upload = HTTP %d, %v; want cancellation", result.status, result.err)
			}
		case <-f.ctx.Done():
			f.t.Fatal("upload client did not finish")
		}
		select {
		case <-f.finished:
		case <-f.ctx.Done():
			f.t.Fatal("upload handler did not finish cleaning up")
		}
		if entries := f.stagingEntries(); len(entries) != 0 {
			f.t.Fatalf("upload left temporary files: %v", entries)
		}
	}
}

func (f davUploadTest) stagingEntries() []os.DirEntry {
	f.t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.dir, "alice", ".staging"))
	if err != nil {
		f.t.Fatal(err)
	}
	return entries
}

func (f davUploadTest) waitForStagedBytes(want int64) {
	f.t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		entries := f.stagingEntries()
		if len(entries) == 1 {
			// Windows directory entries can report a stale size for an open file.
			file, err := os.Open(filepath.Join(f.dir, "alice", ".staging", entries[0].Name()))
			if err != nil {
				f.t.Fatal(err)
			}
			info, err := file.Stat()
			if err := errors.Join(err, file.Close()); err != nil {
				f.t.Fatal(err)
			}
			if info.Size() == want {
				return
			}
		}
		select {
		case <-ticker.C:
		case <-f.finished:
			f.t.Fatalf("upload completed before staging %d bytes", want)
		case <-f.ctx.Done():
			f.t.Fatalf("upload did not stage %d bytes before the deadline", want)
		}
	}
}

func TestWebDAVUploadSizeLimit(t *testing.T) {
	t.Setenv("MAX_UPLOAD_BYTES", strconv.Itoa(mib))
	f := newDAVUploadTest(t)
	original := bytes.Repeat([]byte{0x3a}, mib)
	oversized := bytes.Repeat([]byte{0x7f}, mib+1)

	for _, chunked := range []bool{false, true} {
		body := func(data []byte) io.Reader {
			reader := bytes.NewReader(data)
			if chunked {
				// Hide the known length so net/http sends a chunked request.
				return struct{ io.Reader }{reader}
			}
			return reader
		}
		f.request(http.MethodPut, "alice", body(original), http.StatusCreated)
		f.request(http.MethodPut, "alice", body(oversized), http.StatusRequestEntityTooLarge)
		if got := f.request(http.MethodGet, "alice", nil, http.StatusOK); !bytes.Equal(got, original) {
			t.Fatalf("oversized PUT changed the existing attachment (chunked=%t)", chunked)
		}
		if entries := f.stagingEntries(); len(entries) != 0 {
			t.Fatalf("oversized PUT left staging files (chunked=%t): %v", chunked, entries)
		}
		f.request(http.MethodDelete, "alice", nil, http.StatusNoContent)
	}
}

func TestInvalidUploadSizeLimit(t *testing.T) {
	for _, value := range []string{"0", "-1", "1MB", "9223372036854775808"} {
		t.Setenv("MAX_UPLOAD_BYTES", value)
		app, err := openApplication(t.Context())
		if err == nil {
			checkClose(t, app)
			t.Fatalf("accepted MAX_UPLOAD_BYTES=%s", value)
		}
		if !strings.Contains(err.Error(), "MAX_UPLOAD_BYTES") {
			t.Fatalf("MAX_UPLOAD_BYTES=%s: %v", value, err)
		}
	}
}

func TestWebDAVInterruptedOverwrite(t *testing.T) {
	f := newDAVUploadTest(t)
	old := bytes.Repeat([]byte{0x3a}, 2*mib)
	f.request(http.MethodPut, "alice", bytes.NewReader(old), http.StatusCreated)
	path := filepath.Join(f.dir, "alice", "zotero", "test.zip")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, 8*mib)
	finish := f.pauseUpload(payload, 3*mib, int64(len(payload)))
	finish(false)

	got := f.request(http.MethodGet, "alice", nil, http.StatusOK)
	if sha256.Sum256(got) != sha256.Sum256(old) {
		t.Fatal("disconnected overwrite changed the attachment SHA-256")
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("disconnected overwrite changed the attachment identity or mtime")
	}
	f.request(http.MethodPut, "alice2", bytes.NewReader(payload), http.StatusCreated)
}

func TestWebDAVUploadReadTimeout(t *testing.T) {
	dir := configureDAVTest(t, 16*mib, 10*mib)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, app)
	server := httptest.NewUnstartedServer(app.handler)
	t.Setenv("REQUEST_READ_TIMEOUT", "1s")
	readTimeout, err := requestReadTimeout()
	if err != nil {
		t.Fatal(err)
	}
	server.Config = newHTTPServer(app.handler, readTimeout)
	if server.Config.ReadTimeout != time.Second || server.Config.ReadHeaderTimeout != time.Second {
		t.Fatalf("server read timeouts = %s (request), %s (headers), want 1s each", server.Config.ReadTimeout, server.Config.ReadHeaderTimeout)
	}
	server.Start()
	defer server.Close()

	f := davUploadTest{t: t, ctx: t.Context(), dir: dir, server: server}
	original := []byte("original attachment")
	f.request(http.MethodPut, "alice", bytes.NewReader(original), http.StatusCreated)
	req := httptest.NewRequest(http.MethodPut, "/dav/alice/zotero/test.zip", nil)
	req.SetBasicAuth("alice", davTestPassword)
	for _, tc := range []struct{ name, framing, prefix string }{
		{"fixed", "Content-Length: 4194304", "zip"},
		{"chunked", "Transfer-Encoding: chunked", "3\r\nzip\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			fixture := davUploadTest{t: t, ctx: ctx, dir: dir, server: server}
			conn, err := net.DialTimeout("tcp", server.Listener.Addr().String(), 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer checkClose(t, conn)
			if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			// Keep the write side open after the prefix. Only the server times out.
			if _, err := fmt.Fprintf(conn, "PUT %s HTTP/1.1\r\nHost: localhost\r\nAuthorization: %s\r\n%s\r\n\r\n%s",
				req.URL.Path, req.Header.Get("Authorization"), tc.framing, tc.prefix); err != nil {
				t.Fatal(err)
			}
			fixture.waitForStagedBytes(3)
			resp, err := http.ReadResponse(bufio.NewReader(conn), req)
			if err != nil {
				t.Fatal(err)
			}
			checkClose(t, resp.Body)
			if resp.StatusCode != http.StatusRequestTimeout {
				t.Fatalf("stalled PUT = %d, want 408", resp.StatusCode)
			}
			rows := auditRows(t, filepath.Join(dir, "accounts.sqlite"))
			want := auditRow{Method: http.MethodPut, Path: req.URL.Path, Status: http.StatusRequestTimeout, Aborted: true}
			if len(rows) == 0 || rows[len(rows)-1] != want {
				t.Fatalf("expected timeout audit with zero committed bytes, got %+v", rows)
			}
			if got := app.store.Usage(); got.ReservedBytes != 0 || got.UsedBytes != uint64(len(original)) {
				t.Fatalf("usage after timeout = %+v", got)
			}
			if entries := fixture.stagingEntries(); len(entries) != 0 {
				t.Fatalf("timeout left temporary files: %v", entries)
			}
			if got := fixture.request(http.MethodGet, "alice", nil, http.StatusOK); !bytes.Equal(got, original) {
				t.Fatalf("timeout changed the original attachment: %q", got)
			}
		})
	}
}

func TestWebDAVConcurrentUploadBudget(t *testing.T) {
	payload := make([]byte, 8*mib)
	for _, scenario := range []struct {
		name     string
		staged   int
		declared int64
		commit   bool
	}{
		{name: "fixed length commit", staged: 3 * mib, declared: 8 * mib, commit: true},
		{name: "fixed length disconnect", staged: 3 * mib, declared: 8 * mib},
		{name: "chunked commit", staged: 8 * mib, declared: -1, commit: true},
		{name: "chunked disconnect", staged: 8 * mib, declared: -1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newDAVUploadTest(t)
			finish := f.pauseUpload(payload, scenario.staged, scenario.declared)
			for _, size := range []int{8 * mib, 3 * mib} {
				f.request(http.MethodPut, "alice2", bytes.NewReader(payload[:size]), http.StatusInsufficientStorage)
			}
			for _, size := range []int{2 * mib, mib} {
				f.request(http.MethodPut, "alice2", bytes.NewReader(payload[:size]), http.StatusCreated)
				f.request(http.MethodDelete, "alice2", nil, http.StatusNoContent)
			}
			finish(scenario.commit)
			if scenario.commit {
				f.request(http.MethodPut, "alice2", bytes.NewReader(payload), http.StatusInsufficientStorage)
				f.request(http.MethodPut, "alice2", bytes.NewReader(payload[:2*mib]), http.StatusCreated)
				f.request(http.MethodDelete, "alice2", nil, http.StatusNoContent)
				f.request(http.MethodDelete, "alice", nil, http.StatusNoContent)
			} else {
				f.request(http.MethodGet, "alice", nil, http.StatusNotFound)
			}
			f.request(http.MethodPut, "alice2", bytes.NewReader(payload), http.StatusCreated)
		})
	}
}
