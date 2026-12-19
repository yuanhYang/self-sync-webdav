package repository

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/001_accounts.sql
var initialSchema string

//go:embed migrations/002_sync_logs.sql
var syncLogSchema string

//go:embed migrations/003_sync_log_retention.sql
var syncLogRetentionSchema string

//go:embed migrations/004_used_bytes.sql
var usageSchema string

//go:embed migrations/005_sync_log_indexes.sql
var syncLogIndexesSchema string

//go:embed migrations/006_session_user_expiry.sql
var sessionUserExpirySchema string

//go:embed migrations/007_registration.sql
var registrationSchema string

//go:embed migrations/008_quota_requests.sql
var quotaSchema string

// Accounts owns two connection pools against the same SQLite file.
//
// WAL allows one writer alongside many readers, but a single pool throws that
// away: every read queues behind whichever write is in flight. Keeping a
// separate writer pool of one connection plus a read-only pool lets the hot
// authorization path (DAVHash, SessionPrincipal) and the dashboard queries run
// while a write transaction is open.
type Accounts struct {
	// db is the write pool. Exactly one connection, because SQLite serialises
	// writers anyway and a second one would only convert a lock wait into
	// SQLITE_BUSY.
	db *sql.DB
	// read is a read-only pool opened with mode=ro so it cannot accidentally
	// take a write lock.
	read *sql.DB
}

type Seed struct {
	Username string
	WebHash  string
	DAVHash  string
	Quota    int64
	Role     string
}

// maxReadConns bounds the read pool. The workload is short lookups, so a small
// number covers the concurrency without letting a burst spawn unbounded handles.
const maxReadConns = 8

func Open(path string) (*Accounts, error) {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	// Shared settings. WAL is a persistent property of the database file, so the
	// read pool inherits it; busy_timeout still matters for the reader, which can
	// observe a checkpoint in progress.
	const common = "_pragma=busy_timeout(5000)"
	const writerSettings = common + "&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)"
	write := url.URL{Scheme: "file", Path: path, RawQuery: writerSettings}
	db, err := sql.Open("sqlite", write.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	a := &Accounts{db: db}
	if err := a.migrate(); err != nil {
		db.Close()
		return nil, err
	}

	// The reader is opened after migration so the schema is guaranteed to exist.
	// mode=ro makes an accidental write a hard error instead of a lock conflict.
	read := url.URL{Scheme: "file", Path: path, RawQuery: common + "&mode=ro" + "&_pragma=query_only(1)"}
	readDB, err := sql.Open("sqlite", read.String())
	if err != nil {
		db.Close()
		return nil, err
	}
	readDB.SetMaxOpenConns(maxReadConns)
	readDB.SetMaxIdleConns(maxReadConns)
	// Fail fast if the read pool cannot actually serve a query.
	if err := readDB.Ping(); err != nil {
		readDB.Close()
		db.Close()
		return nil, err
	}
	a.read = readDB
	return a, nil
}

func (a *Accounts) Close() error {
	var err error
	if a.read != nil {
		err = errors.Join(err, a.read.Close())
	}
	if a.db != nil {
		err = errors.Join(err, a.db.Close())
	}
	return err
}

func (a *Accounts) migrate() error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("CREATE TABLE IF NOT EXISTS schema_migrations(version INTEGER PRIMARY KEY)"); err != nil {
		return err
	}
	var version int
	if err := tx.QueryRow("SELECT COALESCE(MAX(version),0) FROM schema_migrations").Scan(&version); err != nil {
		return err
	}
	migrations := []string{initialSchema, syncLogSchema, syncLogRetentionSchema, usageSchema, syncLogIndexesSchema, sessionUserExpirySchema, registrationSchema, quotaSchema}
	if version < 0 || version > len(migrations) {
		return fmt.Errorf("unsupported database schema version %d", version)
	}
	for i, migration := range migrations[version:] {
		next := version + i + 1
		if _, err := tx.Exec(migration); err != nil {
			return fmt.Errorf("apply database migration %d: %w", next, err)
		}
		if _, err := tx.Exec("INSERT INTO schema_migrations VALUES (?)", next); err != nil {
			return fmt.Errorf("record database migration %d: %w", next, err)
		}
	}
	return tx.Commit()
}

func (a *Accounts) Initialized() (bool, error) {
	var ready bool
	err := a.read.QueryRow("SELECT EXISTS(SELECT 1 FROM users WHERE role='admin')").Scan(&ready)
	return ready, err
}

