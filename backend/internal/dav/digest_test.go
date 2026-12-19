package dav

import (
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type unreadUpload struct{ t *testing.T }

func (r unreadUpload) Read([]byte) (int, error) {
	r.t.Fatal("read the upload body before rejecting Content-Digest")
	return 0, io.EOF
}

func TestInvalidContentDigestRejectedBeforeReadingUpload(t *testing.T) {
	sum := sha256.Sum256(nil)
	valid := "sha-256=:" + base64.StdEncoding.EncodeToString(sum[:]) + ":"
	for _, tc := range []struct {
		name, header string
		trailer      bool
	}{
		{name: "unsupported algorithm", header: "sha-512=:AAAA:"},
		{name: "invalid base64", header: "sha-256=:" + strings.Repeat("!", 44) + ":"},
		{name: "header and declared trailer", header: valid, trailer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const limit = 500_000_000
			req := httptest.NewRequest(http.MethodPut, "/dav/alice/zotero/A.zip", unreadUpload{t})
			req.ContentLength = limit
			req.Header.Set("Content-Digest", tc.header)
			if tc.trailer {
				req.Trailer = http.Header{"Content-Digest": nil}
			}
			recorder := httptest.NewRecorder()
			w := &syncResponse{ResponseWriter: recorder}
			// There is deliberately no store. A bad header must be rejected
			// before the upload reaches reservation or file creation.
			put(w, req, nil, "alice", "A.zip", limit)
			if recorder.Code != http.StatusBadRequest || w.storageReason != "content_digest_format" {
				t.Fatalf("status = %d, storage_reason = %q", recorder.Code, w.storageReason)
			}
		})
	}
}
