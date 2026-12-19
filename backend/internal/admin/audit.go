package admin

// Audit log query and the operator backup/maintenance endpoints.

import (
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"self-sync-webdav/backend/internal/httpx"
	"self-sync-webdav/backend/internal/repository"
	"self-sync-webdav/backend/internal/storage"
)

type syncLogResponse struct {
	RequestID string `json:"request_id"`
	Username  string `json:"username"`
	Method    string `json:"method"`
	Path      string `json:"path"`
	FileSize  int64  `json:"file_size"`
	Status    int    `json:"status_code"`
	// Aborted is null for rows written before the column existed.
	Aborted   *bool  `json:"aborted"`
	LatencyMS int64  `json:"latency_ms"`
	ClientIP  string `json:"client_ip"`
	CreatedAt string `json:"created_at"`
}

type syncLogListResponse struct {
	Entries []syncLogResponse `json:"entries"`
	Limit   int               `json:"limit"`
	// NextBeforeID is the cursor for the following page, or 0 at the end.
	NextBeforeID int64 `json:"next_before_id"`
}

// logs serves recent audit rows. Optional parameters: user, failures=1,
// before_id, limit.
func (a *API) logs(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit := 0
	if value := query.Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 {
			httpx.Reply(w, http.StatusBadRequest, "limit 必须是正整数", nil)
			return
		}
		limit = parsed
	}
	beforeID := int64(0)
	if value := query.Get("before_id"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed < 0 {
			httpx.Reply(w, http.StatusBadRequest, "before_id 必须是非负整数", nil)
			return
		}
		beforeID = parsed
	}
	failuresOnly := false
	switch query.Get("failures") {
	case "", "0":
	case "1":
		failuresOnly = true
	default:
		httpx.Reply(w, http.StatusBadRequest, "failures 只能是 0 或 1", nil)
		return
	}

	entries, err := a.accounts.ListSyncLogs(r.Context(), repository.SyncLogFilter{
		Username:     query.Get("user"),
		FailuresOnly: failuresOnly,
		BeforeID:     beforeID,
		Limit:        limit,
	})
	if err != nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "日志读取失败", nil)
		return
	}
	effective := repository.SyncLogPageSize(limit)
	response := syncLogListResponse{
		Entries: make([]syncLogResponse, 0, len(entries)),
		Limit:   effective,
	}
	for _, entry := range entries {
		item := syncLogResponse{
			RequestID: entry.RequestID,
			Username:  entry.Username,
			Method:    entry.Method,
			Path:      entry.Path,
			FileSize:  entry.FileSize,
			Status:    entry.Status,
			LatencyMS: entry.LatencyMS,
			ClientIP:  entry.ClientIP,
			CreatedAt: entry.CreatedAt,
		}
		if entry.Aborted.Valid {
			aborted := entry.Aborted.Bool
			item.Aborted = &aborted
		}
		response.Entries = append(response.Entries, item)
	}
	// Only a full page offers a cursor, so a client stops rather than requesting
	// one more empty page.
	if len(entries) == effective && len(entries) > 0 {
		response.NextBeforeID = entries[len(entries)-1].ID
	}
	httpx.Reply(w, http.StatusOK, "ok", response)
}

type backupRequest struct {
	Destination     string `json:"destination"`
	CopyAttachments bool   `json:"copy_attachments"`
}

// Resolve the existing prefix, including links, before appending directories the
// backup will create. A dangling link is an invalid destination.
func resolveBackupPath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if _, err = os.Lstat(path); err == nil {
		return filepath.EvalSymlinks(path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", err
	}
	base, err := resolveBackupPath(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, filepath.Base(path)), nil
}

