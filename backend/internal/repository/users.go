package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Errors returned by the account mutators. Handlers map these onto HTTP status.
var (
	ErrUsernameExists  = errors.New("username already exists")
	ErrLastActiveAdmin = errors.New("refusing to disable the last active administrator")
)

// CreateUserParams describes a new account. DAVHash is optional: a new account
// cannot use WebDAV until an administrator issues a credential.
type CreateUserParams struct {
	Username string
	Role     string
	WebHash  string
	DAVHash  string
	Quota    int64
}

// UserPatch carries a partial account update. A nil field is left unchanged.
type UserPatch struct {
	QuotaBytes *int64
	IsActive   *bool
}

// CreateUser inserts one account and returns its id.
//
// A duplicate name maps to ErrUsernameExists so the handler can answer 409
// without inspecting driver error text.
func (a *Accounts) CreateUser(ctx context.Context, params CreateUserParams) (int64, error) {
	return insertUser(ctx, a.db, params, "")
}

type userInserter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func insertUser(ctx context.Context, db userInserter, params CreateUserParams, email string) (int64, error) {
	if params.Username == "" || params.Quota <= 0 {
		return 0, errors.New("username and a positive quota are required")
	}
	if params.Role == "" {
		params.Role = "user"
	}
	result, err := db.ExecContext(ctx, `
		INSERT INTO users(username, role, web_password_hash, dav_password_hash, quota_bytes, email)
		VALUES (?, ?, ?, NULLIF(?, ''), ?, NULLIF(?, ''))
		ON CONFLICT DO NOTHING`,
		params.Username, params.Role, params.WebHash, params.DAVHash, params.Quota, email)
	if err != nil {
		return 0, fmt.Errorf("create account: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if count == 0 {
		if email != "" {
			return 0, ErrRegistrationConflict
		}
		return 0, ErrUsernameExists
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("read created account id: %w", err)
	}
	return id, nil
}

// DeleteUserRow removes an account row. It exists as the compensating action for
// a failed directory creation, not as a user-facing delete.
func (a *Accounts) DeleteUserRow(ctx context.Context, id int64) error {
	if _, err := a.db.ExecContext(ctx, "DELETE FROM users WHERE id = ?", id); err != nil {
		return fmt.Errorf("delete account: %w", err)
	}
	return nil
}

// ErrUserNotFound reports an account id that does not exist.
var ErrUserNotFound = errors.New("account not found")

// UpdateUser applies a partial update in one transaction.
//
// Disabling an account also deletes its sessions, so an operator who disables a
// user does not leave a live web session behind. The last-active-administrator
// guard runs inside the same transaction as the update, so two concurrent
// requests cannot each observe two admins and disable both.
func (a *Accounts) UpdateUser(ctx context.Context, id int64, patch UserPatch) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin account update: %w", err)
	}
	defer tx.Rollback()

	var (
		role   string
		active int
	)
	if err := tx.QueryRowContext(ctx,
		"SELECT role, is_active FROM users WHERE id = ?", id).
		Scan(&role, &active); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUserNotFound
		}
		return fmt.Errorf("read account: %w", err)
	}

	disabling := patch.IsActive != nil && !*patch.IsActive && active == 1
	if disabling && role == "admin" {
		var otherAdmins int
		if err := tx.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM users WHERE role = 'admin' AND is_active = 1 AND id <> ?", id).
			Scan(&otherAdmins); err != nil {
			return fmt.Errorf("count active administrators: %w", err)
		}
		if otherAdmins == 0 {
			return ErrLastActiveAdmin
		}
	}

	if patch.QuotaBytes != nil {
		if *patch.QuotaBytes <= 0 {
			return errors.New("quota must be positive")
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE users SET quota_bytes = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
			*patch.QuotaBytes, id); err != nil {
			return fmt.Errorf("update quota: %w", err)
		}
	}
	if patch.IsActive != nil {
		value := 0
		if *patch.IsActive {
			value = 1
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE users SET is_active = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
			value, id); err != nil {
			return fmt.Errorf("update account state: %w", err)
		}
		if !*patch.IsActive {
			// A disabled account must not keep a usable web session.
			if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", id); err != nil {
				return fmt.Errorf("clear sessions of disabled account: %w", err)
			}
		}
	}
	return tx.Commit()
}

