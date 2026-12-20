package client

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/auth"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/provision"
)

var (
	ErrDomainLimit      = errors.New("kuota domain kustom sudah penuh")
	ErrDomainExists     = errors.New("domain sudah terdaftar")
	ErrBadDomain        = errors.New("format domain tidak valid")
	ErrDomainUnverified = errors.New("record TXT verifikasi belum ditemukan")
	ErrDomainExpired    = errors.New("kode verifikasi sudah kedaluwarsa; hapus domain lalu tambahkan ulang")
	ErrDomainDNS        = errors.New("DNS domain belum dapat diperiksa")
	ErrDomainDeleting   = errors.New("domain sedang dihapus dari layanan")
)

type CustomDomain struct {
	ID         uint64     `db:"id" json:"id"`
	Domain     string     `db:"domain" json:"domain"`
	Status     string     `db:"status" json:"status"`
	CreatedAt  time.Time  `db:"created_at" json:"created_at"`
	VerifiedAt *time.Time `db:"verified_at" json:"verified_at"`
}

type DomainChallenge struct {
	CustomDomain
	TXTName   string    `json:"txt_name"`
	TXTValue  string    `json:"txt_value"`
	ExpiresAt time.Time `json:"expires_at"`
}

type domainService struct {
	Status           string `db:"status"`
	ServiceType      string `db:"service_type"`
	PlatformHost     string `db:"domain"`
	ServerID         uint   `db:"server_id"`
	Username         string `db:"system_username"`
	PHPVersion       string `db:"php_version"`
	PHPRuntimeStatus string `db:"php_runtime_status"`
	MaxDomains       int    `db:"max_domains"`
}