func (a *API) createBackup(w http.ResponseWriter, r *http.Request) {
	if a.store == nil || a.vacuum == nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "备份未配置", nil)
		return
	}
	var form backupRequest
	if err := httpx.DecodeJSON(w, r, 4096, &form); err != nil {
		httpx.Reply(w, http.StatusBadRequest, "请求参数无效", nil)
		return
	}
	if form.Destination == "" || !filepath.IsAbs(form.Destination) {
		httpx.Reply(w, http.StatusBadRequest, "destination 必须是绝对路径", nil)
		return
	}
	// Refuse a destination inside the data directory. Copying the attachment tree
	// into itself would recurse, and writing under an account's zotero/ directory
	// would corrupt the layout the next startup reconciles.
	if a.dataDir != "" {
		destination, dstErr := resolveBackupPath(form.Destination)
		dataDir, dataErr := filepath.EvalSymlinks(a.dataDir)
		if err := errors.Join(dstErr, dataErr); err != nil {
			slog.Error("resolve backup paths", "error", err)
			httpx.Reply(w, http.StatusServiceUnavailable, "备份失败，请查看服务日志", nil)
			return
		}
		dataDir, err := filepath.Abs(dataDir)
		if err != nil {
			httpx.Reply(w, http.StatusServiceUnavailable, "备份失败，请查看服务日志", nil)
			return
		}
		form.Destination = destination
		rel, relErr := filepath.Rel(dataDir, destination)
		if relErr == nil && rel == "." {
			httpx.Reply(w, http.StatusBadRequest, "destination 不能是数据目录本身", nil)
			return
		}
		if relErr == nil && filepath.IsLocal(rel) {
			httpx.Reply(w, http.StatusBadRequest, "destination 不能位于数据目录内", nil)
			return
		}
	}
	// Refuse an existing snapshot: VACUUM INTO will not overwrite, and silently
	// mixing two snapshots is worse than a clear error.
	if _, err := os.Lstat(filepath.Join(form.Destination, "database.sqlite")); err == nil {
		httpx.Reply(w, http.StatusConflict, "目标目录已存在备份数据库", nil)
		return
	}
	if _, err := os.Lstat(filepath.Join(form.Destination, storage.BackupManifestName)); err == nil {
		httpx.Reply(w, http.StatusConflict, "目标目录已存在备份清单", nil)
		return
	}
	if _, err := os.Lstat(filepath.Join(form.Destination, "attachments")); err == nil {
		httpx.Reply(w, http.StatusConflict, "目标目录已存在附件树", nil)
		return
	}
	switch result, err := a.store.Snapshot(r.Context(), storage.BackupRequest{
		Destination:     form.Destination,
		Vacuum:          a.vacuum,
		CopyAttachments: form.CopyAttachments,
	}); {
	case errors.Is(err, storage.ErrMaintenance):
		httpx.Reply(w, http.StatusConflict, "已有维护窗口或备份正在进行", nil)
	case err != nil:
		// The detail names absolute paths; keep it in the operator log only.
		slog.Error("backup failed", "destination", form.Destination, "error", err)
		httpx.Reply(w, http.StatusServiceUnavailable, "备份失败，请查看服务日志", nil)
	default:
		httpx.Reply(w, http.StatusOK, "ok", map[string]any{
			"database_path":    result.DatabasePath,
			"manifest_path":    result.ManifestPath,
			"attachment_bytes": result.AttachmentBytes,
			"attachment_files": result.AttachmentFiles,
			"duration_ms":      result.Duration.Milliseconds(),
			"writes_paused_ms": result.HoldDuration.Milliseconds(),
		})
	}
}

func (a *API) maintenance(w http.ResponseWriter, r *http.Request) {
	if a.store == nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "维护模式未配置", nil)
		return
	}
	switch r.PathValue("action") {
	case "enter":
		if err := a.store.BeginMaintenance(r.Context()); err != nil {
			if errors.Is(err, storage.ErrMaintenance) {
				httpx.Reply(w, http.StatusConflict, "已处于维护模式", nil)
				return
			}
			slog.Error("enter maintenance failed", "error", err)
			httpx.Reply(w, http.StatusServiceUnavailable, "进入维护模式失败，请查看服务日志", nil)
			return
		}
	case "exit":
		if err := a.store.EndMaintenance(); err != nil {
			httpx.Reply(w, http.StatusConflict, "正在排空写入或执行备份", nil)
			return
		}
	default:
		httpx.Reply(w, http.StatusBadRequest, "action 只能是 enter 或 exit", nil)
		return
	}
	httpx.Reply(w, http.StatusOK, "ok", map[string]string{"state": a.store.MaintenanceState().String()})
}

func (a *API) maintenanceStatus(w http.ResponseWriter, _ *http.Request) {
	if a.store == nil {
		httpx.Reply(w, http.StatusOK, "ok", map[string]string{"state": storage.StateActive.String()})
		return
	}
	httpx.Reply(w, http.StatusOK, "ok", map[string]string{"state": a.store.MaintenanceState().String()})
}
