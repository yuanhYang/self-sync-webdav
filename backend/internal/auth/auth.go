// Package auth owns sessions: login, logout, and the identity middleware other
// API packages build on.
//
// It deliberately knows nothing about accounts administration, storage or the
// audit log. Those live in package admin, which imports this one. Keeping the
// dependency one-way means a new ordinary-user endpoint can attach to
// Middleware.Require without touching administrator code.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"golang.org/x/crypto/bcrypt"

	"self-sync-webdav/backend/internal/httpguard"
	"self-sync-webdav/backend/internal/httpx"
	"self-sync-webdav/backend/internal/repository"
)

// CookieName is the session cookie. The __Host- prefix binds it to the exact
// origin, requires Secure, and forbids a Domain attribute.
const CookieName = "__Host-zotero-session"

// Lifetime is how long a session stays valid.
const Lifetime = 8 * time.Hour

// dummyHash is compared against when an account does not exist or has no web
// password, so those paths cost the same bcrypt time as a wrong password and do
// not disclose account existence through timing.
const dummyHash = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

// Service is the account store the session layer needs.
type Service interface {
	WebLogin(ctx context.Context, name string) (int64, string, error)
	SaveSession(ctx context.Context, id int64, digest []byte, expires int64) error
	SessionPrincipal(ctx context.Context, digest []byte) (repository.Principal, error)
	DeleteSession(ctx context.Context, digest []byte) error
}

// Middleware resolves sessions and enforces roles.
type Middleware struct {
	Accounts Service
}

// principalKey carries the authenticated identity through the request context.
type principalKey struct{}

// From returns the identity attached by Require.
func From(ctx context.Context) (repository.Principal, bool) {
	principal, ok := ctx.Value(principalKey{}).(repository.Principal)
	return principal, ok
}

// Require resolves the session cookie and attaches the caller to the context.
func (m Middleware) Require(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(CookieName)
		if err != nil || cookie.Value == "" {
			httpx.Reply(w, http.StatusUnauthorized, "请先登录", nil)
			return
		}
		digest := sha256.Sum256([]byte(cookie.Value))
		principal, err := m.Accounts.SessionPrincipal(r.Context(), digest[:])
		if errors.Is(err, sql.ErrNoRows) {
			httpx.Reply(w, http.StatusUnauthorized, "请重新登录", nil)
			return
		}
		if err != nil {
			httpx.Reply(w, http.StatusServiceUnavailable, "账号服务暂不可用", nil)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, principal)))
	}
}

// RequireAdmin layers the role check on top of Require.
func (m Middleware) RequireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return m.Require(func(w http.ResponseWriter, r *http.Request) {
		principal, ok := From(r.Context())
		if !ok || !principal.IsAdmin() {
			httpx.Reply(w, http.StatusForbidden, "需要管理员权限", nil)
			return
		}
		next(w, r)
	})
}

// Handlers serves login and logout.
type Handlers struct {
	Accounts Service
	Guard    *httpguard.Guard
}

// Mount registers the public session routes.
func (h Handlers) Mount(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/auth/login", h.Login)
	mux.HandleFunc("POST /api/v1/auth/logout", h.Logout)
}

type loginForm struct {
	Username string
	Password string
}

// Login checks the credentials and issues a session cookie.
func (h Handlers) Login(w http.ResponseWriter, r *http.Request) {
	// Throttle before any work so a flood cannot reach bcrypt at all.
	if h.Guard != nil {
		if retry := h.Guard.Login.RetryAfter(h.Guard.ClientIP(r)); retry > 0 {
			httpguard.SetRetryAfter(w, retry)
			httpx.Reply(w, http.StatusTooManyRequests, "登录请求过多，请稍后重试", nil)
			return
		}
	}

	var form loginForm
	if err := httpx.DecodeJSON(w, r, 4096, &form); err != nil || len(form.Password) > 72 || form.Password == "" {
		httpx.Reply(w, http.StatusBadRequest, "登录参数无效", nil)
		return
	}

	id, hash, err := h.Accounts.WebLogin(r.Context(), form.Username)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		httpx.Reply(w, http.StatusServiceUnavailable, "账号服务暂不可用", nil)
		return
	}
	// An account without a web password, or one that does not exist, still pays
	// for one bcrypt comparison and then fails.
	enabled := err == nil && hash != ""
	if !enabled {
		hash = dummyHash
	}

	if h.Guard != nil && !h.Guard.TryStartPasswordCheck() {
		httpguard.SetRetryAfter(w, time.Second)
		httpx.Reply(w, http.StatusServiceUnavailable, "密码校验暂不可用，请稍后重试", nil)
		return
	}
	valid := bcrypt.CompareHashAndPassword([]byte(hash), []byte(form.Password)) == nil
	if h.Guard != nil {
		h.Guard.FinishPasswordCheck()
	}
	if !valid || !enabled {
		httpx.Reply(w, http.StatusUnauthorized, "用户名或密码有误", nil)
		return
	}

	token := rand.Text()
	digest := sha256.Sum256([]byte(token))
	expires := time.Now().Add(Lifetime)
	if err := h.Accounts.SaveSession(r.Context(), id, digest[:], expires.Unix()); err != nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "登录会话暂不可用", nil)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
		Expires:  expires.UTC(),
	})
	httpx.Reply(w, http.StatusOK, "ok", map[string]int64{"user_id": id})
}

// Logout deletes the session and clears the cookie. It is idempotent: a request
// without a live session still succeeds, so a client can always recover from a
// stale cookie.
func (h Handlers) Logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(CookieName); err == nil && cookie.Value != "" {
		digest := sha256.Sum256([]byte(cookie.Value))
		if err := h.Accounts.DeleteSession(r.Context(), digest[:]); err != nil {
			httpx.Reply(w, http.StatusServiceUnavailable, "登出失败", nil)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	httpx.Reply(w, http.StatusOK, "ok", nil)
}

// GuardHTTPS wraps the whole API so it is only reachable over TLS, and applies
// the cross-origin protection that rejects a state-changing request issued by
// another site.
//
// The CSRF wrapper belongs here rather than at each mount point: it has to cover
// every /api/v1 route, and putting it at one place is what keeps it from being
// dropped when a new route group is added.
//
// A nil guard is treated as "not behind a proxy and not TLS", which refuses the
// request rather than silently skipping the check.
//
// The cross-origin handler is given a deny handler so its refusal is an envelope
// like every other answer. The standard one writes plain text, which a client
// parsing { code, message, data } cannot read.
func GuardHTTPS(guard *httpguard.Guard, next http.Handler) http.Handler {
	protection := http.NewCrossOriginProtection()
	protection.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.Reply(w, http.StatusForbidden, "跨站请求被拒绝", nil)
	}))
	protected := protection.Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if guard == nil || !guard.IsHTTPS(r) {
			httpx.Reply(w, http.StatusForbidden, "账号操作需要 HTTPS", nil)
			return
		}
		protected.ServeHTTP(w, r)
	})
}
