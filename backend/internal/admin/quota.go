package admin

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"self-sync-webdav/backend/internal/auth"
	"self-sync-webdav/backend/internal/httpx"
	"self-sync-webdav/backend/internal/repository"
	"self-sync-webdav/backend/internal/storage"
	"strings"
	"unicode/utf8"
)

func (a *API) listQuota(w http.ResponseWriter, r *http.Request) {
	rows, err := a.accounts.PendingQuota(r.Context())
	if err != nil {
		httpx.Reply(w, 503, "待处理申请读取失败", nil)
		return
	}
	httpx.Reply(w, 200, "ok", rows)
}
func (a *API) reviewQuota(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var f struct {
		Status string `json:"status"`
		Grant  int64  `json:"granted_bytes"`
		Note   string `json:"note"`
	}
	if httpx.DecodeJSON(w, r, 4096, &f) != nil {
		httpx.Reply(w, 400, "请求参数无效", nil)
		return
	}
	f.Note = strings.TrimSpace(f.Note)
	if utf8.RuneCountInString(f.Note) > 500 || !(f.Status == "approved" && f.Grant > 0 || f.Status == "rejected" && f.Grant == 0 && f.Note != "") {
		httpx.Reply(w, 400, "请输入批准额度或驳回原因", nil)
		return
	}
	ctx, leave := a.admit(w, r.Context())
	if leave == nil {
		return
	}
	defer leave()
	q, err := a.accounts.QuotaByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		httpx.Reply(w, 404, "申请不存在", nil)
		return
	}
	if err != nil || a.store == nil {
		httpx.Reply(w, 503, "申请暂不可处理", nil)
		return
	}
	reviewer, _ := auth.From(ctx)
	persist := func(ctx context.Context) error {
		return a.accounts.ResolveQuota(ctx, q, reviewer.ID, f.Grant, f.Status, f.Note)
	}
	if f.Status == "approved" {
		limit := uint64(f.Grant)
		err = a.store.UpdateAccount(ctx, q.Username, &limit, persist)
	} else {
		err = persist(ctx)
	}
	switch {
	case errors.Is(err, repository.ErrQuotaRequest), errors.Is(err, storage.ErrQuotaBelowUsage):
		httpx.Reply(w, 409, "申请或配额已变化，请刷新并核对批准额度", nil)
	case errors.Is(err, storage.ErrMaintenance):
		maintenanceResponse(w)
	case err != nil:
		httpx.Reply(w, 503, "审批保存失败", nil)
	default:
		httpx.Reply(w, 200, "ok", nil)
	}
}
