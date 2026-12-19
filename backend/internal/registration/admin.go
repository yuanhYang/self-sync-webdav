package registration

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strconv"
	"time"

	"self-sync-webdav/backend/internal/httpx"
	"self-sync-webdav/backend/internal/repository"
)

const inviteLifetime = 7 * 24 * time.Hour

type settings struct {
	status
	Invites []repository.RegistrationInvite `json:"invites"`
}

func (a *API) settings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	config, err := a.readStatus(r.Context())
	if err != nil {
		unavailable(w, "注册设置暂不可用")
		return
	}
	invites, err := a.accounts.RegistrationInvites(r.Context())
	if err != nil {
		unavailable(w, "邀请码列表暂不可用")
		return
	}
	httpx.Reply(w, http.StatusOK, "ok", settings{status: config, Invites: invites})
}

func (a *API) adminWrite(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ctx, leave, err := a.store.AdmitWrite(r.Context())
		if err != nil {
			maintenanceResponse(w)
			return
		}
		defer leave()
		next(w, r.WithContext(ctx))
	}
}

func (a *API) updateSettings(w http.ResponseWriter, r *http.Request) {
	var form struct {
		InviteRequired *bool `json:"invite_required"`
	}
	if !decode(w, r, &form) {
		return
	}
	if form.InviteRequired == nil {
		httpx.Reply(w, http.StatusBadRequest, "请选择是否要求邀请码", nil)
		return
	}
	if err := a.accounts.SetRegistrationInviteRequired(r.Context(), *form.InviteRequired); err != nil {
		unavailable(w, "无法保存注册设置")
		return
	}
	httpx.Reply(w, http.StatusOK, "ok", status{Enabled: a.send != nil, InviteRequired: *form.InviteRequired})
}

func (a *API) createInvite(w http.ResponseWriter, r *http.Request) {
	var entropy [24]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		unavailable(w, "无法生成邀请码")
		return
	}
	code := base64.RawURLEncoding.EncodeToString(entropy[:])
	digest := sha256.Sum256([]byte(code))
	expires := time.Now().UTC().Add(inviteLifetime).Truncate(time.Second)
	invite, err := a.accounts.CreateRegistrationInvite(r.Context(), digest[:], expires)
	if err != nil {
		unavailable(w, "无法保存邀请码")
		return
	}
	httpx.Reply(w, http.StatusCreated, "ok", struct {
		repository.RegistrationInvite
		Code string `json:"code"`
	}{RegistrationInvite: invite, Code: code})
}

func (a *API) revokeInvite(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpx.Reply(w, http.StatusBadRequest, "邀请码编号无效", nil)
		return
	}
	if err := a.accounts.RevokeRegistrationInvite(r.Context(), id); err != nil {
		unavailable(w, "无法撤销邀请码")
		return
	}
	httpx.Reply(w, http.StatusOK, "ok", nil)
}
