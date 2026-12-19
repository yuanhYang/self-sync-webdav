// Package admin serves administrator endpoints: accounts, storage reporting,
// the audit log, and operator maintenance.
//
// It depends on package auth for identity and package httpx for the response
// envelope. Nothing depends on this package, so administrator concerns stay out
// of the path an ordinary-user endpoint will take.
package admin

import (
	"context"
	"net/http"
	"time"

	"self-sync-webdav/backend/internal/auth"
	"self-sync-webdav/backend/internal/httpguard"
	"self-sync-webdav/backend/internal/httpx"
	"self-sync-webdav/backend/internal/repository"
	"self-sync-webdav/backend/internal/storage"
)

// Store is the storage surface the administrator endpoints need.
type Store interface {
	AddAccount(ctx context.Context, owner string, limit uint64) error
	UpdateAccount(ctx context.Context, owner string, limit *uint64, persist func(context.Context) error) error
	PurgeAccount(ctx context.Context, owner string, checkDisabled func(context.Context) error) (uint64, error)
	Snapshot(ctx context.Context, request storage.BackupRequest) (storage.BackupResult, error)
	MaintenanceState() storage.GateState
	BeginMaintenance(ctx context.Context) error
	EndMaintenance() error
	AdmitWrite(context.Context) (context.Context, func(), error)
}

// Vacuum writes a database snapshot to a target path.
type Vacuum func(ctx context.Context, target string) error

// API serves the administrator routes.
type API struct {
	accounts *repository.Accounts
	usage    func() storage.UsageSnapshot
	guard    *httpguard.Guard
	store    Store
	vacuum   Vacuum
	// dataDir bounds where a backup may be written: never inside it.
	dataDir string
}

// New builds the administrator API. A nil store or vacuum disables the operator
// endpoints, which then answer 503 instead of panicking.
func New(accounts *repository.Accounts, usage func() storage.UsageSnapshot, guard *httpguard.Guard, store Store, vacuum Vacuum, dataDir string) *API {
	return &API{accounts: accounts, usage: usage, guard: guard, store: store, vacuum: vacuum, dataDir: dataDir}
}

// maintenanceRetryAfter asks a client to retry shortly after a backup window.
const maintenanceRetryAfter = 30 * time.Second

func (a *API) accountWrite(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.store != nil && a.store.MaintenanceState() != storage.StateActive {
			maintenanceResponse(w)
			return
		}
		next(w, r)
	}
}

func maintenanceResponse(w http.ResponseWriter) {
	httpguard.SetRetryAfter(w, maintenanceRetryAfter)
	httpx.Reply(w, http.StatusServiceUnavailable, "维护中，暂时不接受写入", nil)
}

// admit covers database changes and any compensating storage work.
func (a *API) admit(w http.ResponseWriter, ctx context.Context) (context.Context, func()) {
	if a.store == nil {
		return ctx, func() {}
	}
	ctx, leave, err := a.store.AdmitWrite(ctx)
	if err != nil {
		maintenanceResponse(w)
		return ctx, nil
	}
	return ctx, leave
}

// Mount registers every administrator route behind the role check.
func (a *API) Mount(mux *http.ServeMux, middleware auth.Middleware) {
	protected := middleware.RequireAdmin
	mux.HandleFunc("GET /api/v1/admin/quota-requests", protected(a.listQuota))
	mux.HandleFunc("POST /api/v1/admin/quota-requests/{id}", protected(a.accountWrite(a.reviewQuota)))

	mux.HandleFunc("GET /api/v1/stats/overview", protected(a.overview))
	mux.HandleFunc("GET /api/v1/users", protected(a.listUsers))
	mux.HandleFunc("POST /api/v1/users", protected(a.accountWrite(a.createUser)))
	mux.HandleFunc("PATCH /api/v1/users/{id}", protected(a.accountWrite(a.patchUser)))
	mux.HandleFunc("POST /api/v1/users/{id}/issue-dav-password", protected(a.accountWrite(a.rotate(false))))
	mux.HandleFunc("POST /api/v1/users/{id}/reset-dav-password", protected(a.accountWrite(a.rotate(true))))
	mux.HandleFunc("POST /api/v1/users/{id}/reset-web-password", protected(a.accountWrite(a.resetWebPassword)))
	mux.HandleFunc("DELETE /api/v1/users/{id}/attachments", protected(a.accountWrite(a.purgeAttachments)))

	mux.HandleFunc("GET /api/v1/logs", protected(a.logs))

	mux.HandleFunc("POST /api/v1/backup", protected(a.createBackup))
	mux.HandleFunc("GET /api/v1/maintenance", protected(a.maintenanceStatus))
	mux.HandleFunc("POST /api/v1/maintenance/{action}", protected(a.maintenance))
}
