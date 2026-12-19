package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"self-sync-webdav/backend/internal/admin"
	"self-sync-webdav/backend/internal/auth"
	"self-sync-webdav/backend/internal/credential"
	"self-sync-webdav/backend/internal/dav"
	"self-sync-webdav/backend/internal/httpguard"
	"self-sync-webdav/backend/internal/registration"
	"self-sync-webdav/backend/internal/repository"
	"self-sync-webdav/backend/internal/self"
	"self-sync-webdav/backend/internal/storage"
	"self-sync-webdav/backend/internal/web"
)

type application struct {
	handler       http.Handler
	store         *storage.Store
	users         *repository.Accounts
	lock          *os.File
	stopRetention func()
	stopReconcile func()
}

func (a *application) Close() error {
	if a.stopReconcile != nil {
		a.stopReconcile()
	}
	if a.stopRetention != nil {
		a.stopRetention()
	}
	var err error
	if a.store != nil {
		err = a.store.Close()
	}
	if a.users != nil {
		err = errors.Join(err, a.users.Close())
	}
	if a.lock != nil {
		err = errors.Join(err, a.lock.Close())
	}
	return err
}

func openApplication(ctx context.Context) (_ *application, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir := os.Getenv("DATA_DIR")
	if dir == "" {
		dir = "/data"
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	total, err := positiveByteSetting("TOTAL_QUOTA_BYTES", 200_000_000_000)
	if err != nil {
		return nil, err
	}
	maxUploadBytes, err := positiveByteSetting("MAX_UPLOAD_BYTES", 500_000_000)
	if err != nil {
		return nil, err
	}
	minFree, err := quotaSetting("MIN_FREE_BYTES", 5_000_000_000)
	if err != nil {
		return nil, err
	}
	// Validate every setting that can fail before acquiring the data directory
	// lock or opening the database, so a configuration mistake cannot leave
	// handles open on the way out.
	reconcileEvery, err := reconcileInterval()
	if err != nil {
		return nil, err
	}
	drainTimeout, err := durationSetting("MAINTENANCE_DRAIN_TIMEOUT", 30*time.Second)
	if err != nil {
		return nil, err
	}
	trustProxy, err := boolSetting("TRUST_CADDY_PROXY", false)
	if err != nil {
		return nil, err
	}
	sender, err := registration.SMTPFromEnv(os.Getenv)
	if err != nil {
		return nil, err
	}
	var registrationQuota int64
	if sender != nil {
		registrationQuota, err = positiveByteSetting("REGISTRATION_QUOTA_BYTES", min(uint64(total), registration.DefaultQuotaBytes))
		if err != nil {
			return nil, err
		}
		if registrationQuota > total {
			return nil, errors.New("REGISTRATION_QUOTA_BYTES cannot exceed TOTAL_QUOTA_BYTES")
		}
	}
	freeSpace := func() (uint64, error) { return storage.AvailableBytes(dir) }
	if _, err := freeSpace(); err != nil {
		return nil, fmt.Errorf("check DATA_DIR: %w", err)
	}
	lock, err := lockDataDirectory(dir)
	if err != nil {
		return nil, fmt.Errorf("lock DATA_DIR: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, lock.Close())
		}
	}()

	users, err := repository.Open(filepath.Join(dir, "accounts.sqlite"))
	if err != nil {
		return nil, fmt.Errorf("open account database: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, users.Close())
		}
	}()

	limits, err := initializeAccounts(users, total)
	if err != nil {
		return nil, err
	}
	store, err := storage.Open(ctx, storage.Config{
		Directory: dir, TotalBytes: uint64(total), MinFreeBytes: minFree,
		AccountLimits: limits, AvailableBytes: freeSpace, SaveUsage: users.SaveUsage,
		DrainTimeout: drainTimeout,
	})
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, store.Close())
		}
	}()
	mux := http.NewServeMux()
	guard := httpguard.New(trustProxy)
	mux.Handle("/dav/", dav.New(store, maxUploadBytes, users.DAVHash, guard, users.RecordSync))
	sessions := auth.Handlers{Accounts: users, Guard: guard}
	middleware := auth.Middleware{Accounts: users}
	adminAPI := admin.New(users, store.Usage, guard, store, users.VacuumInto, dir)
	selfAPI := self.New(users, store.Usage, credential.Generate, store, guard)
	api := http.NewServeMux()
	sessions.Mount(api)
	selfAPI.Mount(api, middleware)
	adminAPI.Mount(api, middleware)
	registration.New(users, store, guard, sender, registrationQuota).Mount(api, middleware)
	mux.Handle("/api/", auth.GuardHTTPS(guard, api))
	mux.Handle("/", web.Handler())
	stopReconcile := func() {}
	if reconcileEvery > 0 {
		stopReconcile = startReconcileScheduler(ctx, store, reconcileEvery)
	}
	return &application{
		handler:       mux,
		store:         store,
		users:         users,
		lock:          lock,
		stopRetention: startSyncLogRetention(ctx, users),
		stopReconcile: stopReconcile,
	}, nil
}