func (c *Service) ownedDomainService(ctx context.Context, userID, serviceID uint64, q interface {
	GetContext(context.Context, any, string, ...any) error
}, lock bool) (*domainService, error) {
	query := `
		SELECT s.status, s.service_type, s.domain, s.server_id, s.system_username, s.php_version, s.php_runtime_status, p.max_domains
		FROM services s JOIN products p ON p.id = s.product_id
		WHERE s.id = ? AND s.user_id = ? AND s.status <> 'terminated'`
	if lock {
		query += ` FOR UPDATE`
	}
	var svc domainService
	err := q.GetContext(ctx, &svc, query, serviceID, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if svc.ServiceType != "shared_hosting" {
		return nil, ErrNotHosting
	}
	return &svc, nil
}

func (c *Service) ListDomains(ctx context.Context, userID, serviceID uint64) ([]CustomDomain, error) {
	if _, err := c.ownedDomainService(ctx, userID, serviceID, c.DB, false); err != nil {
		return nil, err
	}
	out := []CustomDomain{}
	err := c.DB.SelectContext(ctx, &out, `
		SELECT id, domain, status, created_at, verified_at
		FROM service_domains WHERE service_id = ? ORDER BY id`, serviceID)
	return out, err
}

func (c *Service) CreateDomain(ctx context.Context, userID, serviceID uint64, domain string) (*DomainChallenge, error) {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if !validCustomDomain(domain) {
		return nil, ErrBadDomain
	}

	tx, err := c.DB.BeginTxx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	svc, err := c.ownedDomainService(ctx, userID, serviceID, tx, true)
	if err != nil {
		return nil, err
	}
	if svc.Status != "active" {
		return nil, ErrNotActive
	}
	if domain == svc.PlatformHost {
		return nil, ErrBadDomain
	}
	var used int
	if err := tx.GetContext(ctx, &used, `SELECT COUNT(*) FROM service_domains WHERE service_id = ?`, serviceID); err != nil {
		return nil, err
	}
	if used >= svc.MaxDomains {
		return nil, ErrDomainLimit
	}
	var exists bool
	if err := tx.GetContext(ctx, &exists, `
		SELECT EXISTS(SELECT 1 FROM services WHERE domain = ?)
		   OR EXISTS(SELECT 1 FROM service_domains WHERE domain = ?)`, domain, domain); err != nil {
		return nil, err
	}
	if exists {
		return nil, ErrDomainExists
	}

	token, err := auth.RandomToken()
	if err != nil {
		return nil, err
	}
	expiresAt := time.Now().Add(24 * time.Hour)
	result, err := tx.ExecContext(ctx, `
		INSERT INTO service_domains (service_id, domain, verification_token_hash, verification_expires_at, status)
		VALUES (?, ?, ?, ?, 'pending_verification')`, serviceID, domain, auth.HashToken(token), expiresAt)
	if err != nil {
		return nil, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &DomainChallenge{
		CustomDomain: CustomDomain{ID: uint64(id), Domain: domain, Status: "pending_verification", CreatedAt: time.Now()},
		TXTName:      "_thugpanel-verify." + domain, TXTValue: token, ExpiresAt: expiresAt,
	}, nil
}

func (c *Service) VerifyDomain(ctx context.Context, userID, serviceID, domainID uint64) (*CustomDomain, error) {
	svc, err := c.ownedDomainService(ctx, userID, serviceID, c.DB, false)
	if err != nil {
		return nil, err
	}
	if svc.Status != "active" {
		return nil, ErrNotActive
	}
	if svc.PHPRuntimeStatus != "active" {
		return nil, ErrPHPNotReady
	}
	var domain struct {
		CustomDomain
		TokenHash sql.NullString `db:"verification_token_hash"`
		ExpiresAt sql.NullTime   `db:"verification_expires_at"`
	}
	err = c.DB.GetContext(ctx, &domain, `
		SELECT id, domain, status, created_at, verified_at, verification_token_hash, verification_expires_at
		FROM service_domains WHERE id = ? AND service_id = ?`, domainID, serviceID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if domain.Status == "active" {
		return &domain.CustomDomain, nil
	}
	if domain.Status == "pending_verification" {
		if !domain.TokenHash.Valid || !domain.ExpiresAt.Valid || time.Now().After(domain.ExpiresAt.Time) {
			return nil, ErrDomainExpired
		}
		lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		records, lookupErr := net.DefaultResolver.LookupTXT(lookupCtx, "_thugpanel-verify."+domain.Domain)
		cancel()
		if lookupErr != nil {
			if errors.Is(lookupErr, context.DeadlineExceeded) {
				return nil, ErrDomainDNS
			}
			return nil, ErrDomainUnverified
		}
		verified := false
		for _, record := range records {
			if subtle.ConstantTimeCompare([]byte(auth.HashToken(record)), []byte(domain.TokenHash.String)) == 1 {
				verified = true
				break
			}
		}
		if !verified {
			return nil, ErrDomainUnverified
		}
		if _, err := c.DB.ExecContext(ctx, `
			UPDATE service_domains SET status = 'verified', verified_at = CURRENT_TIMESTAMP,
			verification_token_hash = NULL, verification_expires_at = NULL
			WHERE id = ? AND service_id = ? AND status = 'pending_verification'`, domainID, serviceID); err != nil {
			return nil, err
		}
		domain.CustomDomain.Status = "verified"
	}
	// Kunci baris selama aksi agent agar verify/delete tidak saling silang.
	tx, err := c.DB.BeginTxx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var current string
	if err := tx.GetContext(ctx, &current, `SELECT status FROM service_domains WHERE id = ? AND service_id = ? FOR UPDATE`, domainID, serviceID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if current == "active" {
		domain.CustomDomain.Status = "active"
		return &domain.CustomDomain, nil
	}
	if current == "deleting" {
		return nil, ErrDomainDeleting
	}
	if current != "verified" {
		return nil, ErrDomainUnverified
	}
	// Status verified sengaja dapat dicoba ulang setelah agent gagal/timeout.
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	var result agent.Result
	cl, agentErr := c.Agents.ForServer(ctx, svc.ServerID)
	if agentErr == nil {
		result, agentErr = cl.Exec(ctx, agent.Request{Action: agent.ActionAddVhost, Username: svc.Username, Domain: domain.Domain, PHPVersion: svc.PHPVersion})
	}
	logCtx, cancelLog := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelLog()
	output := result.Output
	if agentErr != nil {
		output = strings.TrimSpace(output + "\nERROR: " + agentErr.Error())
	}
	if err := provision.InsertLog(logCtx, c.DB, serviceID, agent.ActionAddVhost, result.Command, output, agentErr == nil); err != nil {
		return nil, err
	}
	if agentErr != nil {
		return nil, fmt.Errorf("%w: %v", ErrAgentFailed, agentErr)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE service_domains SET status = 'active' WHERE id = ? AND service_id = ? AND status = 'verified'`, domainID, serviceID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	domain.CustomDomain.Status = "active"
	return &domain.CustomDomain, nil
}

func (c *Service) DeleteDomain(ctx context.Context, userID, serviceID, domainID uint64) error {
	svc, err := c.ownedDomainService(ctx, userID, serviceID, c.DB, false)
	if err != nil {
		return err
	}
	if svc.Status != "active" {
		return ErrNotActive
	}
	tx, err := c.DB.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var d struct{ Domain, Status string }
	err = tx.GetContext(ctx, &d, `SELECT domain, status FROM service_domains WHERE id = ? AND service_id = ? FOR UPDATE`, domainID, serviceID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if d.Status == "active" || d.Status == "deleting" {
		if d.Status != "deleting" {
			if _, err := tx.ExecContext(ctx, `UPDATE service_domains SET status = 'deleting' WHERE id = ? AND service_id = ? AND status = 'active'`, domainID, serviceID); err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
		defer cancel()
		var result agent.Result
		cl, agentErr := c.Agents.ForServer(ctx, svc.ServerID)
		if agentErr == nil {
			result, agentErr = cl.Exec(ctx, agent.Request{Action: agent.ActionRemoveVhost, Username: svc.Username, Domain: d.Domain})
		}
		logCtx, cancelLog := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelLog()
		output := result.Output
		if agentErr != nil {
			output = strings.TrimSpace(output + "\nERROR: " + agentErr.Error())
		}
		if err := provision.InsertLog(logCtx, c.DB, serviceID, agent.ActionRemoveVhost, result.Command, output, agentErr == nil); err != nil {
			return err
		}
		if agentErr != nil {
			return fmt.Errorf("%w: %v", ErrAgentFailed, agentErr)
		}
	} else {
		if _, err := tx.ExecContext(ctx, `DELETE FROM service_domains WHERE id = ? AND service_id = ?`, domainID, serviceID); err != nil {
			return err
		}
		return tx.Commit()
	}
	result, err := c.DB.ExecContext(ctx, `DELETE FROM service_domains WHERE id = ? AND service_id = ?`, domainID, serviceID)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

func validCustomDomain(domain string) bool {
	if len(domain) < 3 || len(domain) > 253 || net.ParseIP(domain) != nil || strings.ContainsAny(domain, ":/*\\") {
		return false
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z') && !(ch >= '0' && ch <= '9') && ch != '-' {
				return false
			}
		}
	}
	return true
}
