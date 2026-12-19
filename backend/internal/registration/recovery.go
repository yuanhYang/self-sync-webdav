package registration

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"self-sync-webdav/backend/internal/credential"
	"self-sync-webdav/backend/internal/httpguard"
	"self-sync-webdav/backend/internal/httpx"
	"self-sync-webdav/backend/internal/repository"
)

type recoveryAccount struct {
	email string
	id    int64
	hash  string
}

func (account recoveryAccount) challengeKey() string {
	// NUL is invalid in email addresses, so a signup code cannot be reused here.
	return fmt.Sprintf("reset\x00%s\x00%d\x00%s", account.email, account.id, account.hash)
}

func (a *API) recoveryAccount(w http.ResponseWriter, r *http.Request, address string) (recoveryAccount, bool) {
	email := normalizedEmail(address)
	if email == "" {
		httpx.Reply(w, http.StatusBadRequest, "请输入有效的邮箱地址", nil)
		return recoveryAccount{}, false
	}
	id, hash, err := a.accounts.RecoveryAccount(r.Context(), email)
	if err != nil {
		unavailable(w, "密码找回服务暂不可用")
		return recoveryAccount{}, false
	}
	return recoveryAccount{email, id, hash}, true
}

func (a *API) sendResetCode(w http.ResponseWriter, r *http.Request) {
	var form struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &form) {
		return
	}
	account, ok := a.recoveryAccount(w, r, form.Email)
	if !ok {
		return
	}
	entry, retry := a.codes.startSend(account.challengeKey(), time.Now(), a.guard.RegistrationMailRetryAfter)
	if entry == nil {
		limited(w, retry, "请稍后再发送验证码")
		return
	}
	// Return the same response and cooldown without exposing mailbox membership through SMTP latency.
	if account.id != 0 {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			a.deliverCode(ctx, entry, account.email, resetMail)
		}()
	} else {
		a.codes.finishSend(entry, "")
	}
	replyCodeAccepted(w)
}

func (a *API) resetPassword(w http.ResponseWriter, r *http.Request) {
	var form struct {
		Email    string `json:"email"`
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if !decode(w, r, &form) {
		return
	}
	if len(form.Password) < 12 || len(form.Password) > 72 {
		httpx.Reply(w, http.StatusBadRequest, "网页密码需为 12 到 72 字节", nil)
		return
	}
	account, ok := a.recoveryAccount(w, r, form.Email)
	if !ok {
		return
	}
	const invalid = "验证码无效、已过期或尝试次数已用尽，请检查或重新发送"
	entry, _ := a.codes.claim(account.challengeKey(), form.Code, time.Now())
	if entry == nil {
		httpx.Reply(w, http.StatusBadRequest, invalid, nil)
		return
	}
	consume := false
	defer func() { a.codes.finishClaim(entry, consume) }()
	if !a.guard.TryStartPasswordCheck() {
		httpguard.SetRetryAfter(w, time.Second)
		unavailable(w, "请求繁忙，请稍后重试")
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
	if err := a.accounts.RecoverWebPassword(ctx, account.id, account.email, account.hash, hash); err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			httpx.Reply(w, http.StatusBadRequest, invalid, nil)
			return
		}
		unavailable(w, "暂时无法重置密码，请稍后重试")
		return
	}
	consume = true
	httpx.Reply(w, http.StatusOK, "ok", nil)
}
