package dav

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/webdav"

	"self-sync-webdav/backend/internal/audit"
	"self-sync-webdav/backend/internal/httpguard"
	"self-sync-webdav/backend/internal/storage"
)

// maintenanceRetryAfter asks a client to retry shortly after a backup window.
const maintenanceRetryAfter = 30 * time.Second

type endpoint struct {
	*webdav.Handler
	credential verifiedPassword
}

// endpoints builds and caches one WebDAV handler per account on first use, so an
// account added at runtime works without restarting the service.
type endpoints struct {
	mu     sync.RWMutex
	byName map[string]*endpoint
	store  *storage.Store
}

func newEndpoints(store *storage.Store) *endpoints {
	return &endpoints{byName: make(map[string]*endpoint), store: store}
}

// get returns the endpoint for owner. It only creates one after the caller has
// proven the account exists and is active, so an unauthenticated request cannot
// grow the map.
func (e *endpoints) get(owner string) *endpoint {
	e.mu.RLock()
	found := e.byName[owner]
	e.mu.RUnlock()
	if found != nil {
		return found
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if existing := e.byName[owner]; existing != nil {
		return existing
	}
	created := &endpoint{Handler: &webdav.Handler{
		Prefix:     "/dav/" + owner,
		FileSystem: accountFS{owner: owner, store: e.store},
		LockSystem: webdav.NewMemLS(),
	}}
	e.byName[owner] = created
	return created
}

// New serves authenticated, quota-limited WebDAV requests.
//
// Accounts are no longer enumerated up front: lookup resolves the credential on
// every request, so a disabled account is refused immediately and a new one is
// served after its first successful credential check.
func New(store *storage.Store, maxUploadBytes int64, lookup func(context.Context, string) (string, error), guard *httpguard.Guard, record func(context.Context, audit.SyncEvent) error) http.Handler {
	if guard == nil {
		guard = httpguard.New(false)
	}
	var key [sha256.Size]byte
	rand.Read(key[:])
	registry := newEndpoints(store)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ip := guard.ClientIP(r)
		response := &syncResponse{ResponseWriter: w}
		w = response
		var authenticatedUser string
		defer func() { response.log(r, authenticatedUser, ip, start, record) }()
		if retry := guard.DAV.RetryAfter(ip); retry > 0 {
			retryAuthentication(w, http.StatusTooManyRequests, retry)
			return
		}
		owner, tail, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/dav/"), "/")
		response.clientScope = auditScope(w, r, key[:], owner)
		user, password, basic := r.BasicAuth()
		var account *endpoint
		var valid bool
		// The account must be named by the path, carry the matching Basic Auth
		// user, and have an active credential. lookup enforces is_active, so a
		// disabled account is rejected before any cached verification is reached.
		if basic && user == owner && len(password) <= 72 && storage.ValidName(owner) {
			hash, err := lookup(r.Context(), owner)
			var retry time.Duration
			if err == nil {
				account = registry.get(owner)
				valid, retry, err = account.credential.verify(r.Context(), &key, guard, ip, hash, password)
			}
			switch {
			case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
				response.uploadAborted = true
				http.Error(w, "Authentication interrupted", http.StatusRequestTimeout)
				return
			case errors.Is(err, errPasswordCheckBusy):
				retryAuthentication(w, http.StatusServiceUnavailable, time.Second)
				return
			case err != nil && !errors.Is(err, sql.ErrNoRows):
				http.Error(w, "Credential store unavailable", http.StatusServiceUnavailable)
				return
			case retry > 0:
				retryAuthentication(w, http.StatusTooManyRequests, retry)
				return
			}
		}
		if !valid {
			response.authResult = "missing"
			if len(r.Header.Values("Authorization")) > 0 {
				response.authResult = "rejected"
			}
			w.Header().Set("WWW-Authenticate", `Basic realm="Zotero WebDAV", charset="UTF-8"`)
			http.Error(w, "Authentication required", http.StatusUnauthorized)
			return
		}
		// Attribute the request from here on. A caller with valid credentials who
		// probes a malformed or traversal path is still that caller, and the
		// rejection belongs in the audit trail.
		authenticatedUser = owner
		response.authResult = "accepted"

		collection := tail == "zotero" || tail == "zotero/"
		home := tail == ""
		name, attachment := strings.CutPrefix(tail, "zotero/")
		attachment = attachment && storage.ValidName(name)
		if strings.Contains(strings.ToLower(r.URL.EscapedPath()), "%2f") || !(home || collection || attachment) {
			http.NotFound(w, r)
			return
		}

		var allow string
		switch {
		case home:
			allow = "OPTIONS, PROPFIND"
		case collection:
			allow = "OPTIONS, PROPFIND, MKCOL"
		default:
			allow = "OPTIONS, PROPFIND, HEAD, GET, PUT, DELETE"
		}
		switch r.Method {
		case "OPTIONS":
			w.Header().Set("DAV", "1")
			w.Header().Set("Allow", allow)
			w.WriteHeader(http.StatusOK)
		case "PROPFIND":
			switch r.Header.Get("Depth") {
			case "":
				// x/net/webdav defaults a missing Depth to infinity.
				r = r.Clone(r.Context())
				r.Header.Set("Depth", "0")
				fallthrough
			case "0", "1":
				account.ServeHTTP(w, r)
			default:
				http.Error(w, "Only finite depth is supported", http.StatusForbidden)
			}
		case "MKCOL":
			if !collection {
				methodNotAllowed(w, allow)
				return
			}
			// MKCOL and DELETE are served by x/net/webdav, which turns any error
			// from the filesystem into 500. A maintenance window is not a server
			// fault, so refuse here with 503 and Retry-After before handing over.
			serveDAVWrite(w, r, store, account)
		case "HEAD", "GET":
			if !attachment {
				methodNotAllowed(w, allow)
				return
			}
			account.ServeHTTP(w, r)
		case "DELETE":
			if !attachment {
				methodNotAllowed(w, allow)
				return
			}
			serveDAVWrite(w, r, store, account)
		case "PUT":
			if !attachment {
				methodNotAllowed(w, allow)
				return
			}
			put(response, r, store, owner, name, maxUploadBytes)
		default:
			methodNotAllowed(w, allow)
		}
	})
}

