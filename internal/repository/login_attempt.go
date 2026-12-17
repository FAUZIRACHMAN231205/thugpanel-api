package repository

import (
	"context"

	"github.com/jmoiron/sqlx"
)

// LoginAttemptRepository mencatat login GAGAL untuk rate limiter.
// Tabel login_attempts tidak punya FK; identifier = email (huruf kecil).
type LoginAttemptRepository struct {
	DB *sqlx.DB
}

// CountRecent mengembalikan jumlah gagal per email dan per IP dalam
// windowMinutes terakhir.
func (r *LoginAttemptRepository) CountRecent(ctx context.Context, email, ip string, windowMinutes int) (byEmail, byIP int, err error) {
	err = r.DB.QueryRowxContext(ctx, `
		SELECT
		  (SELECT COUNT(*) FROM login_attempts WHERE identifier = ? AND attempted_at > NOW() - INTERVAL ? MINUTE),
		  (SELECT COUNT(*) FROM login_attempts WHERE ip_address = ? AND attempted_at > NOW() - INTERVAL ? MINUTE)`,
		email, windowMinutes, ip, windowMinutes).Scan(&byEmail, &byIP)
	return
}

func (r *LoginAttemptRepository) RecordFailure(ctx context.Context, email, ip string) error {
	_, err := r.DB.ExecContext(ctx, `INSERT INTO login_attempts (identifier, ip_address) VALUES (?, ?)`, email, ip)
	return err
}

// ClearForEmail dipanggil setelah login sukses, supaya hitungan gagal
// untuk email itu mulai dari nol lagi.
func (r *LoginAttemptRepository) ClearForEmail(ctx context.Context, email string) error {
	_, err := r.DB.ExecContext(ctx, `DELETE FROM login_attempts WHERE identifier = ?`, email)
	return err
}
