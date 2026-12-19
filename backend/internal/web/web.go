// Package web serves the embedded single-page application and its hashed static
// assets while preserving backend API, WebDAV, and method boundaries.
package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
)

//go:embed dist
var embeddedDist embed.FS

// knownPages enumerates every client-side route the SPA owns. Deep links to
// these paths serve index.html on GET/HEAD; unknown paths answer 404 rather
// than masking broken asset URLs or mistyped API calls behind HTML.
var knownPages = map[string]struct{}{
	"/":                {},
	"/login":           {},
	"/forgot-password": {},
	"/register":        {},
	"/me":              {},
	"/admin/overview":  {},
	"/admin/users":     {},
	"/admin/logs":      {},
	"/admin/ops":       {},
}

// IsKnownPage reports whether urlPath is a top-level SPA route.
func IsKnownPage(urlPath string) bool {
	_, ok := knownPages[urlPath]
	return ok
}

// IsBackendPrefix reports whether urlPath belongs to the REST API or WebDAV
// namespaces, which must never fall through to the web UI.
func IsBackendPrefix(urlPath string) bool {
	return urlPath == "/api" ||
		strings.HasPrefix(urlPath, "/api/") ||
		urlPath == "/dav" ||
		strings.HasPrefix(urlPath, "/dav/")
}

// CanServeWhileInitializing reports whether r can be answered by the embedded
// UI before storage reconciliation finishes, allowing the browser to load the
// SPA and render its initialization retry screen while /api/* and /dav/* still
// report HTTP 503 initializing.
func CanServeWhileInitializing(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	return !IsBackendPrefix(r.URL.Path)
}

var defaultHandler = mustDefaultHandler()

func mustDefaultHandler() http.Handler {
	sub, err := fs.Sub(embeddedDist, "dist")
	if err != nil {
		panic("web: missing embedded dist directory: " + err.Error())
	}
	h, err := NewHandler(sub)
	if err != nil {
		panic("web: invalid embedded dist directory: " + err.Error())
	}
	return h
}

// Handler returns the HTTP handler backed by the compiled-in dist directory.
func Handler() http.Handler {
	return defaultHandler
}

// NewHandler constructs a static and SPA deep-link handler over fsys, which
// must contain at least index.html at its root.
func NewHandler(fsys fs.FS) (http.Handler, error) {
	indexBytes, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		return nil, err
	}
	indexETag := computeETag(indexBytes)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		urlPath := r.URL.Path
		if IsBackendPrefix(urlPath) {
			http.NotFound(w, r)
			return
		}

		// 1. Known SPA routes (and /index.html) serve index.html with revalidation caching.
		if IsKnownPage(urlPath) || urlPath == "/index.html" {
			if !allowReadMethod(w, r) {
				return
			}
			serveBytes(w, r, "index.html", indexBytes, indexETag, "no-cache")
			return
		}

		// 2. Exact static asset lookup inside fsys. Directories and missing files return 404.
		if !strings.HasPrefix(urlPath, "/") || strings.HasSuffix(urlPath, "/") || strings.Contains(urlPath, `\`) {
			http.NotFound(w, r)
			return
		}
		rel := strings.TrimPrefix(urlPath, "/")
		if rel == "" || !fs.ValidPath(rel) {
			http.NotFound(w, r)
			return
		}

		file, err := fsys.Open(rel)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()

		info, err := file.Stat()
		if err != nil || info.IsDir() || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}

		if !allowReadMethod(w, r) {
			return
		}

		data, err := io.ReadAll(file)
		if err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return
		}

		cachePolicy := "no-cache"
		if strings.HasPrefix(rel, "assets/") {
			cachePolicy = "public, max-age=31536000, immutable"
		}
		serveBytes(w, r, rel, data, computeETag(data), cachePolicy)
	}), nil
}

func allowReadMethod(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	w.Header().Set("Allow", "GET, HEAD")
	http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	return false
}

func serveBytes(w http.ResponseWriter, r *http.Request, name string, content []byte, etag, cacheControl string) {
	w.Header().Set("Content-Type", contentTypeByName(name))
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("ETag", etag)
	w.Header().Set("X-Content-Type-Options", "nosniff")

	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.Copy(w, bytes.NewReader(content))
}

func computeETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

func etagMatches(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" {
		return false
	}
	for _, part := range strings.Split(ifNoneMatch, ",") {
		candidate := strings.TrimSpace(part)
		if candidate == "*" || strings.TrimPrefix(candidate, "W/") == etag {
			return true
		}
	}
	return false
}

// contentTypeByName avoids relying on /etc/mime.types, which does not exist in
// the production scratch container image.
func contentTypeByName(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".json", ".map":
		return "application/json; charset=utf-8"
	case ".ico":
		return "image/x-icon"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".wasm":
		return "application/wasm"
	default:
		return "application/octet-stream"
	}
}

var _ = errors.New
