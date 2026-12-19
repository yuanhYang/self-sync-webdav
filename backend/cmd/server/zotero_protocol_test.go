package main

// This file replays the exact HTTP sequence that Zotero's WebDAV client
// (chrome/content/zotero/xpcom/storage/webdav.js) issues against a storage
// server. It is a conformance test, not a unit test: every request below is
// copied from the client source, including its accepted status codes.
//
// Reference points in Zotero's webdav.js:
//   _init                     -> rootURI = <base>/zotero/
//   checkServer               -> OPTIONS, PROPFIND, GET missing, PUT/GET/DELETE probe
//   downloadFile              -> GET <key>.prop, GET <key>.zip
//   uploadFile                -> GET <key>.prop, DELETE <key>.prop, PUT <key>.zip, PUT <key>.prop
//   purgeOrphanedStorageFiles -> PROPFIND Depth 1 with getlastmodified

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"self-sync-webdav/backend/internal/storage"
)

const (
	propfindBody   = "<propfind xmlns='DAV:'><prop><getcontentlength/></prop></propfind>"
	propfindMtime  = "<propfind xmlns='DAV:'><prop><getlastmodified/></prop></propfind>"
	propfindHeader = "text/xml; charset=utf-8"
)

// zoteroClient mimics Zotero.HTTP.request: it fails unless the status is one the
// client lists in successCodes.
type zoteroClient struct {
	t      *testing.T
	ctx    context.Context
	base   string
	user   string
	pass   string
	server *httptest.Server
}

func newZoteroClient(t *testing.T, user string) *zoteroClient {
	return newZoteroClientWithQuota(t, user, 64*mib, 16*mib)
}

