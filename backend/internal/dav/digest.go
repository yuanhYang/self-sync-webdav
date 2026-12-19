package dav

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
)

var (
	errDigestFormat   = errors.New("Content-Digest must contain one SHA-256 byte sequence")
	errDigestMismatch = errors.New("Content-Digest SHA-256 mismatch")
)

// Prepare the header before admitting the upload. The returned check runs at
// EOF, when Go has populated the trailer values.
func prepareContentDigest(r *http.Request) (func([sha256.Size]byte) error, error) {
	header := r.Header.Values("Content-Digest")
	_, declared := r.Trailer["Content-Digest"]
	hasHeader := len(header) != 0
	var expected [sha256.Size]byte
	if hasHeader {
		if declared {
			return nil, errDigestFormat
		}
		var err error
		expected, err = parseContentDigest(header)
		if err != nil {
			return nil, err
		}
	}
	return func(actual [sha256.Size]byte) error {
		trailer, present := r.Trailer["Content-Digest"]
		want := expected
		if declared || present {
			if hasHeader {
				return errDigestFormat
			}
			var err error
			want, err = parseContentDigest(trailer)
			if err != nil {
				return err
			}
		} else if !hasHeader {
			return nil
		}
		if want != actual {
			return errDigestMismatch
		}
		return nil
	}, nil
}

// Accept a single RFC 9530 sha-256 member.
func parseContentDigest(values []string) ([sha256.Size]byte, error) {
	var digest [sha256.Size]byte
	if len(values) != 1 {
		return digest, errDigestFormat
	}
	encoded, prefix := strings.CutPrefix(strings.TrimSpace(values[0]), "sha-256=:")
	encoded, suffix := strings.CutSuffix(encoded, ":")
	if !prefix || !suffix || len(encoded) != base64.StdEncoding.EncodedLen(sha256.Size) {
		return digest, errDigestFormat
	}
	expected, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(expected) != sha256.Size {
		return digest, errDigestFormat
	}
	return [sha256.Size]byte(expected), nil
}

func replyDigestFailure(w *syncResponse, err error) {
	w.storageReason = "content_digest_format"
	if errors.Is(err, errDigestMismatch) {
		w.storageReason = "content_digest_mismatch"
	}
	http.Error(w, err.Error(), http.StatusBadRequest)
}