// DeleteSession removes one session by its token digest. A missing row is not an
// error: logout is idempotent.
func (a *Accounts) DeleteSession(ctx context.Context, digest []byte) error {
	if _, err := a.db.ExecContext(ctx, "DELETE FROM sessions WHERE token_digest = ?", digest); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// ResetWebPassword stores a new web login hash and clears every session of that
// account in the same transaction.
//
// Clearing the sessions is the point of the operation: a password is reset
// because the old one may be known to someone else, and leaving their cookie
// valid would defeat the reset.
func (a *Accounts) ResetWebPassword(ctx context.Context, id int64, hash string) error {
	return a.updateWebPassword(ctx, hash, "id = ?", id)
}

// RecoverWebPassword only accepts the active account and credential that the code was issued for.
func (a *Accounts) RecoverWebPassword(ctx context.Context, id int64, email, previousHash, hash string) error {
	return a.updateWebPassword(ctx, hash, "id = ? AND email = ? AND web_password_hash = ? AND is_active = 1", id, email, previousHash)
}

func (a *Accounts) updateWebPassword(ctx context.Context, hash, condition string, id int64, matches ...any) error {
	if hash == "" {
		return errors.New("a password hash is required")
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin password reset: %w", err)
	}
	defer tx.Rollback()

	result, err := tx.ExecContext(ctx,
		"UPDATE users SET web_password_hash = ?, updated_at = CURRENT_TIMESTAMP WHERE "+condition, append([]any{hash, id}, matches...)...)
	if err != nil {
		return fmt.Errorf("update web password: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count updated accounts: %w", err)
	}
	if affected == 0 {
		return ErrUserNotFound
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", id); err != nil {
		return fmt.Errorf("clear sessions: %w", err)
	}
	return tx.Commit()
}

const userProjection = `SELECT id, username, role, quota_bytes, is_active,
	web_password_hash <> '', dav_password_hash IS NOT NULL,
	strftime('%Y-%m-%dT%H:%M:%SZ', created_at),
	strftime('%Y-%m-%dT%H:%M:%SZ', updated_at)
	FROM users`

func scanUser(row interface{ Scan(...any) error }) (UserSummary, error) {
	var user UserSummary
	err := row.Scan(&user.ID, &user.Username, &user.Role, &user.QuotaBytes, &user.IsActive,
		&user.HasWebLogin, &user.HasDAVPassword, &user.CreatedAt, &user.UpdatedAt)
	return user, err
}

// UserByID returns one account. used bytes come from storage, not this row.
func (a *Accounts) UserByID(ctx context.Context, id int64) (UserSummary, error) {
	user, err := scanUser(a.read.QueryRowContext(ctx, userProjection+" WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return user, ErrUserNotFound
	}
	if err != nil {
		return user, fmt.Errorf("read account: %w", err)
	}
	return user, nil
}

// UserSummary is one account as listed for the administrator.
//
// Usage bytes are deliberately absent: the live counters live in the storage
// package, and reading a cached value here would race with them. Callers join
// the storage snapshot onto these rows by username.
type UserSummary struct {
	ID         int64
	Username   string
	Role       string
	QuotaBytes uint64
	IsActive   bool
	// HasWebLogin reports whether the account can sign in to the web UI.
	HasWebLogin bool
	// HasDAVPassword reports whether a WebDAV credential has been issued.
	HasDAVPassword bool
	CreatedAt      string
	UpdatedAt      string
}

// ListUsers returns every account ordered by username, including disabled ones
// so the dashboard can show and re-enable them.
//
// The timestamps are formatted here because users.created_at is TEXT holding
// SQLite's "YYYY-MM-DD HH:MM:SS" form, while sync_logs.created_at is a DATETIME
// column the driver already renders as RFC3339. Normalising in SQL keeps both
// endpoints emitting the same shape to the browser.
func (a *Accounts) ListUsers(ctx context.Context) ([]UserSummary, error) {
	const query = userProjection + " ORDER BY username"
	rows, err := a.read.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	defer rows.Close()
	users := make([]UserSummary, 0, 8)
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("scan account: %w", err)
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate accounts: %w", err)
	}
	return users, nil
}

// ActiveSessionCount counts this user's live sessions using the database clock.
func (a *Accounts) ActiveSessionCount(ctx context.Context, id int64) (int, error) {
	var count int
	err := a.read.QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions WHERE user_id=? AND expires_at > unixepoch()", id).Scan(&count)
	return count, err
}

// ActiveSessions counts unexpired sessions per account so the dashboard can show
// who is currently signed in. Expired rows are ignored, not deleted here.
//
// The comparison uses SQLite's unixepoch() so it shares the clock with
// SaveSession's expiry check rather than relying on the process clock.
func (a *Accounts) ActiveSessions(ctx context.Context) (map[int64]int, error) {
	const query = `SELECT user_id, COUNT(*) FROM sessions WHERE expires_at > unixepoch() GROUP BY user_id`
	rows, err := a.read.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("count sessions: %w", err)
	}
	defer rows.Close()
	counts := make(map[int64]int)
	for rows.Next() {
		var id int64
		var count int
		if err := rows.Scan(&id, &count); err != nil {
			return nil, fmt.Errorf("scan session count: %w", err)
		}
		counts[id] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate session counts: %w", err)
	}
	return counts, nil
}