func initializeAccounts(users *repository.Accounts, total int64) (map[string]uint64, error) {
	initialized, err := users.Initialized()
	if err != nil {
		return nil, err
	}
	if !initialized {
		admin := os.Getenv("ADMIN_INIT_USERNAME")
		if admin == "" {
			admin = "admin"
		}
		if !storage.ValidAccountName(admin) {
			return nil, errors.New("invalid ADMIN_INIT_USERNAME")
		}
		pass := os.Getenv("ADMIN_INIT_PASSWORD")
		if len(pass) < 12 || len(pass) > 72 {
			return nil, errors.New("first startup requires ADMIN_INIT_PASSWORD (12 to 72 bytes)")
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}
		seeds := []repository.Seed{{Username: admin, Role: "admin", WebHash: string(hash), Quota: total}}
		if path := os.Getenv("DAV_ACCOUNTS_FILE"); path != "" {
			legacy, err := legacyAccounts(path, admin)
			if err != nil {
				return nil, err
			}
			seeds = append(seeds, legacy...)
		}
		if err := users.Seed(seeds); err != nil {
			return nil, fmt.Errorf("initialize accounts: %w", err)
		}
	}
	return users.Limits()
}

func legacyAccounts(path, admin string) ([]repository.Seed, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read legacy DAV accounts: %w", err)
	}
	var accounts map[string]struct {
		PasswordHash string `json:"password_hash"`
		QuotaBytes   int64  `json:"quota_bytes"`
	}
	if err := json.Unmarshal(data, &accounts); err != nil || len(accounts) == 0 {
		return nil, errors.New("DAV_ACCOUNTS_FILE must contain a nonempty account object")
	}
	var seeds []repository.Seed
	for name, u := range accounts {
		if name == admin {
			return nil, errors.New("ADMIN_INIT_USERNAME must differ from imported DAV accounts")
		}
		cost, err := bcrypt.Cost([]byte(u.PasswordHash))
		if !storage.ValidAccountName(name) || u.QuotaBytes <= 0 || err != nil || cost < bcrypt.DefaultCost {
			return nil, errors.New("invalid legacy DAV account name, quota or bcrypt hash")
		}
		seeds = append(seeds, repository.Seed{Username: name, Role: "user", DAVHash: u.PasswordHash, Quota: u.QuotaBytes})
	}
	return seeds, nil
}

func positiveByteSetting(name string, defaultValue uint64) (int64, error) {
	value, err := quotaSetting(name, defaultValue)
	if err != nil || value == 0 || value > math.MaxInt64 {
		return 0, fmt.Errorf("%s must be a positive signed 64-bit integer", name)
	}
	return int64(value), nil
}

func quotaSetting(name string, defaultValue uint64) (uint64, error) {
	value := os.Getenv(name)
	if value == "" {
		return defaultValue, nil
	}
	result, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be a nonnegative integer", name)
	}
	return result, nil
}

// boolSetting parses a boolean switch. Accepted spellings are the ones an
// operator might reasonably write in a compose file; anything else is an error
// rather than a silent false.
//
// Silent coercion is the risk here: TRUST_CADDY_PROXY decides whether X-Real-IP
// is believed. Reading "TRUE" as false would leave every request sharing Caddy's
// address in the rate limiter, and reading "1" as true on a directly exposed port
// would let a client forge its own address.
func boolSetting(name string, defaultValue bool) (bool, error) {
	value := os.Getenv(name)
	if value == "" {
		return defaultValue, nil
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("%s must be true or false, got %q", name, value)
}

// durationSetting parses a Go duration such as "30s" or "2m", falling back to
// defaultValue when unset. A non-positive value is rejected: every use of this
// helper is a timeout, and zero would mean "no limit".
func durationSetting(name string, defaultValue time.Duration) (time.Duration, error) {
	value := os.Getenv(name)
	if value == "" {
		return defaultValue, nil
	}
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration such as 30s", name)
	}
	return parsed, nil
}
