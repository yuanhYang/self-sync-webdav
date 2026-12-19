package admin

// Account administration: create, patch, credential rotation, web password
// reset, and attachment reclamation.

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"self-sync-webdav/backend/internal/credential"
	"self-sync-webdav/backend/internal/httpguard"
	"self-sync-webdav/backend/internal/httpx"
	"self-sync-webdav/backend/internal/repository"
	"self-sync-webdav/backend/internal/storage"
)

type createUserRequest struct {
	Username    string `json:"username"`
	Role        string `json:"role"`
	QuotaBytes  *int64 `json:"quota_bytes"`
	WebPassword string `json:"web_password"`
}

func (a *API) createUser(w http.ResponseWriter, r *http.Request) {
	var form createUserRequest
	if err := httpx.DecodeJSON(w, r, 4096, &form); err != nil {
		httpx.Reply(w, http.StatusBadRequest, "请求参数无效", nil)
		return
	}
	if !storage.ValidAccountName(form.Username) {
		httpx.Reply(w, http.StatusBadRequest,
			"账号名需为小写字母或数字开头，可含下划线与连字符，最长 64 字节", nil)
		return
	}
	role := form.Role
	switch role {
	case "":
		role = "user"
	case "user", "admin":
	default:
		httpx.Reply(w, http.StatusBadRequest, "角色只能是 user 或 admin", nil)
		return
	}
	if form.QuotaBytes == nil || *form.QuotaBytes <= 0 {
		httpx.Reply(w, http.StatusBadRequest, "配额必须是正整数", nil)
		return
	}
	quota := *form.QuotaBytes
	if form.WebPassword != "" && (len(form.WebPassword) < 12 || len(form.WebPassword) > 72) {
		httpx.Reply(w, http.StatusBadRequest, "网页密码需为 12 到 72 字节", nil)
		return
	}
	// Refuse before touching the database: a missing store would otherwise leave
	// an account row that no directory backs.
	if a.store == nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "存储未就绪", nil)
		return
	}

	// An empty hash is the established marker for "no web login"; hashing a random
	// throwaway password would make the account look able to sign in.
	webHash := ""
	if form.WebPassword != "" {
		finish, ok := a.passwordSlot(w)
		if !ok {
			return
		}
		hash, err := credential.Hash(form.WebPassword)
		finish()
		if err != nil {
			httpx.Reply(w, http.StatusServiceUnavailable, "密码生成失败", nil)
			return
		}
		webHash = hash
	}

	ctx, leave := a.admit(w, r.Context())
	if leave == nil {
		return
	}
	id, status, message := a.createAccount(ctx, repository.CreateUserParams{
		Username: form.Username, Role: role, WebHash: webHash, Quota: quota,
	})
	leave()
	if status != http.StatusCreated {
		httpx.Reply(w, status, message, nil)
		return
	}

	// Same name as the field listUsers returns, so a client can reuse one
	// TypeScript type for both responses.
	httpx.Reply(w, http.StatusCreated, "ok", map[string]any{
		"id":            id,
		"username":      form.Username,
		"role":          role,
		"quota_bytes":   quota,
		"has_web_login": form.WebPassword != "",
	})
}

func (a *API) createAccount(ctx context.Context, params repository.CreateUserParams) (int64, int, string) {
	id, err := a.accounts.CreateUser(ctx, params)
	if errors.Is(err, repository.ErrUsernameExists) {
		return 0, http.StatusConflict, "账号名已被使用"
	}
	if err != nil {
		return 0, http.StatusServiceUnavailable, "账号创建失败"
	}
	if err := a.store.AddAccount(ctx, params.Username, uint64(params.Quota)); err != nil {
		// Finish compensation under the same maintenance hold even after disconnect.
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if rollbackErr := a.accounts.DeleteUserRow(rollbackCtx, id); rollbackErr != nil {
			return 0, http.StatusServiceUnavailable, "账号创建失败且回滚未完成，请人工检查"
		}
		if errors.Is(err, storage.ErrAccountExists) {
			return 0, http.StatusConflict, "账号目录已存在"
		}
		return 0, http.StatusServiceUnavailable, "账号目录创建失败"
	}
	return id, http.StatusCreated, "ok"
}

type patchUserRequest struct {
	QuotaBytes *int64 `json:"quota_bytes"`
	IsActive   *bool  `json:"is_active"`
}