func newZoteroClientWithQuota(t *testing.T, user string, accountQuota, totalQuota uint64) *zoteroClient {
	t.Helper()
	configureDAVTest(t, accountQuota, totalQuota)
	app, err := openApplication(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(app.handler)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(func() {
		server.Close()
		cancel()
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	return &zoteroClient{
		t: t, ctx: ctx, base: server.URL + "/dav/" + user,
		user: user, pass: davTestPassword, server: server,
	}
}

// do performs one request exactly as Zotero would and asserts the status.
func (c *zoteroClient) do(method, path string, body []byte, headers map[string]string, want ...int) (int, http.Header, []byte) {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(c.ctx, method, c.base+path, reader)
	if err != nil {
		c.t.Fatal(err)
	}
	req.SetBasicAuth(c.user, c.pass)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := c.server.Client().Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	for _, code := range want {
		if resp.StatusCode == code {
			return resp.StatusCode, resp.Header, data
		}
	}
	c.t.Fatalf("%s %s = HTTP %d, want one of %v\n%s", method, path, resp.StatusCode, want, data)
	return 0, nil, nil
}

// TestZoteroVerifyServer replays checkServer(), including the .prop probe that
// Zotero uses to prove the directory is writable.
func TestZoteroVerifyServer(t *testing.T) {
	c := newZoteroClient(t, "alice")

	// 1. "Test whether URL is WebDAV-enabled" -- a missing DAV header aborts with
	//    the NOT_DAV verification error.
	_, header, _ := c.do("OPTIONS", "/zotero/", nil, nil, 200, 204, 404)
	if header.Get("DAV") == "" {
		t.Fatal("checkServer: OPTIONS on /zotero/ lacks the DAV header; client reports NOT_DAV")
	}

	// 2. "Test whether Zotero directory exists". A 404 here makes the client offer
	//    to MKCOL, so the directory must already exist after startup.
	status, _, _ := c.do("PROPFIND", "/zotero/", []byte(propfindBody),
		map[string]string{"Depth": "0", "Content-Type": propfindHeader}, 207, 404)
	if status != 207 {
		t.Fatalf("checkServer: PROPFIND /zotero/ = %d; a 404 makes the client offer to MKCOL", status)
	}

	// 3. "Test if missing files return 404s" -- an unexpected non-404 is a
	//    NONEXISTENT_FILE_NOT_MISSING verification error.
	c.do("GET", "/zotero/nonexistent.prop", nil, nil, 404)

	// 4. "Test if Zotero directory is writable" using a .prop probe file.
	c.do("PUT", "/zotero/zotero-test-file.prop", []byte(" "),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, 200, 201, 204)
	// A 404 after a successful PUT is FILE_MISSING_AFTER_UPLOAD.
	c.do("GET", "/zotero/zotero-test-file.prop", nil, nil, 200)
	c.do("DELETE", "/zotero/zotero-test-file.prop", nil, nil, 200, 204)
}

// TestZoteroUploadDownloadRoundTrip replays uploadFile() then downloadFile().
func TestZoteroUploadDownloadRoundTrip(t *testing.T) {
	c := newZoteroClient(t, "alice")
	const key = "ABCD2345"
	zipPath := "/zotero/" + key + ".zip"
	propPath := "/zotero/" + key + ".prop"

	// A fresh attachment has no metadata: both paths start by reading <key>.prop
	// and tolerate 404.
	c.do("GET", propPath, nil, nil, 404)

	// Zotero deletes a stale .prop before replacing the .zip; 404 is allowed.
	c.do("DELETE", propPath, nil, nil, 200, 204, 404)

	// uploadFile(): PUT the ZIP with Content-Type: application/zip.
	payload := bytes.Repeat([]byte("zotero-attachment-"), 300_000) // ~5 MiB
	c.do("PUT", zipPath, payload, map[string]string{"Content-Type": "application/zip"}, 200, 201, 204)

	// _setStorageFileMetadata(): PUT the XML sidecar the client later parses.
	const mtime, hash = "1704067200000", "d41d8cd98f00b204e9800998ecf8427e"
	prop := fmt.Sprintf(`<properties version="1"><mtime>%s</mtime><hash>%s</hash></properties>`, mtime, hash)
	c.do("PUT", propPath, []byte(prop), map[string]string{"Content-Type": "text/xml"}, 200, 201, 204)

	// _getStorageFileMetadata(): GET the sidecar and parse mtime/hash.
	_, _, raw := c.do("GET", propPath, nil, nil, 200)
	var parsed struct {
		Mtime string `xml:"mtime"`
		Hash  string `xml:"hash"`
	}
	if err := xml.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("client cannot parse the .prop body: %v (%s)", err, raw)
	}
	if parsed.Mtime != mtime || parsed.Hash != hash {
		t.Fatalf(".prop round trip = %+v, want mtime=%s hash=%s", parsed, mtime, hash)
	}

	// downloadFile(): GET the ZIP and verify bytes.
	_, getHeader, got := c.do("GET", zipPath, nil, nil, 200)
	if sha256.Sum256(got) != sha256.Sum256(payload) {
		t.Fatal("downloaded attachment SHA-256 does not match the uploaded bytes")
	}
	if length := getHeader.Get("Content-Length"); length != fmt.Sprint(len(payload)) {
		t.Fatalf("Content-Length = %q, want %d", length, len(payload))
	}

	// _deleteStorageFiles(): .prop is deleted before the .zip.
	c.do("DELETE", propPath, nil, nil, 200, 204)
	c.do("DELETE", zipPath, nil, nil, 200, 204)
	c.do("GET", zipPath, nil, nil, 404)
}

// TestZoteroOverwriteWithExistingMetadata replays the branch of uploadFile() that
// runs when the server already holds metadata for the attachment. That branch
// deletes the stale .prop BEFORE uploading the replacement .zip, so the server
// transiently holds a .zip with no sidecar. This is the case
// TestZoteroUploadDownloadRoundTrip does not cover: it starts from a missing
// .prop, where the client skips the delete entirely.
func TestZoteroOverwriteWithExistingMetadata(t *testing.T) {
	c := newZoteroClient(t, "alice")
	const key = "WXYZ6789"
	zipPath := "/zotero/" + key + ".zip"
	propPath := "/zotero/" + key + ".prop"

	oldZip := bytes.Repeat([]byte("old-attachment-"), 20_000) // ~300 KiB
	const oldMtime, oldHash = "1700000000000", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	oldProp := fmt.Sprintf(`<properties version="1"><mtime>%s</mtime><hash>%s</hash></properties>`,
		oldMtime, oldHash)

	// Seed a complete previous version: .zip plus its sidecar.
	c.do("PUT", zipPath, oldZip, map[string]string{"Content-Type": "application/zip"}, 200, 201, 204)
	c.do("PUT", propPath, []byte(oldProp), map[string]string{"Content-Type": "text/xml"}, 200, 201, 204)

	// uploadFile() reads the sidecar first. Because it is present, metadata is
	// truthy and the client takes the delete branch below.
	_, _, existing := c.do("GET", propPath, nil, nil, 200)
	if string(existing) != oldProp {
		t.Fatalf("seeded .prop = %q, want %q", existing, oldProp)
	}

	// "Delete .prop file before uploading new .zip" -- only when metadata exists.
	c.do("DELETE", propPath, nil, nil, 200, 204)

	// Transient state the server must tolerate: a readable .zip with no sidecar.
	// The client's own recovery path treats this as "remote file not found" for
	// metadata and re-uploads, so the .zip must still be intact and readable.
	_, _, stillThere := c.do("GET", zipPath, nil, nil, 200)
	if sha256.Sum256(stillThere) != sha256.Sum256(oldZip) {
		t.Fatal("deleting the .prop disturbed the existing .zip")
	}
	c.do("GET", propPath, nil, nil, 404)

	// Now replace the attachment and write fresh metadata.
	newZip := bytes.Repeat([]byte("new-attachment-"), 25_000) // ~375 KiB
	const newMtime, newHash = "1800000000000", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	newProp := fmt.Sprintf(`<properties version="1"><mtime>%s</mtime><hash>%s</hash></properties>`,
		newMtime, newHash)

	// overwrite an existing .zip: the client accepts 200, 201 or 204.
	c.do("PUT", zipPath, newZip, map[string]string{"Content-Type": "application/zip"}, 200, 201, 204)
	c.do("PUT", propPath, []byte(newProp), map[string]string{"Content-Type": "text/xml"}, 200, 201, 204)

	// _onUploadComplete() re-reads the sidecar; it must carry the new values.
	var parsed struct {
		Mtime string `xml:"mtime"`
		Hash  string `xml:"hash"`
	}
	_, _, raw := c.do("GET", propPath, nil, nil, 200)
	if err := xml.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("client cannot parse the replaced .prop: %v (%s)", err, raw)
	}
	if parsed.Mtime != newMtime || parsed.Hash != newHash {
		t.Fatalf("replaced .prop = %+v, want mtime=%s hash=%s", parsed, newMtime, newHash)
	}

	_, _, replaced := c.do("GET", zipPath, nil, nil, 200)
	if sha256.Sum256(replaced) != sha256.Sum256(newZip) {
		t.Fatal("overwritten attachment SHA-256 mismatch")
	}
	if len(replaced) == len(oldZip) {
		t.Fatal("attachment length did not change; the overwrite may have been ignored")
	}
}

// TestZoteroOrphanPurgeListing replays purgeOrphanedStorageFiles(), which does a
// Depth-1 PROPFIND and requires every href to begin with the request path.
func TestZoteroOrphanPurgeListing(t *testing.T) {
	c := newZoteroClient(t, "alice")
	keys := []string{"ABCD2345", "EFGH6789"}
	for _, key := range keys {
		c.do("PUT", "/zotero/"+key+".zip", []byte("zip-"+key),
			map[string]string{"Content-Type": "application/zip"}, 200, 201, 204)
		c.do("PUT", "/zotero/"+key+".prop", []byte(`<properties version="1"><mtime>1</mtime></properties>`),
			map[string]string{"Content-Type": "text/xml"}, 200, 201, 204)
	}

	// Zotero checks the prefix after decoding the DAV response href.
	_, _, body := c.do("PROPFIND", "/zotero/", []byte(propfindMtime),
		map[string]string{"Depth": "1", "Content-Type": propfindHeader}, 207)

	var multistatus struct {
		Responses []struct {
			Href string `xml:"href"`
		} `xml:"response"`
	}
	if err := xml.Unmarshal(body, &multistatus); err != nil {
		t.Fatalf("client cannot parse the PROPFIND multistatus: %v", err)
	}
	if len(multistatus.Responses) == 0 {
		t.Fatal("PROPFIND Depth 1 returned no <response> elements")
	}

	const prefix = "/dav/alice/zotero/"
	var seen []string
	for _, response := range multistatus.Responses {
		href, err := url.PathUnescape(response.Href)
		if err != nil {
			t.Fatalf("cannot decode href %q: %v", response.Href, err)
		}
		name, ok := strings.CutPrefix(href, prefix)
		if !ok {
			t.Errorf("href %q does not start with the collection prefix %q", href, prefix)
			continue
		}
		if name != "" {
			seen = append(seen, name)
		}
	}
	for _, key := range keys {
		for _, suffix := range []string{".zip", ".prop"} {
			found := false
			for _, name := range seen {
				if name == key+suffix {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("Depth 1 listing is missing %s%s, so orphan purge would skip it. Got %v",
					key, suffix, seen)
			}
		}
	}
}

// TestZoteroFiftyMegabyteAttachment covers the Phase 1 acceptance item: a client
// uploads a 50 MB attachment and another reads it back with a matching hash.
func TestZoteroFiftyMegabyteAttachment(t *testing.T) {
	if testing.Short() {
		t.Skip("50 MB round trip skipped in -short mode")
	}
	// The shared harness budgets 16 MiB globally, so this case gets its own.
	c := newZoteroClientWithQuota(t, "alice", 128*mib, 128*mib)
	const key = "FIFTYABC"
	payload := bytes.Repeat([]byte{0x5a}, 50*mib)
	c.do("PUT", "/zotero/"+key+".zip", payload,
		map[string]string{"Content-Type": "application/zip"}, 200, 201, 204)
	_, header, got := c.do("GET", "/zotero/"+key+".zip", nil, nil, 200)
	if sha256.Sum256(got) != sha256.Sum256(payload) {
		t.Fatal("50 MB attachment SHA-256 mismatch")
	}
	if header.Get("Content-Length") != fmt.Sprint(50*mib) {
		t.Fatalf("Content-Length = %q, want %d", header.Get("Content-Length"), 50*mib)
	}
}

func TestWebDAVUploadContentDigest(t *testing.T) {
	c := newZoteroClient(t, "alice")
	const path = "/zotero/ABCD1234.zip"
	original := []byte("original")
	next := []byte("changed!")
	value := func(data []byte) string {
		digest := sha256.Sum256(data)
		return "sha-256=:" + base64.StdEncoding.EncodeToString(digest[:]) + ":"
	}
	c.do("PUT", path, original, nil, http.StatusCreated)
	for _, digest := range []string{value(original), "sha-256=:invalid:", value(next) + ", " + value(next)} {
		c.do("PUT", path, next, map[string]string{"Content-Digest": digest}, http.StatusBadRequest)
		_, _, got := c.do("GET", path, nil, nil, http.StatusOK)
		if !bytes.Equal(got, original) {
			t.Fatalf("invalid digest changed the previous file: %q", got)
		}
	}
	c.do("PUT", path, next, map[string]string{"Content-Digest": value(next)}, http.StatusNoContent)
	_, _, got := c.do("GET", path, nil, nil, http.StatusOK)
	if !bytes.Equal(got, next) {
		t.Fatalf("matching digest did not commit the file: %q", got)
	}

	for _, test := range []struct {
		digest string
		status int
	}{{value(next), http.StatusBadRequest}, {value(original), http.StatusNoContent}} {
		req, err := http.NewRequestWithContext(c.ctx, "PUT", c.base+path, bytes.NewReader(original))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth(c.user, c.pass)
		req.ContentLength = -1
		req.Trailer = http.Header{"Content-Digest": {test.digest}}
		resp, err := c.server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != test.status {
			t.Fatalf("digest trailer status = %d, want %d", resp.StatusCode, test.status)
		}
	}
	_, _, got = c.do("GET", path, nil, nil, http.StatusOK)
	if !bytes.Equal(got, original) {
		t.Fatalf("matching trailer did not commit the file: %q", got)
	}
}

// TestZoteroCollectionIsNotFlattened guards the assumption that /zotero/ holds
// only <key>.zip and <key>.prop entries: the private staging area and the
// account database must never appear in a Zotero listing.
func TestZoteroCollectionIsNotFlattened(t *testing.T) {
	c := newZoteroClient(t, "alice")
	c.do("PUT", "/zotero/ABCD2345.zip", []byte("zip"),
		map[string]string{"Content-Type": "application/zip"}, 200, 201, 204)

	_, _, body := c.do("PROPFIND", "/zotero/", []byte(propfindMtime),
		map[string]string{"Depth": "1", "Content-Type": propfindHeader}, 207)
	for _, leaked := range []string{".staging", "accounts.sqlite", ".tmp-"} {
		if strings.Contains(string(body), leaked) {
			t.Errorf("PROPFIND /zotero/ leaked %q into the Zotero listing:\n%s", leaked, body)
		}
	}

	_, _, home := c.do("PROPFIND", "/", []byte(propfindBody),
		map[string]string{"Depth": "1", "Content-Type": propfindHeader}, 207)
	for _, leaked := range []string{".staging", "accounts.sqlite"} {
		if strings.Contains(string(home), leaked) {
			t.Errorf("PROPFIND / leaked %q into the DAV home listing:\n%s", leaked, home)
		}
	}
}

// TestZoteroKeyShape documents the only filenames Zotero writes at the top level
// of /zotero/: an 8-character key from a restricted alphabet, plus .zip/.prop.
func TestZoteroKeyShape(t *testing.T) {
	keyPattern := regexp.MustCompile(`^[23456789ABCDEFGHIJKLMNPQRSTUVWXYZ]{8}$`)
	for _, key := range []string{"ABCD2345", "FIFTYABC", "EFGH6789"} {
		if !keyPattern.MatchString(key) {
			t.Fatalf("test key %q is not a valid Zotero key", key)
		}
	}
	for _, name := range []string{"ABCD2345.zip", "ABCD2345.prop", "zotero-test-file.prop"} {
		if !storage.ValidName(name) {
			t.Fatalf("server rejects the filename %q that Zotero writes", name)
		}
	}
}