// Seed installs the first administrator and all legacy accounts atomically.
func (a *Accounts) Seed(users []Seed) error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, u := range users {
		if _, err := tx.Exec("INSERT INTO users(username,role,web_password_hash,dav_password_hash,quota_bytes) VALUES (?,?,?,NULLIF(?,''),?)", u.Username, u.Role, u.WebHash, u.DAVHash, u.Quota); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (a *Accounts) Limits() (map[string]uint64, error) {
	// Disabled accounts still occupy physical storage.
	rows, err := a.read.Query("SELECT username,quota_bytes FROM users")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	limits := make(map[string]uint64)
	for rows.Next() {
		var name string
		var limit uint64
		if err := rows.Scan(&name, &limit); err != nil {
			return nil, err
		}
		limits[name] = limit
	}
	return limits, rows.Err()
}

// SaveUsage stores the reconciled or newly committed attachment byte count for an account.
func (a *Accounts) SaveUsage(ctx context.Context, name string, used uint64) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result, err := a.db.ExecContext(ctx, "UPDATE users SET used_bytes=? WHERE username=?", used, name)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err == nil && rows == 0 {
		return sql.ErrNoRows
	}
	return err
}

func (a *Accounts) DAVHash(ctx context.Context, name string) (string, error) {
	var hash string
	err := a.read.QueryRowContext(ctx, "SELECT dav_password_hash FROM users WHERE username=? AND is_active=1 AND dav_password_hash IS NOT NULL", name).Scan(&hash)
	return hash, err
}

func (a *Accounts) WebLogin(ctx context.Context, name string) (int64, string, error) {
	var id int64
	var hash string
	err := a.read.QueryRowContext(ctx, "SELECT id,web_password_hash FROM users WHERE username=? AND is_active=1", name).Scan(&id, &hash)
	return id, hash, err
}

func (a *Accounts) SaveSession(ctx context.Context, id int64, digest []byte, expires int64) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at <= unixepoch()"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO sessions(token_digest,user_id,expires_at) VALUES(?,?,?)", digest, id, expires); err != nil {
		return err
	}
	return tx.Commit()
}

// Principal is the authenticated identity behind a session.
//
// Handlers need the account's id and name, not just its role: the ordinary-user
// endpoints planned for Phase 2 and 3 (own quota, own DAV password, own reader)
// all scope to the caller. Returning a struct now avoids a second lookup and a
// signature change at that point.
type Principal struct {
	ID       int64
	Username string
	Role     string
}

// IsAdmin reports whether the principal may use administrator endpoints.
func (p Principal) IsAdmin() bool { return p.Role == "admin" }

// SessionPrincipal resolves a session digest to the account behind it. The
// is_active filter means a disabled account loses access immediately, and the
// expiry comparison uses the database clock to stay consistent with SaveSession.
func (a *Accounts) SessionPrincipal(ctx context.Context, digest []byte) (Principal, error) {
	var principal Principal
	err := a.read.QueryRowContext(ctx, `
		SELECT users.id, users.username, users.role
		FROM sessions JOIN users ON users.id = sessions.user_id
		WHERE token_digest = ? AND expires_at > unixepoch() AND is_active = 1`, digest).
		Scan(&principal.ID, &principal.Username, &principal.Role)
	return principal, err
}

// VacuumInto writes a point-in-time copy of the database to target.
//
// VACUUM INTO produces a logically consistent snapshot on its own: it reads
// through the writer connection, so it sees a single transaction's view and does
// not require the file to be idle. The caller still pauses application writes so
// the attachment tree and the database describe the same moment.
func (a *Accounts) VacuumInto(ctx context.Context, target string) error {
	if target == "" {
		return errors.New("a backup target path is required")
	}
	// VACUUM cannot run inside a transaction, and it fails if the target exists.
	if _, err := os.Lstat(target); err == nil {
		return fmt.Errorf("backup target already exists: %s", target)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := a.db.ExecContext(ctx, "VACUUM INTO ?", target); err != nil {
		return fmt.Errorf("vacuum into %s: %w", target, err)
	}
	return nil
}

var ErrCredentialState = errors.New("credential already issued or not yet issued")

// Rotate checks the expected credential state in the same statement as the update.
//
// An empty hash is rejected here rather than stored: the column uses NULL to mean
// "no credential issued", so writing "" would make the issued/not-issued state
// machine read as issued while no password can ever match.
func (a *Accounts) Rotate(ctx context.Context, id int64, hash string, reset bool) error {
	if hash == "" {
		return errors.New("rotate requires a non-empty password hash")
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "UPDATE users SET dav_password_hash=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND is_active=1 AND (dav_password_hash IS NOT NULL)=?", hash, id, reset)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n > 0 {
		return tx.Commit()
	}
	var active int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM users WHERE id=? AND is_active=1", id).Scan(&active); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUserNotFound
		}
		return err
	}
	return ErrCredentialState
}
