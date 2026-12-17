// Package hostingdb membuat/menghapus database MySQL milik pelanggan
// shared hosting (fitur "Databases" di ThugPanel).
//
// Memakai koneksi TERPISAH (HOSTING_DB_DSN) dengan akun MySQL yang punya hak
// CREATE/DROP DATABASE dan CREATE/DROP USER. Akun aplikasi utama tidak perlu
// hak sebesar itu.
package hostingdb

import (
	"context"
	"fmt"
	"regexp"

	"github.com/jmoiron/sqlx"
)

// Nama database & user TIDAK bisa dikirim sebagai parameter (?) di SQL DDL,
// jadi wajib divalidasi super ketat sebelum disusun ke dalam query.
var identRe = regexp.MustCompile(`^u[0-9]{4,}_[a-z0-9]{1,16}$`)

// Password juga tidak bisa jadi parameter di CREATE USER (MariaDB menolak
// "IDENTIFIED BY ?"). Password dibuat sendiri oleh sistem (base64url), jadi
// cukup dipastikan hanya berisi karakter aman sebelum ditulis ke query.
var hostRe = regexp.MustCompile(`^[A-Za-z0-9.%_:-]{1,255}$`)

var passwordRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

func ValidIdent(s string) bool { return identRe.MatchString(s) && len(s) <= 32 }

type Provisioner struct {
	DB   *sqlx.DB
	Host string // host user MySQL, mis. "localhost"
}

// Create membuat database + user yang hanya punya akses ke database itu.
func (p *Provisioner) Create(ctx context.Context, dbName, dbUser, password string) error {
	if !ValidIdent(dbName) || !ValidIdent(dbUser) {
		return fmt.Errorf("nama database/user tidak valid")
	}
	if !hostRe.MatchString(p.Host) {
		return fmt.Errorf("HOSTING_DB_HOST tidak valid")
	}
	if !passwordRe.MatchString(password) {
		return fmt.Errorf("format password tidak aman")
	}
	conn, err := p.DB.Connx(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "CREATE DATABASE `"+dbName+"` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		return fmt.Errorf("create database: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "CREATE USER '"+dbUser+"'@'"+p.Host+"' IDENTIFIED BY '"+password+"'"); err != nil {
		_, _ = conn.ExecContext(ctx, "DROP DATABASE IF EXISTS `"+dbName+"`")
		return fmt.Errorf("create user: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "GRANT ALL PRIVILEGES ON `"+dbName+"`.* TO '"+dbUser+"'@'"+p.Host+"'"); err != nil {
		_ = p.Drop(ctx, dbName, dbUser)
		return fmt.Errorf("grant: %w", err)
	}
	return nil
}

// Drop menghapus database + user. Aman dipanggil walau sudah tidak ada.
func (p *Provisioner) Drop(ctx context.Context, dbName, dbUser string) error {
	if !ValidIdent(dbName) || !ValidIdent(dbUser) || !hostRe.MatchString(p.Host) {
		return fmt.Errorf("nama database/user/host tidak valid")
	}
	if _, err := p.DB.ExecContext(ctx, "DROP DATABASE IF EXISTS `"+dbName+"`"); err != nil {
		return fmt.Errorf("drop database: %w", err)
	}
	if _, err := p.DB.ExecContext(ctx, "DROP USER IF EXISTS '"+dbUser+"'@'"+p.Host+"'"); err != nil {
		return fmt.Errorf("drop user: %w", err)
	}
	return nil
}