func (a *API) patchUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var form patchUserRequest
	if err := httpx.DecodeJSON(w, r, 4096, &form); err != nil {
		httpx.Reply(w, http.StatusBadRequest, "请求参数无效", nil)
		return
	}
	if form.QuotaBytes == nil && form.IsActive == nil {
		httpx.Reply(w, http.StatusBadRequest, "没有需要更新的字段", nil)
		return
	}
	if form.QuotaBytes != nil && *form.QuotaBytes <= 0 {
		httpx.Reply(w, http.StatusBadRequest, "配额必须是正整数", nil)
		return
	}

	user, err := a.accounts.UserByID(r.Context(), id)
	if errors.Is(err, repository.ErrUserNotFound) {
		httpx.Reply(w, http.StatusNotFound, "账号不存在", nil)
		return
	}
	if err != nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "账号读取失败", nil)
		return
	}
	if a.store == nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "存储未就绪", nil)
		return
	}

	// Both fields travel in one UpdateUser call. Splitting them would let a
	// request that changes the quota and disables the last administrator commit
	// the quota before the guard rejects the disable.
	patch := repository.UserPatch{QuotaBytes: form.QuotaBytes, IsActive: form.IsActive}
	var limit *uint64
	if form.QuotaBytes != nil {
		value := uint64(*form.QuotaBytes)
		limit = &value
	}
	err = a.store.UpdateAccount(r.Context(), user.Username, limit,
		func(ctx context.Context) error { return a.accounts.UpdateUser(ctx, id, patch) })
	switch {
	case errors.Is(err, storage.ErrMaintenance):
		maintenanceResponse(w)
		return
	case errors.Is(err, storage.ErrQuotaBelowUsage):
		httpx.ReplyCode(w, http.StatusConflict, httpx.CodeQuotaBelowUsage,
			"配额不能小于当前已用空间", nil)
		return
	case errors.Is(err, repository.ErrLastActiveAdmin):
		httpx.Reply(w, http.StatusConflict, "不能停用最后一个启用中的管理员", nil)
		return
	case errors.Is(err, repository.ErrUserNotFound):
		httpx.Reply(w, http.StatusNotFound, "账号不存在", nil)
		return
	case err != nil:
		httpx.Reply(w, http.StatusServiceUnavailable, "账号更新失败", nil)
		return
	}

	updated, err := a.accounts.UserByID(r.Context(), id)
	if err != nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "账号读取失败", nil)
		return
	}
	httpx.Reply(w, http.StatusOK, "ok", map[string]any{
		"id":          updated.ID,
		"username":    updated.Username,
		"role":        updated.Role,
		"quota_bytes": updated.QuotaBytes,
		"is_active":   updated.IsActive,
	})
}

// passwordSlot bounds password hashing across account management and logins.
func (a *API) passwordSlot(w http.ResponseWriter) (func(), bool) {
	if a.guard == nil {
		return func() {}, true
	}
	if !a.guard.TryStartPasswordCheck() {
		httpguard.SetRetryAfter(w, time.Second)
		httpx.Reply(w, http.StatusServiceUnavailable, "密码校验暂不可用，请稍后重试", nil)
		return nil, false
	}
	return a.guard.FinishPasswordCheck, true
}

// rotate issues or resets the DAV credential, returning the new password once.
func (a *API) rotate(reset bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		user, err := a.accounts.UserByID(r.Context(), id)
		if errors.Is(err, repository.ErrUserNotFound) || (err == nil && !user.IsActive) {
			httpx.Reply(w, http.StatusNotFound, "账号不存在或已停用", nil)
			return
		}
		if err != nil {
			httpx.Reply(w, http.StatusServiceUnavailable, "账号读取失败", nil)
			return
		}
		finish, ok := a.passwordSlot(w)
		if !ok {
			return
		}
		password, hash, err := credential.Generate()
		finish()
		if err == nil {
			ctx, leave := a.admit(w, r.Context())
			if leave == nil {
				return
			}
			err = a.accounts.Rotate(ctx, id, hash, reset)
			leave()
		}
		switch {
		case errors.Is(err, repository.ErrUserNotFound):
			httpx.Reply(w, http.StatusNotFound, "账号不存在或已停用", nil)
		case errors.Is(err, repository.ErrCredentialState):
			httpx.Reply(w, http.StatusConflict, "当前密码状态与操作不符", nil)
		case err != nil:
			httpx.Reply(w, http.StatusServiceUnavailable, "密码保存失败", nil)
		default:
			httpx.Reply(w, http.StatusOK, "ok", map[string]string{"dav_password": password})
		}
	}
}

type resetWebPasswordRequest struct {
	// Password is optional; when empty the server generates one and returns it.
	Password string `json:"password"`
}