func serveDAVWrite(w http.ResponseWriter, r *http.Request, store *storage.Store, next http.Handler) {
	ctx, leave, err := store.AdmitWrite(r.Context())
	if err != nil {
		retryAuthentication(w, http.StatusServiceUnavailable, maintenanceRetryAfter)
		return
	}
	defer leave()
	next.ServeHTTP(w, r.WithContext(ctx))
}

func retryAuthentication(w http.ResponseWriter, status int, retry time.Duration) {
	httpguard.SetRetryAfter(w, retry)
	http.Error(w, http.StatusText(status), status)
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
}

func put(w *syncResponse, r *http.Request, store *storage.Store, owner, name string, maxUploadBytes int64) {
	if r.Header.Get("If") != "" {
		http.Error(w, http.StatusText(http.StatusPreconditionFailed), http.StatusPreconditionFailed)
		return
	}
	if r.Header.Get("Content-Range") != "" {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	if r.ContentLength > maxUploadBytes {
		http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
		return
	}
	verify, err := prepareContentDigest(r)
	if err != nil {
		replyDigestFailure(w, err)
		return
	}
	body := http.MaxBytesReader(w.Unwrap(), r.Body, maxUploadBytes)
	defer body.Close()
	result, err := store.PutConditional(r.Context(), owner, name, body, r.ContentLength,
		storage.PutChecks{
			Previous: func(info fs.FileInfo) error { return checkPutPreconditions(r, info) },
			Digest:   verify,
		})
	if err != nil {
		status := http.StatusInternalServerError
		var limitErr *http.MaxBytesError
		switch {
		case errors.Is(err, errDigestFormat), errors.Is(err, errDigestMismatch):
			replyDigestFailure(w, err)
			return
		case errors.Is(err, storage.ErrUploadIntegrity):
			w.storageReason = stagedDigestMismatch
			http.Error(w, "Staged attachment integrity check failed", http.StatusInternalServerError)
			return
		case errors.Is(err, storage.ErrRecoveryRequired):
			status = http.StatusServiceUnavailable
		case errors.Is(err, storage.ErrMaintenance):
			// A backup is in progress. Retry-After tells Zotero to come back
			// rather than treating this as a permanent failure.
			httpguard.SetRetryAfter(w, maintenanceRetryAfter)
			status = http.StatusServiceUnavailable
		case errors.Is(err, storage.ErrQuota), errors.Is(err, syscall.ENOSPC):
			status = http.StatusInsufficientStorage
			switch {
			case errors.Is(err, storage.ErrAccountQuota):
				w.storageReason = "account_quota"
			case errors.Is(err, storage.ErrGlobalQuota):
				w.storageReason = "global_quota"
			case errors.Is(err, storage.ErrDiskReserve), errors.Is(err, syscall.ENOSPC):
				w.storageReason = "disk_space"
			}
		case errors.Is(err, errPrecondition):
			status = http.StatusPreconditionFailed
		case errors.Is(err, os.ErrDeadlineExceeded):
			w.uploadAborted = true
			status = http.StatusRequestTimeout
		case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, context.Canceled):
			w.uploadAborted = true
			status = http.StatusBadRequest
		case errors.Is(err, storage.ErrSize):
			status = http.StatusBadRequest
		case errors.As(err, &limitErr):
			status = http.StatusRequestEntityTooLarge
		case errors.Is(err, fs.ErrNotExist):
			status = http.StatusConflict
		case errors.Is(err, fs.ErrPermission), errors.Is(err, os.ErrInvalid):
			status = http.StatusForbidden
		}
		http.Error(w, http.StatusText(status), status)
		return
	}
	w.uploadSize = int64(result.Size)
	if tag := entityTag(result.Info); tag != "" {
		w.Header().Set("ETag", tag)
	}
	if result.Created {
		w.WriteHeader(http.StatusCreated)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
