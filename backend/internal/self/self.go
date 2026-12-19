// Package self serves endpoints an ordinary signed-in account uses on itself:
// its own quota, its own DAV credential. Nothing here requires an administrator.
//
// It depends on package auth only for identity, and on httpx for the envelope.
// That it fits in one small package without importing anything from package
// admin is the point of the earlier split: the two audiences share the session
// layer and nothing else.
package self

import (
	"context"
	"errors"
	"net/http"
	"time"

	"self-sync-webdav/backend/internal/auth"
	"self-sync-webdav/backend/internal/httpguard"
	"self-sync-webdav/backend/internal/httpx"
	"self-sync-webdav/backend/internal/repository"
	"self-sync-webdav/backend/internal/storage"
)

// Accounts is the account store surface an account needs about itself.
type Accounts interface {
	LatestQuota(context.Context, int64) (*repository.QuotaRequest, error)
	LastTransfer(context.Context, int64) (*repository.Transfer, error)
	SubmitQuota(context.Context, int64, int64, string) error
	UserByID(ctx context.Context, id int64) (repository.UserSummary, error)
	ActiveSessionCount(ctx context.Context, id int64) (int, error)
	Rotate(ctx context.Context, id int64, hash string, reset bool) error
}

// Usage reports the live storage counters the store maintains.
type Usage func() storage.UsageSnapshot

// Issuer generates a DAV credential and returns its plaintext and hash.
type Issuer func() (password, hash string, err error)

// maintenanceRetryAfter asks a client to retry shortly after a backup window. It
// matches the value the administrator and DAV paths return.
const maintenanceRetryAfter = 30 * time.Second

type WriteGate interface {
	MaintenanceState() storage.GateState
	AdmitWrite(context.Context) (context.Context, func(), error)
}

// API serves the self-service routes.
type API struct {
	accounts Accounts
	usage    Usage
	issue    Issuer
	// gate keeps credential changes in the set of writes a backup must drain.
	gate WriteGate
	// guard bounds bcrypt work. A self-service rotation costs one hash, so without
	// it a signed-in account could spawn concurrent requests and exhaust CPU,
	// bypassing the protection the login and DAV paths share.
	guard *httpguard.Guard
}

// New builds the self-service API.
func New(accounts Accounts, usage Usage, issue Issuer, gate WriteGate, guard *httpguard.Guard) *API {
	return &API{accounts: accounts, usage: usage, issue: issue, gate: gate, guard: guard}
}

// Mount registers the self-service routes behind the session check. Require,
// not RequireAdmin: any signed-in account may reach these.
func (a *API) Mount(mux *http.ServeMux, middleware auth.Middleware) {
	mux.HandleFunc("POST /api/v1/me/quota-requests", middleware.Require(a.submitQuota))
	mux.HandleFunc("GET /api/v1/me", middleware.Require(a.profile))
	mux.HandleFunc("POST /api/v1/me/dav-password", middleware.Require(a.rotateDAVPassword))
}

type profileResponse struct {
	QuotaRequest *repository.QuotaRequest `json:"quota_request"`
	LastTransfer *repository.Transfer     `json:"last_transfer"`
	ID           int64                    `json:"id"`
	Username     string                   `json:"username"`
	Role         string                   `json:"role"`
	// QuotaBytes is the limit uploads are actually checked against, taken from
	// storage so it reflects a quota an administrator changed at runtime.
	QuotaBytes     uint64 `json:"quota_bytes"`
	UsedBytes      uint64 `json:"used_bytes"`
	RemainingBytes uint64 `json:"remaining_bytes"`
	HasWebLogin    bool   `json:"has_web_login"`
	HasDAVPassword bool   `json:"has_dav_password"`
	// Sessions counts this account's live sessions, so the UI can show
	// "signed in on N devices".
	Sessions int `json:"sessions"`
	// DavURL is the WebDAV base path Zotero is configured with. The client
	// appends "zotero/" itself, so this value must not include it.
	DavURL string `json:"dav_url"`
}

