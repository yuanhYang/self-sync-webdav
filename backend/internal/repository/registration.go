package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var (
	ErrInviteRequired       = errors.New("registration invite required")
	ErrInvalidInvite        = errors.New("registration invite invalid")
	ErrRegistrationConflict = errors.New("registration username or email already exists")
)

type RegistrationInvite struct {
	ID        int64     `json:"id"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (a *Accounts) RegistrationInviteRequired(ctx context.Context) (bool, error) {
	var required bool
	err := a.read.QueryRowContext(ctx, "SELECT invite_required FROM registration_settings WHERE id = 1").Scan(&required)
	return required, err
}

func (a *Accounts) SetRegistrationInviteRequired(ctx context.Context, required bool) error {
	_, err := a.db.ExecContext(ctx, "UPDATE registration_settings SET invite_required = ? WHERE id = 1", required)
	return err
}

func (a *Accounts) AvailableRegistrationInvite(ctx context.Context, digest []byte) (bool, error) {
	var found bool
	err := a.read.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM registration_invites WHERE digest = ? AND used_by IS NULL AND expires_at > ?)`,
		digest, time.Now().Unix()).Scan(&found)
	return found, err
}

func (a *Accounts) CreateRegistrationInvite(ctx context.Context, digest []byte, expiresAt time.Time) (RegistrationInvite, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return RegistrationInvite{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM registration_invites WHERE expires_at <= ?", time.Now().Unix()); err != nil {
		return RegistrationInvite{}, err
	}
	invite := RegistrationInvite{ExpiresAt: expiresAt}
	err = tx.QueryRowContext(ctx, `
		INSERT INTO registration_invites(digest, expires_at) VALUES (?, ?) RETURNING id`,
		digest, expiresAt.Unix()).Scan(&invite.ID)
	if err != nil {
		return RegistrationInvite{}, err
	}
	return invite, tx.Commit()
}

func (a *Accounts) RegistrationInvites(ctx context.Context) ([]RegistrationInvite, error) {
	rows, err := a.read.QueryContext(ctx, `
		SELECT id, expires_at FROM registration_invites
		WHERE used_by IS NULL AND expires_at > ? ORDER BY id DESC`, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	invites := []RegistrationInvite{}
	for rows.Next() {
		var invite RegistrationInvite
		var expires int64
		if err := rows.Scan(&invite.ID, &expires); err != nil {
			return nil, err
		}
		invite.ExpiresAt = time.Unix(expires, 0).UTC()
		invites = append(invites, invite)
	}
	return invites, rows.Err()
}

func (a *Accounts) RevokeRegistrationInvite(ctx context.Context, id int64) error {
	_, err := a.db.ExecContext(ctx, "DELETE FROM registration_invites WHERE id = ?", id)
	return err
}

// RegisterUser commits the account and invite redemption together. If storage
// initialization fails, DeleteUserRow also releases the invite via its foreign key.
func (a *Accounts) RegisterUser(ctx context.Context, params CreateUserParams, email string, digest []byte) (int64, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	if len(digest) == 0 {
		var required bool
		if err := tx.QueryRowContext(ctx, "SELECT invite_required FROM registration_settings WHERE id = 1").Scan(&required); err != nil {
			return 0, err
		}
		if required {
			return 0, ErrInviteRequired
		}
	}
	params.Role = "user"
	id, err := insertUser(ctx, tx, params, email)
	if err != nil {
		return 0, err
	}
	if len(digest) != 0 {
		var inviteID int64
		err := tx.QueryRowContext(ctx, `
			UPDATE registration_invites SET used_by = ?
			WHERE digest = ? AND used_by IS NULL AND expires_at > ? RETURNING id`,
			id, digest, time.Now().Unix()).Scan(&inviteID)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrInvalidInvite
		}
		if err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

// RecoveryAccount returns only accounts with a verified registration email and an active web login.
func (a *Accounts) RecoveryAccount(ctx context.Context, email string) (int64, string, error) {
	var id int64
	var hash string
	err := a.read.QueryRowContext(ctx, "SELECT id, web_password_hash FROM users WHERE email = ? AND is_active = 1 AND web_password_hash <> ''", email).Scan(&id, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	return id, hash, err
}
