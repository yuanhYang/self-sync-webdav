package main

// Mirrors scripts/webdav-smoke.sh step for step, including the probe-file
// lifecycle, so the script's assertions are verified against the real handler
// without needing an external shell.

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"self-sync-webdav/backend/internal/storage"
)

// TestSmokeSequenceMatchesHandler replays the smoke script's request sequence.
func TestSmokeSequenceMatchesHandler(t *testing.T) {
	configureDAVTest(t, 8*mib, 8*mib)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	}()
	server := httptest.NewTLSServer(app.handler)
	defer server.Close()
	client := server.Client()

	base := server.URL + "/dav/alice"
	collection := base + "/zotero/"
	// The script names its probe after the mktemp suffix.
	probe := collection + "tmpAbCdEf12.prop"
	payload := `<properties version="1"><mtime>1</mtime></properties>` + "\n"

	do := func(method, url string, body io.Reader, headers map[string]string, want int) (http.Header, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, url, body)
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("alice", davTestPassword)
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, url, err)
		}
		defer resp.Body.Close()
		data, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if resp.StatusCode != want {
			t.Fatalf("%s %s = %d, want %d (%s)", method, url, resp.StatusCode, want, data)
		}
		return resp.Header, string(data)
	}

	// expect 200 OPTIONS, and the DAV header the script greps for.
	header, _ := do(http.MethodOptions, collection, nil, nil, http.StatusOK)
	if header.Get("DAV") == "" {
		t.Fatal("OPTIONS lacks the DAV header the smoke script greps for")
	}
	// expect 207 PROPFIND Depth 0
	do("PROPFIND", collection, nil, map[string]string{"Depth": "0"}, http.StatusMultiStatus)
	// expect 404 GET before the probe exists
	do(http.MethodGet, probe, nil, nil, http.StatusNotFound)

	// expect 201 PUT with If-None-Match: *
	do(http.MethodPut, probe, strings.NewReader(payload),
		map[string]string{"If-None-Match": "*"}, http.StatusCreated)
	// expect 200 GET and a byte-for-byte match
	_, got := do(http.MethodGet, probe, nil, nil, http.StatusOK)
	if got != payload {
		t.Fatalf("downloaded probe = %q, want %q", got, payload)
	}
	// expect 204 DELETE
	do(http.MethodDelete, probe, nil, nil, http.StatusNoContent)
	// expect 404 GET after removal
	do(http.MethodGet, probe, nil, nil, http.StatusNotFound)
}

// TestSmokeProbeNameIsAccepted pins the filename shape the script generates: a
// mktemp suffix plus ".prop". A name the server rejects would make the script
// fail at its first upload rather than at a real defect.
func TestSmokeProbeNameIsAccepted(t *testing.T) {
	suffix := make([]byte, 10)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	name := base64.RawURLEncoding.EncodeToString(suffix)[:10] + ".prop"
	if !storage.ValidName(name) {
		t.Fatalf("the smoke probe name %q is rejected by storage", name)
	}
	fmt.Fprintf(io.Discard, "%s", name)
}