// profile reports the caller's own account. Usage comes from the storage
// snapshot rather than the users.used_bytes cache, so the number matches what the
// administrator dashboard shows for the same account.
func (a *API) profile(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.From(r.Context())
	if !ok {
		httpx.Reply(w, http.StatusUnauthorized, "请先登录", nil)
		return
	}
	account, err := a.accounts.UserByID(r.Context(), principal.ID)
	if err != nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "账号读取失败", nil)
		return
	}
	sessions, err := a.accounts.ActiveSessionCount(r.Context(), principal.ID)
	if err != nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "会话读取失败", nil)
		return
	}

	q, err := a.accounts.LatestQuota(r.Context(), principal.ID)
	if err != nil {
		httpx.Reply(w, 503, "扩容申请读取失败", nil)
		return
	}
	t, err := a.accounts.LastTransfer(r.Context(), principal.ID)
	if err != nil {
		httpx.Reply(w, 503, "传输记录读取失败", nil)
		return
	}
	response := profileResponse{QuotaRequest: q, LastTransfer: t,
		ID:             account.ID,
		Username:       account.Username,
		Role:           account.Role,
		QuotaBytes:     account.QuotaBytes,
		RemainingBytes: remaining(account.QuotaBytes, 0),
		HasWebLogin:    account.HasWebLogin,
		HasDAVPassword: account.HasDAVPassword,
		Sessions:       sessions,
		DavURL:         "/dav/" + account.Username + "/",
	}
	if a.usage != nil {
		for _, measured := range a.usage().Accounts {
			if measured.Username != account.Username {
				continue
			}
			response.UsedBytes = measured.UsedBytes
			response.QuotaBytes = measured.QuotaBytes
			response.RemainingBytes = remaining(measured.QuotaBytes, measured.UsedBytes)
			break
		}
	}
	httpx.Reply(w, http.StatusOK, "ok", response)
}

// rotateDAVPassword issues a fresh DAV credential for the caller.
//
// A DAV credential may be replaced at will, because rotation only ever narrows
// access: the previous password stops working immediately. Rotating the web
// password is different — it ends sessions, which is why it stays an
// administrator action.
func (a *API) rotateDAVPassword(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.From(r.Context())
	if !ok {
		httpx.Reply(w, http.StatusUnauthorized, "请先登录", nil)
		return
	}
	if a.gate != nil && a.gate.MaintenanceState() != storage.StateActive {
		maintenanceResponse(w)
		return
	}
	if a.issue == nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "凭据服务未就绪", nil)
		return
	}
	// Bound the bcrypt work before doing it. Peers that cannot get a slot are told
	// to retry, exactly as the login path does, so one account cannot starve the
	// shared verifier.
	if a.guard != nil && !a.guard.TryStartPasswordCheck() {
		httpguard.SetRetryAfter(w, time.Second)
		httpx.Reply(w, http.StatusServiceUnavailable, "密码校验暂不可用，请稍后重试", nil)
		return
	}
	password, hash, err := a.issue()
	if a.guard != nil {
		a.guard.FinishPasswordCheck()
	}
	if err != nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "密码生成失败", nil)
		return
	}
	err = a.saveDAVPassword(r.Context(), principal.ID, hash)
	if errors.Is(err, storage.ErrMaintenance) {
		maintenanceResponse(w)
		return
	}
	if err != nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "密码保存失败", nil)
		return
	}
	httpx.Reply(w, http.StatusOK, "ok", map[string]string{
		// Returned once; never stored in plaintext or logged.
		"dav_password": password,
		"dav_url":      "/dav/" + principal.Username + "/",
	})
}

func (a *API) saveDAVPassword(ctx context.Context, id int64, hash string) error {
	if a.gate != nil {
		writeCtx, leave, err := a.gate.AdmitWrite(ctx)
		if err != nil {
			return err
		}
		defer leave()
		ctx = writeCtx
	}
	err := a.accounts.Rotate(ctx, id, hash, true)
	if errors.Is(err, repository.ErrCredentialState) {
		return a.accounts.Rotate(ctx, id, hash, false)
	}
	return err
}

func maintenanceResponse(w http.ResponseWriter) {
	httpguard.SetRetryAfter(w, maintenanceRetryAfter)
	httpx.Reply(w, http.StatusServiceUnavailable, "维护中，暂时不接受凭据变更", nil)
}

func remaining(quota, used uint64) uint64 {
	if used >= quota {
		return 0
	}
	return quota - used
}
