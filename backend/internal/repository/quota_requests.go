package repository

import (
	"context"
	"database/sql"
	"errors"
)

var ErrQuotaRequest = errors.New("quota request conflicts with current state")

type QuotaRequest struct {
	ID       int64  `json:"id"`
	UserID   int64  `json:"user_id"`
	Username string `json:"username"`
	Target   int64  `json:"target_bytes"`
	Current  int64  `json:"quota_bytes"`
	Used     int64  `json:"used_bytes"`
	Granted  int64  `json:"granted_bytes"`
	Reason   string `json:"reason"`
	Status   string `json:"status"`
	Note     string `json:"note"`
	Created  string `json:"created_at"`
}

const quotaProjection = `SELECT q.id,u.id,u.username,q.target_bytes,u.quota_bytes,u.used_bytes,q.granted_bytes,
 q.reason,q.status,q.note,strftime('%Y-%m-%dT%H:%M:%SZ',q.created_at)
 FROM quota_requests q JOIN users u ON u.id=q.user_id `

func scanQuota(row interface{ Scan(...any) error }) (QuotaRequest, error) {
	var q QuotaRequest
	err := row.Scan(&q.ID, &q.UserID, &q.Username, &q.Target, &q.Current, &q.Used, &q.Granted, &q.Reason, &q.Status, &q.Note, &q.Created)
	return q, err
}
func (a *Accounts) LatestQuota(ctx context.Context, user int64) (*QuotaRequest, error) {
	q, err := scanQuota(a.read.QueryRowContext(ctx, quotaProjection+" WHERE u.id=? ORDER BY q.id DESC LIMIT 1", user))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &q, err
}
func (a *Accounts) SubmitQuota(ctx context.Context, user, target int64, reason string) error {
	res, err := a.db.ExecContext(ctx, `INSERT INTO quota_requests(user_id,target_bytes,reason)
 SELECT id,?,? FROM users WHERE id=? AND is_active=1 AND quota_bytes<?
 ON CONFLICT(user_id) WHERE status='pending' DO NOTHING`, target, reason, user, target)
	return requireQuotaChange(res, err)
}
func requireQuotaChange(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrQuotaRequest
	}
	return err
}
func (a *Accounts) PendingQuotaCount(ctx context.Context) (int, error) {
	var n int
	err := a.read.QueryRowContext(ctx, "SELECT COUNT(*) FROM quota_requests WHERE status='pending'").Scan(&n)
	return n, err
}
func (a *Accounts) PendingQuota(ctx context.Context) ([]QuotaRequest, error) {
	rows, err := a.read.QueryContext(ctx, quotaProjection+" WHERE q.status='pending' ORDER BY q.id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []QuotaRequest{}
	for rows.Next() {
		q, err := scanQuota(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, q)
	}
	return result, rows.Err()
}
func (a *Accounts) QuotaByID(ctx context.Context, id int64) (QuotaRequest, error) {
	return scanQuota(a.read.QueryRowContext(ctx, quotaProjection+" WHERE q.id=?", id))
}

// ResolveQuota runs under the account storage lock when granting more space.
// The conditional UPDATE also protects against an intervening manual increase.
func (a *Accounts) ResolveQuota(ctx context.Context, q QuotaRequest, reviewer, grant int64, status, note string) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "UPDATE quota_requests SET status=?,granted_bytes=?,reviewer_id=?,note=? WHERE id=? AND status='pending'", status, grant, reviewer, note, q.ID)
	if err = requireQuotaChange(res, err); err != nil {
		return err
	}
	if status == "approved" {
		res, err = tx.ExecContext(ctx, "UPDATE users SET quota_bytes=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND is_active=1 AND quota_bytes<?", grant, q.UserID, grant)
		if err = requireQuotaChange(res, err); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type Transfer struct {
	Method string `json:"method"`
	Bytes  int64  `json:"bytes"`
	Time   string `json:"time"`
}

func (a *Accounts) LastTransfer(ctx context.Context, user int64) (*Transfer, error) {
	var t Transfer
	err := a.read.QueryRowContext(ctx, `SELECT method,file_size,strftime('%Y-%m-%dT%H:%M:%SZ',created_at) FROM sync_logs
 WHERE user_id=? AND method IN ('GET','PUT') AND status_code IN (200,201,204) AND aborted=0 AND path GLOB '*.zip' ORDER BY id DESC LIMIT 1`, user).Scan(&t.Method, &t.Bytes, &t.Time)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &t, err
}
