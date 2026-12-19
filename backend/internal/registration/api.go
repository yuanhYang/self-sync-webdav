package registration

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"net/textproto"
	"strings"
	"time"

	"self-sync-webdav/backend/internal/auth"
	"self-sync-webdav/backend/internal/credential"
	"self-sync-webdav/backend/internal/httpguard"
	"self-sync-webdav/backend/internal/httpx"
	"self-sync-webdav/backend/internal/repository"
	"self-sync-webdav/backend/internal/storage"
)

const DefaultQuotaBytes = 2_000_000_000

type API struct {
	accounts *repository.Accounts
	store    *storage.Store
	guard    *httpguard.Guard
	send     Sender
	quota    int64
	codes    challenges
}

func New(accounts *repository.Accounts, store *storage.Store, guard *httpguard.Guard, sender Sender, quota int64) *API {
	return &API{
		accounts: accounts, store: store, guard: guard, send: sender, quota: quota,
		codes: challenges{entries: make(map[string]*challenge)},
	}
}

func (a *API) Mount(mux *http.ServeMux, middleware auth.Middleware) {
	mux.HandleFunc("GET /api/v1/auth/registration", a.status)
	mux.HandleFunc("POST /api/v1/auth/registration/code", a.publicWrite(a.sendCode))
	mux.HandleFunc("POST /api/v1/auth/register", a.publicWrite(a.register))

	mux.HandleFunc("POST /api/v1/auth/password-reset/code", a.publicWrite(a.sendResetCode))
	mux.HandleFunc("POST /api/v1/auth/password-reset", a.publicWrite(a.resetPassword))

	admin := middleware.RequireAdmin
	mux.HandleFunc("GET /api/v1/admin/registration", admin(a.settings))
	mux.HandleFunc("PATCH /api/v1/admin/registration", admin(a.adminWrite(a.updateSettings)))
	mux.HandleFunc("POST /api/v1/admin/registration/invites", admin(a.adminWrite(a.createInvite)))
	mux.HandleFunc("DELETE /api/v1/admin/registration/invites/{id}", admin(a.adminWrite(a.revokeInvite)))
}

func (a *API) publicWrite(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if a.send == nil {
			unavailable(w, "邮箱验证服务未配置，请联系管理员")
			return
		}
		if a.store.MaintenanceState() != storage.StateActive {
			maintenanceResponse(w)
			return
		}
		if retry := a.guard.Registration.RetryAfter(a.guard.ClientIP(r)); retry > 0 {
			limited(w, retry, "请求过于频繁，请稍后重试")
			return
		}
		next(w, r)
	}
}

type status struct {
	Enabled        bool `json:"enabled"`
	InviteRequired bool `json:"invite_required"`
}

func (a *API) readStatus(ctx context.Context) (status, error) {
	required, err := a.accounts.RegistrationInviteRequired(ctx)
	return status{Enabled: a.send != nil, InviteRequired: required}, err
}

func (a *API) status(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	config, err := a.readStatus(r.Context())
	if err != nil {
		unavailable(w, "注册设置暂不可用")
		return
	}
	httpx.Reply(w, http.StatusOK, "ok", config)
}

type emailForm struct {
	Email      string `json:"email"`
	InviteCode string `json:"invite_code"`
}

func (a *API) sendCode(w http.ResponseWriter, r *http.Request) {
	var form emailForm
	if !decode(w, r, &form) {
		return
	}
	email, _, ok := a.validateEmailAndInvite(w, r, form)
	if !ok {
		return
	}
	entry, retry := a.codes.startSend(email, time.Now(), a.guard.RegistrationMailRetryAfter)
	if entry == nil {
		limited(w, retry, "请稍后再发送验证码")
		return
	}
	if !a.deliverCode(r.Context(), entry, email, signupMail) {
		httpguard.SetRetryAfter(w, resendWait)
		unavailable(w, "验证码发送失败，请稍后重试")
		return
	}
	replyCodeAccepted(w)
}

func replyCodeAccepted(w http.ResponseWriter) {
	httpx.Reply(w, http.StatusOK, "ok", map[string]int{"retry_after_seconds": int(resendWait / time.Second)})
}

func (a *API) deliverCode(ctx context.Context, entry *challenge, email string, purpose mailPurpose) bool {
	number, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		a.codes.finishSend(entry, "")
		return false
	}
	code := fmt.Sprintf("%06d", number.Int64())
	if err := a.send(ctx, email, code, purpose); err != nil {
		a.codes.finishSend(entry, "")
		// SMTP reply text can include addresses. Log only the numeric status.
		var reply *textproto.Error
		var smtpStatus int
		if errors.As(err, &reply) {
			smtpStatus = reply.Code
		}
		slog.Warn("verification email delivery failed", "purpose", purpose, "smtp_status", smtpStatus, "error_type", fmt.Sprintf("%T", err))
		return false
	}
	a.codes.finishSend(entry, code)
	return true
}

type registerForm struct {
	emailForm
	Username string `json:"username"`
	Password string `json:"password"`
	Code     string `json:"code"`
}

