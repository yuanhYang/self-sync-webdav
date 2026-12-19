package dav

import (
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"self-sync-webdav/backend/internal/audit"
)

const stagedDigestMismatch = "staged_sha256_mismatch"

type syncResponse struct {
	http.ResponseWriter
	status        int
	written       int64
	uploadSize    int64
	uploadAborted bool
	writeFailed   bool
	authResult    string
	clientScope   string
	storageReason string
}

func (w *syncResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *syncResponse) WriteHeader(status int) {
	if status >= 200 && w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *syncResponse) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	w.written += int64(n)
	w.writeFailed = w.writeFailed || err != nil || n != len(p)
	return n, err
}

func (w *syncResponse) ReadFrom(r io.Reader) (int64, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := io.Copy(w.ResponseWriter, r)
	w.written += n
	w.writeFailed = w.writeFailed || err != nil
	return n, err
}

func (w *syncResponse) log(r *http.Request, user string, ip netip.Addr, start time.Time, record func(context.Context, audit.SyncEvent) error) {
	status := w.status
	if status == 0 {
		if r.Context().Err() != nil {
			return
		}
		status = http.StatusOK
	}
	event := audit.SyncEvent{
		RequestID: rand.Text(), Username: user, Method: r.Method, Path: "/dav/",
		Status: status, Aborted: w.uploadAborted, LatencyMS: time.Since(start).Milliseconds(),
	}
	if ip.IsValid() {
		event.ClientIP = ip.String()
	}
	if user != "" {
		event.Path = r.URL.EscapedPath()
	}
	if status >= 200 && status < 300 {
		switch r.Method {
		case http.MethodGet:
			event.FileSize = w.written
			length, err := strconv.ParseInt(w.Header().Get("Content-Length"), 10, 64)
			event.Aborted = w.writeFailed || (err == nil && w.written < length)
		case http.MethodPut:
			event.FileSize = w.uploadSize
		}
	}
	slog.Info("WebDAV request", "request_id", event.RequestID, "user", event.Username, "method", event.Method,
		"path", event.Path, "status", event.Status, "bytes", event.FileSize, "aborted", event.Aborted,
		"latency_ms", event.LatencyMS, "client_ip", event.ClientIP,
		"auth_result", w.authResult, "client_scope", w.clientScope, "storage_reason", w.storageReason)
	if w.storageReason == stagedDigestMismatch {
		slog.Error("Staged attachment failed SHA-256 verification", "request_id", event.RequestID,
			"user", event.Username, "path", event.Path, "storage_reason", w.storageReason)
	}
	if user == "" || record == nil {
		return
	}
	// A disconnected client must not prevent recording the request's outcome.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 500*time.Millisecond)
	defer cancel()
	if err := record(ctx, event); err != nil {
		slog.Warn("persist WebDAV audit event", "request_id", event.RequestID, "error", err)
	}
}
