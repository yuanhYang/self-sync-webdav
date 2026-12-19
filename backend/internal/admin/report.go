package admin

// Storage reporting: the global overview and the account roster.

import (
	"net/http"

	"self-sync-webdav/backend/internal/httpx"
	"self-sync-webdav/backend/internal/storage"
)

type accountUsageResponse struct {
	Username   string `json:"username"`
	QuotaBytes uint64 `json:"quota_bytes"`
	UsedBytes  uint64 `json:"used_bytes"`
}

type overviewResponse struct {
	Pending              int                    `json:"pending_quota_requests"`
	TotalQuotaBytes      uint64                 `json:"total_quota_bytes"`
	UsedBytes            uint64                 `json:"used_bytes"`
	ReservedBytes        uint64                 `json:"reserved_bytes"`
	RemainingBudgetBytes uint64                 `json:"remaining_budget_bytes"`
	Accounts             []accountUsageResponse `json:"accounts"`
}

func (a *API) overview(w http.ResponseWriter, r *http.Request) {
	if a.usage == nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "存储未就绪", nil)
		return
	}
	pending, err := a.accounts.PendingQuotaCount(r.Context())
	if err != nil {
		httpx.Reply(w, 503, "待办读取失败", nil)
		return
	}
	usage := a.usage()
	accounts := make([]accountUsageResponse, 0, len(usage.Accounts))
	for _, account := range usage.Accounts {
		accounts = append(accounts, accountUsageResponse(account))
	}
	httpx.Reply(w, http.StatusOK, "ok", overviewResponse{Pending: pending,
		TotalQuotaBytes:      usage.TotalQuotaBytes,
		UsedBytes:            usage.UsedBytes,
		ReservedBytes:        usage.ReservedBytes,
		RemainingBudgetBytes: usage.RemainingBudgetBytes,
		Accounts:             accounts,
	})
}

type userResponse struct {
	ID         int64  `json:"id"`
	Username   string `json:"username"`
	Role       string `json:"role"`
	QuotaBytes uint64 `json:"quota_bytes"`
	UsedBytes  uint64 `json:"used_bytes"`
	// RemainingBytes is quota minus used, floored at zero so an account that
	// exceeded its quota after a reduction does not report a negative.
	RemainingBytes uint64 `json:"remaining_bytes"`
	IsActive       bool   `json:"is_active"`
	HasWebLogin    bool   `json:"has_web_login"`
	HasDAVPassword bool   `json:"has_dav_password"`
	Sessions       int    `json:"sessions"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

type userListResponse struct {
	Users []userResponse `json:"users"`
}

// listUsers reports every account, including disabled ones.
//
// Usage comes from the storage snapshot rather than the users.used_bytes cache,
// so it always agrees with the overview endpoint a dashboard renders beside it.
func (a *API) listUsers(w http.ResponseWriter, r *http.Request) {
	if a.usage == nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "存储未就绪", nil)
		return
	}
	accounts, err := a.accounts.ListUsers(r.Context())
	if err != nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "账号读取失败", nil)
		return
	}
	sessions, err := a.accounts.ActiveSessions(r.Context())
	if err != nil {
		httpx.Reply(w, http.StatusServiceUnavailable, "会话读取失败", nil)
		return
	}
	usage := usageByUsername(a.usage())
	response := userListResponse{Users: make([]userResponse, 0, len(accounts))}
	for _, account := range accounts {
		item := userResponse{
			ID:             account.ID,
			Username:       account.Username,
			Role:           account.Role,
			QuotaBytes:     account.QuotaBytes,
			IsActive:       account.IsActive,
			HasWebLogin:    account.HasWebLogin,
			HasDAVPassword: account.HasDAVPassword,
			Sessions:       sessions[account.ID],
			CreatedAt:      account.CreatedAt,
			UpdatedAt:      account.UpdatedAt,
		}
		if measured, found := usage[account.Username]; found {
			item.UsedBytes = measured.UsedBytes
			// The store's effective limit is what uploads are checked against,
			// including a quota changed at runtime.
			item.QuotaBytes = measured.QuotaBytes
			item.RemainingBytes = remainingBytes(measured.QuotaBytes, measured.UsedBytes)
		} else {
			item.RemainingBytes = remainingBytes(account.QuotaBytes, 0)
		}
		response.Users = append(response.Users, item)
	}
	httpx.Reply(w, http.StatusOK, "ok", response)
}

func usageByUsername(snapshot storage.UsageSnapshot) map[string]storage.AccountUsage {
	usage := make(map[string]storage.AccountUsage, len(snapshot.Accounts))
	for _, account := range snapshot.Accounts {
		usage[account.Username] = account
	}
	return usage
}

func remainingBytes(quota, used uint64) uint64 {
	if used >= quota {
		return 0
	}
	return quota - used
}