func (a *API) register(w http.ResponseWriter, r *http.Request) {
	var form registerForm
	if !decode(w, r, &form) {
		return
	}
	if !storage.ValidAccountName(form.Username) {
		httpx.Reply(w, http.StatusBadRequest, "用户名需以小写字母或数字开头，可含下划线与连字符，最长 64 字节", nil)
		return
	}
	if len(form.Password) < 12 || len(form.Password) > 72 {
		httpx.Reply(w, http.StatusBadRequest, "网页密码需为 12 到 72 字节", nil)
		return
	}
	email, digest, ok := a.validateEmailAndInvite(w, r, form.emailForm)
	if !ok {
		return
	}
	entry, busy := a.codes.claim(email, form.Code, time.Now())
	if busy {
		limited(w, time.Second, "该邮箱正在处理注册请求，请稍后重试")
		return
	}
	if entry == nil {
		httpx.Reply(w, http.StatusBadRequest, "邮箱验证码无效、已过期或尝试次数已用尽，请检查或重新发送", nil)
		return
	}
	consume := false
	defer func() { a.codes.finishClaim(entry, consume) }()

	if !a.guard.TryStartPasswordCheck() {
		httpguard.SetRetryAfter(w, time.Second)
		unavailable(w, "密码校验暂不可用，请稍后重试")
		return
	}
	hash, err := credential.Hash(form.Password)
	a.guard.FinishPasswordCheck()
	if err != nil {
		unavailable(w, "密码生成失败")
		return
	}

	ctx, leave, err := a.store.AdmitWrite(r.Context())
	if err != nil {
		maintenanceResponse(w)
		return
	}
	defer leave()
	// Once admitted, finish both account writes even if the client disconnects.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := a.store.CheckNewAccountPath(form.Username); err != nil {
		if errors.Is(err, storage.ErrAccountExists) {
			writeRegistrationError(w, repository.ErrRegistrationConflict)
			return
		}
		unavailable(w, "无法检查账号存储，请稍后重试")
		return
	}
	id, err := a.accounts.RegisterUser(ctx, repository.CreateUserParams{
		Username: form.Username, WebHash: hash, Quota: a.quota,
	}, email, digest)
	if err != nil {
		writeRegistrationError(w, err)
		return
	}
	if err := a.store.AddNewAccount(ctx, form.Username, uint64(a.quota)); err != nil {
		rollbackCtx, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer done()
		if err := a.accounts.DeleteUserRow(rollbackCtx, id); err != nil {
			consume = true
			slog.Error("registration account rollback failed", "user_id", id)
			unavailable(w, "账号初始化未完成，请联系管理员")
			return
		}
		if errors.Is(err, storage.ErrAccountExists) {
			writeRegistrationError(w, repository.ErrRegistrationConflict)
			return
		}
		unavailable(w, "无法初始化账号存储，请稍后重试")
		return
	}
	consume = true
	httpx.Reply(w, http.StatusCreated, "ok", nil)
}

func (a *API) validateEmailAndInvite(w http.ResponseWriter, r *http.Request, form emailForm) (string, []byte, bool) {
	email := normalizedEmail(form.Email)
	if email == "" {
		httpx.Reply(w, http.StatusBadRequest, "请输入有效的邮箱地址", nil)
		return "", nil, false
	}
	var digest []byte
	if invite := strings.TrimSpace(form.InviteCode); invite != "" {
		raw, err := base64.RawURLEncoding.Strict().DecodeString(invite)
		if err != nil || len(raw) != 24 || len(invite) != 32 {
			writeRegistrationError(w, repository.ErrInvalidInvite)
			return "", nil, false
		}
		sum := sha256.Sum256([]byte(invite))
		digest = sum[:]
	}
	// Gate both sending and verification attempts. RegisterUser checks again
	// in the transaction that consumes the invite.
	if err := a.checkInvite(r.Context(), digest); err != nil {
		writeRegistrationError(w, err)
		return "", nil, false
	}
	return email, digest, true
}

func (a *API) checkInvite(ctx context.Context, digest []byte) error {
	if len(digest) > 0 {
		valid, err := a.accounts.AvailableRegistrationInvite(ctx, digest)
		if err == nil && !valid {
			return repository.ErrInvalidInvite
		}
		return err
	}
	required, err := a.accounts.RegistrationInviteRequired(ctx)
	if err == nil && required {
		return repository.ErrInviteRequired
	}
	return err
}

func writeRegistrationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, repository.ErrInviteRequired):
		httpx.Reply(w, http.StatusBadRequest, "当前注册需要邀请码", nil)
	case errors.Is(err, repository.ErrInvalidInvite):
		httpx.Reply(w, http.StatusBadRequest, "邀请码无效、已过期或已使用", nil)
	case errors.Is(err, repository.ErrRegistrationConflict):
		httpx.Reply(w, http.StatusConflict, "用户名或邮箱已被使用", nil)
	default:
		unavailable(w, "注册服务暂不可用，请稍后重试")
	}
}

func decode(w http.ResponseWriter, r *http.Request, target any) bool {
	if err := httpx.DecodeJSON(w, r, 4096, target); err != nil {
		httpx.Reply(w, http.StatusBadRequest, "请求参数无效", nil)
		return false
	}
	return true
}

func limited(w http.ResponseWriter, retry time.Duration, message string) {
	httpguard.SetRetryAfter(w, retry)
	httpx.Reply(w, http.StatusTooManyRequests, message, nil)
}

func maintenanceResponse(w http.ResponseWriter) {
	httpguard.SetRetryAfter(w, 30*time.Second)
	unavailable(w, "维护中，暂时不接受写入")
}

func unavailable(w http.ResponseWriter, message string) {
	httpx.Reply(w, http.StatusServiceUnavailable, message, nil)
}

func normalizedEmail(raw string) string {
	email := strings.TrimSpace(raw)
	if !validEmail(email) {
		return ""
	}
	domainStart := strings.LastIndexByte(email, '@') + 1
	return email[:domainStart] + strings.ToLower(email[domainStart:])
}
