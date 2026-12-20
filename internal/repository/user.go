package repository

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jmoiron/sqlx"
)

var ErrNotFound = errors.New("data tidak ditemukan")

type User struct {
	ID           uint64         `db:"id"`
	Name         string         `db:"name"`
	Email        string         `db:"email"`
	PasswordHash string         `db:"password_hash"`
	Phone        sql.NullString `db:"phone"`
	Role         string         `db:"role"`   // admin | client
	Status       string         `db:"status"` // active | suspended
}

type UserRepository struct {
	DB *sqlx.DB
}

const userColumns = `id, name, email, password_hash, phone, role, status`

func (r *UserRepository) FindByEmail(ctx context.Context, email string) (*User, error) {
	return r.findOne(ctx, `SELECT `+userColumns+` FROM users WHERE email = ?`, email)
}

func (r *UserRepository) FindByID(ctx context.Context, id uint64) (*User, error) {
	return r.findOne(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, id)
}

// FindFirstActiveByRole hanya dipakai untuk pemilih peran pengembangan lokal.
// Untuk role client, utamakan akun yang memiliki layanan aktif agar alur UI
// lokal dapat langsung menampilkan data layanan nyata.
func (r *UserRepository) FindFirstActiveByRole(ctx context.Context, role string) (*User, error) {
	if role != "admin" && role != "client" {
		return nil, ErrNotFound
	}
	query := `SELECT u.id, u.name, u.email, u.password_hash, u.phone, u.role, u.status
		FROM users u WHERE u.role = ? AND u.status = 'active'
		ORDER BY CASE WHEN u.role = 'client' THEN
			(SELECT COUNT(*) FROM services s WHERE s.user_id = u.id AND s.status = 'active')
			ELSE 0 END DESC, u.id ASC LIMIT 1`
	return r.findOne(ctx, query, role)
}

func (r *UserRepository) findOne(ctx context.Context, q string, arg any) (*User, error) {
	var u User
	if err := r.DB.GetContext(ctx, &u, q, arg); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &u, nil
}

// CreateAdmin dipakai oleh perintah seed-admin.
func (r *UserRepository) CreateAdmin(ctx context.Context, name, email, passwordHash string) (uint64, error) {
	res, err := r.DB.ExecContext(ctx,
		`INSERT INTO users (name, email, password_hash, role, status) VALUES (?, ?, ?, 'admin', 'active')`,
		name, email, passwordHash)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	return uint64(id), err
}
