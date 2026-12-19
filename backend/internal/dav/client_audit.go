package dav

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"

	"self-sync-webdav/backend/internal/storage"
)

// A returned cookie links requests even behind a shared proxy. This marker has
// no authentication privileges. Clients that discard it remain uncorrelated.
func auditScope(w http.ResponseWriter, r *http.Request, key []byte, owner string) string {
	if !storage.ValidName(owner) {
		return ""
	}
	sign := func(input string) string {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(input))
		return hex.EncodeToString(mac.Sum(nil))
	}
	const name = "__Secure-dav-observer"
	var id string
	if cookie, err := r.Cookie(name); err == nil && len(cookie.Value) < 128 {
		value, signature, ok := strings.Cut(cookie.Value, ".")
		if ok && len(value) >= 26 && hmac.Equal([]byte(signature), []byte(sign("cookie:"+value))) {
			id = value
		}
	}
	if id == "" {
		id = rand.Text()
		http.SetCookie(w, &http.Cookie{Name: name, Value: id + "." + sign("cookie:"+id),
			Path: "/dav/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 86400})
	}
	return sign("scope:" + id + ":" + owner)
}
