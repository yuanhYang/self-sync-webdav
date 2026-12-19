package main

// Accuracy checks for the audit rows written by internal/dav/audit.go.

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type auditRow struct {
	Method  string
	Path    string
	Bytes   int64
	Status  int
	Aborted bool
}

func auditRows(t *testing.T, dbPath string) []auditRow {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(t.Context(),
		"SELECT method, path, file_size, status_code, aborted FROM sync_logs ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []auditRow
	for rows.Next() {
		var r auditRow
		if err := rows.Scan(&r.Method, &r.Path, &r.Bytes, &r.Status, &r.Aborted); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestAuditRecordsInterruptedDownload distinguishes response headers from a complete download.
func TestAuditRecordsInterruptedDownload(t *testing.T) {
	dir := configureDAVTest(t, 64*mib, 64*mib)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(app.handler)
	t.Cleanup(server.Close)

	payload := strings.Repeat("x", 16*mib)
	put, err := http.NewRequestWithContext(t.Context(), http.MethodPut,
		server.URL+"/dav/alice/zotero/ABCD2345.zip", strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	put.SetBasicAuth("alice", davTestPassword)
	resp, err := server.Client().Do(put)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		checkClose(t, resp.Body)
		t.Fatal(err)
	}
	checkClose(t, resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT = %d, want 201", resp.StatusCode)
	}

	// Start a download and abandon it after reading a small prefix.
	get, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		server.URL+"/dav/alice/zotero/ABCD2345.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	get.SetBasicAuth("alice", davTestPassword)
	stream, err := server.Client().Do(get)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(io.Discard, stream.Body, 1024); err != nil {
		t.Fatal(err)
	}
	// Abort rather than draining the body.
	checkClose(t, stream.Body)
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("GET = %d, want 200", stream.StatusCode)
	}
	server.Close()

	rows := auditRows(t, filepath.Join(dir, "accounts.sqlite"))
	var getRow *auditRow
	for i := range rows {
		if rows[i].Method == http.MethodGet {
			getRow = &rows[i]
		}
	}
	if getRow == nil {
		t.Fatal("abandoned download produced no audit row")
	}
	if getRow.Status != http.StatusOK || !getRow.Aborted || getRow.Bytes <= 0 || getRow.Bytes >= int64(len(payload)) {
		t.Fatalf("abandoned download audit = %+v, want 200 with aborted set and partial bytes", getRow)
	}
}

type canceledUpload struct{ cancel context.CancelFunc }

func (r canceledUpload) Read([]byte) (int, error) {
	r.cancel()
	return 0, context.Canceled
}

func TestAuditDistinguishesInterruptedUploads(t *testing.T) {
	dir := configureDAVTest(t, 20, 10)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, app)
	server := httptest.NewServer(app.handler)
	defer server.Close()

	const prefix = "/dav/alice/zotero/"
	addr := server.Listener.Addr().(*net.TCPAddr)
	conn, err := net.DialTCP("tcp", nil, addr)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, conn)
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPut, prefix+"short.zip", nil)
	req.SetBasicAuth("alice", davTestPassword)
	if _, err := fmt.Fprintf(conn, "PUT %s HTTP/1.1\r\nHost: %s\r\nAuthorization: %s\r\nContent-Length: 8\r\nConnection: close\r\n\r\nzip",
		req.URL.Path, addr, req.Header.Get("Authorization")); err != nil {
		t.Fatal(err)
	}
	if err := conn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		t.Fatal(err)
	}
	checkClose(t, response.Body)
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("truncated PUT = %d, want 400", response.StatusCode)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	canceled := httptest.NewRequestWithContext(ctx, http.MethodPut, prefix+"cancel.zip", canceledUpload{cancel: cancel})
	invalid := httptest.NewRequestWithContext(t.Context(), http.MethodPut, prefix+"invalid.zip", strings.NewReader("zip"))
	invalid.Header.Set("Content-Range", "bytes 0-2/8")
	for _, request := range []*http.Request{canceled, invalid} {
		request.SetBasicAuth("alice", davTestPassword)
		response := httptest.NewRecorder()
		app.handler.ServeHTTP(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("PUT %s = %d, want 400", request.URL.Path, response.Code)
		}
	}
	server.Close()

	want := map[string]bool{prefix + "short.zip": true, prefix + "cancel.zip": true, prefix + "invalid.zip": false}
	rows := auditRows(t, filepath.Join(dir, "accounts.sqlite"))
	for _, row := range rows {
		aborted, found := want[row.Path]
		if !found || row.Method != http.MethodPut || row.Status != http.StatusBadRequest || row.Bytes != 0 || row.Aborted != aborted {
			t.Fatalf("unexpected PUT audit row: %+v", row)
		}
		delete(want, row.Path)
	}
	if len(want) != 0 {
		t.Fatalf("missing PUT audit rows: %v", want)
	}
}

// TestAuditVolumePerZoteroSync counts the rows one attachment round trip costs.
// Zotero issues PROPFIND/PUT/GET per attachment, and every one is audited.
func TestAuditVolumePerZoteroSync(t *testing.T) {
	dir := configureDAVTest(t, 64*mib, 64*mib)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(app.handler)
	t.Cleanup(server.Close)

	call := func(method, path string, body io.Reader, headers map[string]string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, server.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("alice", davTestPassword)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	// One Zotero attachment upload, as webdav.js actually performs it.
	const key = "ABCD2345"
	call("GET", "/dav/alice/zotero/"+key+".prop", nil, nil)
	call("DELETE", "/dav/alice/zotero/"+key+".prop", nil, nil)
	call("PUT", "/dav/alice/zotero/"+key+".zip", strings.NewReader("zipbytes"),
		map[string]string{"Content-Type": "application/zip"})
	call("PUT", "/dav/alice/zotero/"+key+".prop", strings.NewReader("<properties/>"),
		map[string]string{"Content-Type": "text/xml"})
	call("GET", "/dav/alice/zotero/"+key+".prop", nil, nil)
	// End-of-sync orphan purge listing.
	call("PROPFIND", "/dav/alice/zotero/", strings.NewReader(
		"<propfind xmlns='DAV:'><prop><getlastmodified/></prop></propfind>"),
		map[string]string{"Depth": "1", "Content-Type": "text/xml; charset=utf-8"})

	server.Close()
	rows := auditRows(t, filepath.Join(dir, "accounts.sqlite"))
	t.Logf("one attachment upload + one purge listing produced %d audit rows", len(rows))
	perAttachment := len(rows) - 1
	t.Logf("=> ~%d rows per attachment; 10k attachments/sync ≈ %d rows",
		perAttachment, perAttachment*10000)
	if len(rows) < 6 {
		t.Fatalf("expected an audit row per authenticated request, got %d", len(rows))
	}
}
