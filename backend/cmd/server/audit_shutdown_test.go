package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

type firstBodyRead struct {
	io.ReadCloser
	started chan struct{}
}

func (r *firstBodyRead) Read(p []byte) (int, error) {
	if r.started != nil {
		close(r.started)
		r.started = nil
	}
	return r.ReadCloser.Read(p)
}

func TestForcedShutdownPersistsInFlightAudit(t *testing.T) {
	dir := configureDAVTest(t, 20, 10)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + listener.Addr().String()
	// The deadline here bounds the whole test, including the failure path. It is
	// generous because the race detector and a loaded package can delay the
	// goroutines below by seconds, and a tight budget caused the flake this test
	// previously hit: the client gave up before the server was asked to stop.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	lifetime, stop := context.WithCancel(ctx)
	defer stop()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- serveOnListener(lifetime, listener, func(ctx context.Context) (*application, error) {
			app, err := openApplication(ctx)
			if err != nil {
				return nil, err
			}
			handler := app.handler
			app.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut {
					r.Body = &firstBodyRead{ReadCloser: r.Body, started: started}
				}
				handler.ServeHTTP(w, r)
			})
			return app, nil
		}, defaultRequestReadTimeout, 25*time.Millisecond)
	}()
	// No client timeout: the connection must stay open until the server is told
	// to stop. A client-side deadline would close it first, leaving Shutdown with
	// nothing to force closed, and the assertion below would see nil instead of a
	// deadline. The request context still bounds the wait.
	client := &http.Client{}
	defer client.CloseIdleConnections()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+readyPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		checkClose(t, resp.Body)
		if resp.StatusCode == http.StatusOK {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	const path = "/dav/alice/zotero/ABCD2345.zip"
	reader, writer := io.Pipe()
	defer writer.Close()
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, base+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	request.SetBasicAuth("alice", davTestPassword)
	request.ContentLength = 5
	go func() {
		if response, err := client.Do(request); err == nil {
			response.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("PUT did not reach the streaming handler")
	}
	stop()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("server shutdown = %v, want forced connection close", err)
		}
	case <-ctx.Done():
		t.Fatal("server did not finish shutting down")
	}
	rows := auditRows(t, filepath.Join(dir, "accounts.sqlite"))
	if len(rows) != 1 || rows[0].Method != http.MethodPut || rows[0].Path != path || rows[0].Status < 400 {
		t.Fatalf("audit rows after forced shutdown = %+v, want one failed PUT", rows)
	}
}
