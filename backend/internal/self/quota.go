package self

import (
	"errors"
	"net/http"
	"self-sync-webdav/backend/internal/auth"
	"self-sync-webdav/backend/internal/httpx"
	"self-sync-webdav/backend/internal/repository"
	"strings"
	"unicode/utf8"
)

func (a *API) submitQuota(w http.ResponseWriter, r *http.Request) {
	principal, _ := auth.From(r.Context())
	var f struct {
		Target int64  `json:"target_bytes"`
		Reason string `json:"reason"`
	}
	if httpx.DecodeJSON(w, r, 4096, &f) != nil || f.Target < 1 || utf8.RuneCountInString(f.Reason) > 500 {
		httpx.Reply(w, 400, "请输入有效目标配额，说明最多 500 字", nil)
		return
	}
	ctx := r.Context()
	if a.gate != nil {
		writeCtx, leave, err := a.gate.AdmitWrite(ctx)
		if err != nil {
			maintenanceResponse(w)
			return
		}
		defer leave()
		ctx = writeCtx
	}
	err := a.accounts.SubmitQuota(ctx, principal.ID, f.Target, strings.TrimSpace(f.Reason))
	if errors.Is(err, repository.ErrQuotaRequest) {
		httpx.Reply(w, 409, "已有待处理申请，或目标未超过当前配额", nil)
		return
	}
	if err != nil {
		httpx.Reply(w, 503, "申请保存失败", nil)
		return
	}
	httpx.Reply(w, 201, "ok", nil)
}
