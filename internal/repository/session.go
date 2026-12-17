package repository

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jmoiron/sqlx"
)

// Session adalah baris user_sessions (satu refresh token = satu sesi login).
type Session struct {
	ID      uint64 `db:"id"`
	UserID  uint64 `db:"user_id"`
	Revoked bool   `db:"revoked"`
	Expired bool   `db:"expired"`
}

type SessionRepository struct {
	DB *sqlx.DB
}

// Waktu (NOW(), expires_at) selalu dihitung di sisi database supaya tidak
// ada selisih zona waktu antara Go dan MySQL.

func (r *SessionRepository) Create(ctx context.Context, ex sqlx.ExecerContext, userID uint64, tokenHash, ip, ua string, ttlSeconds int64) error {
	if ex == nil {
		ex = r.DB
	}
	_, err := ex.ExecContext(ctx,
		`INSERT INTO user_sessions (user_id, token_hash, ip_address, user_agent, expires_at)
		 VALUES (?, ?, ?, ?, NOW() + INTERVAL ? SECOND)`,
		userID, tokenHash, ip, truncate(ua, 255), ttlSeconds)
	return err
}

// FindByHashForUpdate mengunci baris sesi selama transaksi refresh, supaya
// dua request refresh bersamaan dengan token yang sama tidak sama-sama lolos.
func (r *SessionRepository) FindByHashForUpdate(ctx context.Context, tx *sqlx.Tx, tokenHash string) (*Session, error) {
	var s Session
	err := tx.GetContext(ctx, &s,
		`SELECT id, user_id, revoked_at IS NOT NULL AS revoked, expires_at <= NOW() AS expired
		 FROM user_sessions WHERE token_hash = ? FOR UPDATE`, tokenHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (r *SessionRepository) Revoke(ctx context.Context, ex sqlx.ExecerContext, id uint64) error {
	_, err := ex.ExecContext(ctx, `UPDATE user_sessions SET revoked_at = NOW() WHERE id = ? AND revoked_at IS NULL`, id)
	return err
}

// RevokeByHash dipakai saat logout.
func (r *SessionRepository) RevokeByHash(ctx context.Context, tokenHash string) error {
	_, err := r.DB.ExecContext(ctx, `UPDATE user_sessions SET revoked_at = NOW() WHERE token_hash = ? AND revoked_at IS NULL`, tokenHash)
	return err
}

// RevokeAllForUser dipakai jika refresh token lama dipakai ulang
// (tanda token dicuri): semua sesi user itu dicabut.
func (r *SessionRepository) RevokeAllForUser(ctx context.Context, ex sqlx.ExecerContext, userID uint64) error {
	_, err := ex.ExecContext(ctx, `UPDATE user_sessions SET revoked_at = NOW() WHERE user_id = ? AND revoked_at IS NULL`, userID)
	return err
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