// resetWebPassword sets a new web login password and clears the account's
// sessions.
//
// Clearing sessions is the point: an operator resetting a password because an
// account may be compromised must not leave the attacker's cookie valid.
func (a *API) resetWebPassword(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var form resetWebPasswordRequest
	if err := httpx.DecodeJSON(w, r, 4096, &form); err != nil {
		httpx.Reply(w, http.StatusBadRequest, "请求参数无效", nil)
		return
	}
	if form.Password != "" && (len(form.Password) < 12 || len(form.Password) > 72) {
		httpx.Reply(w, http.StatusBadRequest, "网页密码需为 12 到 72 字节", nil)
		return
	}
	if _, err := a.accounts.UserByID(r.Context(), id); err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			httpx.Reply(w, http.StatusNotFound, "账号不存在", nil)
		} else {
			httpx.Reply(w, http.StatusServiceUnavailable, "账号读取失败", nil)
		}
		return
	}
	finish, ok := a.passwordSlot(w)
	if !ok {
		return
	}
	generated := false
	password := form.Password
	hash := ""
	if password == "" {
		var err error
		password, hash, err = credential.Generate()
		finish()
		if err != nil {
			httpx.Reply(w, http.StatusServiceUnavailable, "密码生成失败", nil)
			return
		}
		generated = true
	} else {
		var err error
		hash, err = credential.Hash(password)
		finish()
		if err != nil {
			httpx.Reply(w, http.StatusServiceUnavailable, "密码生成失败", nil)
			return
		}
	}
	ctx, leave := a.admit(w, r.Context())
	if leave == nil {
		return
	}
	err := a.accounts.ResetWebPassword(ctx, id, hash)
	leave()
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			httpx.Reply(w, http.StatusNotFound, "账号不存在", nil)
			return
		}
		httpx.Reply(w, http.StatusServiceUnavailable, "密码保存失败", nil)
		return
	}

	response := map[string]any{"id": id, "sessions_cleared": true}
	if generated {
		// Only returned when the operator did not choose it themselves.
		response["web_password"] = password
	}
	httpx.Reply(w, http.StatusOK, "ok", response)
}

type purgeAttachmentsRequest struct {
	// Confirm must equal the account name, so a mistyped path cannot destroy an
	// account's attachments.
	Confirm string `json:"confirm"`
}

// purgeAttachments reclaims a disabled account's attachment bytes.
//
// Only a disabled account may be purged: deleting the files of a live account
// would silently corrupt the library its Zotero client believes it synced. The
// caller must echo the account name in confirm.
func (a *API) purgeAttachments(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var form purgeAttachmentsRequest
	if err := httpx.DecodeJSON(w, r, 4096, &form); err != nil {
		httpx.Reply(w, http.StatusBadRequest, "请求参数无效", nil)
		return
	}
	user, err := a.accounts.UserByID(r.Context(), id)
	if errors.Is(err, repository.ErrUserNotFound) {
		httpx.Reply(w, http.StatusNotFound, "账号不存在", nil)
		return
	}
	if err != nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "账号读取失败", nil)
		return
	}
	// Only a disabled account may be purged: deleting a live account's files would
	// silently empty the library its Zotero client believes it already synced.
	if user.IsActive {
		httpx.Reply(w, http.StatusConflict, "只能清理已停用账号的附件", nil)
		return
	}
	if form.Confirm != user.Username {
		httpx.Reply(w, http.StatusBadRequest, "confirm 必须是账号名本身", nil)
		return
	}
	if a.store == nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "存储未就绪", nil)
		return
	}

	// Re-check the disabled state inside the storage write hold, so an account
	// re-enabled between the read above and the deletion is not emptied.
	released, err := a.store.PurgeAccount(r.Context(), user.Username, func(ctx context.Context) error {
		current, err := a.accounts.UserByID(ctx, id)
		if err != nil {
			return err
		}
		if current.IsActive {
			return storage.ErrAccountActive
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, storage.ErrMaintenance) {
			maintenanceResponse(w)
			return
		}
		if errors.Is(err, storage.ErrAccountActive) {
			httpx.Reply(w, http.StatusConflict, "账号仍在启用状态", nil)
			return
		}
		// The detail names filesystem paths, so it goes to the operator log and
		// not into the HTTP response. The request id ties the two together.
		slog.Error("purge attachments failed", "account", user.Username, "error", err)
		httpx.Reply(w, http.StatusServiceUnavailable, "附件清理失败，请查看服务日志", nil)
		return
	}
	httpx.Reply(w, http.StatusOK, "ok", map[string]any{
		"id":               id,
		"username":         user.Username,
		"released_bytes":   released,
		"attachments_left": 0,
	})
}

// pathID parses {id} and writes the error response itself on failure.
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		httpx.Reply(w, http.StatusBadRequest, "用户编号无效", nil)
		return 0, false
	}
	return id, true
}
