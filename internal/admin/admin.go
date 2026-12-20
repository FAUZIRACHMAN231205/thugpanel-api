// Package admin: data untuk dashboard admin ThugPanel.
//
// Semua fungsi di sini hanya dipanggil dari route /api/admin yang dijaga
// middleware RequireRole("admin"). Kolom rahasia (password_hash,
// agent_secret_encrypted, root_password_encrypted, token) TIDAK PERNAH
// dipilih di query, supaya tidak mungkin ikut terkirim ke frontend.
package admin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
)

var (
	ErrNotFound     = errors.New("data tidak ditemukan")
	ErrSelf         = errors.New("admin tidak bisa menangguhkan akunnya sendiri")
	ErrTargetAdmin  = errors.New("akun admin lain tidak bisa ditangguhkan dari panel")
	ErrBadStatus    = errors.New("status harus active atau suspended")
	ErrNothingToSet = errors.New("tidak ada data yang diubah")
	ErrServiceState = errors.New("layanan tidak dapat diterminasi dari status saat ini")
	ErrRetryState   = errors.New("layanan belum siap untuk retry provisioning")
	ErrRetryQueued  = errors.New("retry provisioning sudah masuk antrean")
)

type Service struct {
	DB *sqlx.DB
}

// RequestTermination memindahkan layanan yang bisa dihentikan ke antrean worker.
// Layanan terminating menerima permintaan ulang secara idempoten.
func (s *Service) RequestTermination(ctx context.Context, serviceID uint64) (string, error) {
	tx, err := s.DB.BeginTxx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var status string
	err = tx.GetContext(ctx, &status, `SELECT status FROM services WHERE id = ? FOR UPDATE`, serviceID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if status == "terminating" {
		return status, tx.Commit()
	}
	if status != "active" && status != "suspended" {
		return "", ErrServiceState
	}
	if _, err := tx.ExecContext(ctx, `UPDATE services SET status = 'terminating' WHERE id = ?`, serviceID); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return "terminating", nil
}

// RequestProvisioningRetry mencatat permintaan retry admin sebagai marker audit.
// Worker memulai hitung ulang batas otomatis setelah marker ini; log sebelumnya
// tetap dipertahankan untuk audit.
func (s *Service) RequestProvisioningRetry(ctx context.Context, adminID, serviceID uint64) error {
	tx, err := s.DB.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var svc struct {
		Status string `db:"status"`
		Type   string `db:"service_type"`
		Paid   bool   `db:"has_paid_invoice"`
	}
	err = tx.GetContext(ctx, &svc, `
		SELECT s.status, s.service_type,
		       EXISTS(SELECT 1 FROM invoices i WHERE i.service_id = s.id AND i.status = 'paid') AS has_paid_invoice
		FROM services s WHERE s.id = ? FOR UPDATE`, serviceID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if svc.Status != "provisioning" || !svc.Paid {
		return ErrRetryState
	}

	var latest struct {
		ID        uint64 `db:"id"`
		Action    string `db:"action"`
		IsSuccess bool   `db:"is_success"`
	}
	err = tx.GetContext(ctx, &latest, `
		SELECT id, action, is_success FROM provisioning_logs
		WHERE service_id = ? AND action IN ('create_vps', 'create_hosting')
		ORDER BY id DESC LIMIT 1`, serviceID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrRetryState
	}
	if err != nil {
		return err
	}
	expectedAction := "create_hosting"
	if svc.Type == "vps" {
		expectedAction = "create_vps"
	}
	if latest.Action != expectedAction || latest.IsSuccess {
		return ErrRetryState
	}

	var lastRetryID uint64
	if err := tx.GetContext(ctx, &lastRetryID, `
		SELECT COALESCE(MAX(id), 0) FROM provisioning_logs
		WHERE service_id = ? AND action = 'retry_provisioning' AND is_success = 1`, serviceID); err != nil {
		return err
	}
	if lastRetryID > latest.ID {
		return ErrRetryQueued
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO provisioning_logs (service_id, action, command_executed, output_log, is_success)
		VALUES (?, 'retry_provisioning', 'admin request', ?, TRUE)`,
		serviceID, fmt.Sprintf("Retry manual diminta admin #%d; seluruh log percobaan sebelumnya dipertahankan.", adminID))
	if err != nil {
		return err
	}
	return tx.Commit()
}

type ClientServiceRow struct {
	ID        uint64    `db:"id" json:"id"`
	Type      string    `db:"service_type" json:"service_type"`
	Product   string    `db:"product_name" json:"product_name"`
	Domain    string    `db:"domain" json:"domain"`
	Status    string    `db:"status" json:"status"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

func (s *Service) ListClientServices(ctx context.Context, userID uint64) ([]ClientServiceRow, error) {
	var role string
	err := s.DB.GetContext(ctx, &role, `SELECT role FROM users WHERE id = ?`, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows := []ClientServiceRow{}
	err = s.DB.SelectContext(ctx, &rows, `SELECT s.id, s.service_type, p.name AS product_name,
		s.domain, s.status, s.created_at FROM services s JOIN products p ON p.id = s.product_id
		WHERE s.user_id = ? ORDER BY s.id DESC`, userID)
	return rows, err
}

// ---- Pagination ----

// Page: parameter halaman dari query string (?page=1&per_page=20).
type Page struct {
	Page    int
	PerPage int
}

func (p Page) Normalize() Page {
	if p.Page < 1 {
		p.Page = 1
	}
	if p.PerPage < 1 {
		p.PerPage = 20
	}
	if p.PerPage > 100 {
		p.PerPage = 100
	}
	return p
}

func (p Page) offset() int { return (p.Page - 1) * p.PerPage }

// List: bentuk respons daftar berhalaman.
type List[T any] struct {
	Items   []T `json:"items"`
	Page    int `json:"page"`
	PerPage int `json:"per_page"`
	Total   int `json:"total"`
}

func newList[T any](items []T, p Page, total int) List[T] {
	if items == nil {
		items = []T{}
	}
	return List[T]{Items: items, Page: p.Page, PerPage: p.PerPage, Total: total}
}

// ---- Overview ----

type Overview struct {
	Clients struct {
		Total     int `db:"total" json:"total"`
		Active    int `db:"active" json:"active"`
		Suspended int `db:"suspended" json:"suspended"`
	} `json:"clients"`
	Services struct {
		Pending      int `db:"pending" json:"pending"`
		Provisioning int `db:"provisioning" json:"provisioning"`
		Active       int `db:"active" json:"active"`
		Suspended    int `db:"suspended" json:"suspended"`
		Terminated   int `db:"terminated_count" json:"terminated"`
	} `json:"services"`
	Revenue struct {
		Total     float64 `db:"total" json:"total"`
		ThisMonth float64 `db:"this_month" json:"this_month"`
	} `json:"revenue"`
	UnpaidInvoices        int `json:"unpaid_invoices"`
	FailedProvisioning24h int `json:"failed_provisioning_24h"`
}

func (s *Service) Overview(ctx context.Context) (*Overview, error) {
	o := &Overview{}
	if err := s.DB.GetContext(ctx, &o.Clients, `
		SELECT COUNT(*) AS total,
		       COALESCE(SUM(status = 'active'), 0) AS active,
		       COALESCE(SUM(status = 'suspended'), 0) AS suspended
		FROM users WHERE role = 'client'`); err != nil {
		return nil, err
	}
	if err := s.DB.GetContext(ctx, &o.Services, `
		SELECT COALESCE(SUM(status = 'pending'), 0) AS pending,
		       COALESCE(SUM(status = 'provisioning'), 0) AS provisioning,
		       COALESCE(SUM(status = 'active'), 0) AS active,
		       COALESCE(SUM(status = 'suspended'), 0) AS suspended,
		       COALESCE(SUM(status = 'terminated'), 0) AS terminated_count
		FROM services`); err != nil {
		return nil, err
	}
	monthStart := time.Now().Format("2006-01") + "-01"
	if err := s.DB.GetContext(ctx, &o.Revenue, `
		SELECT COALESCE(SUM(total_amount), 0) AS total,
		       COALESCE(SUM(CASE WHEN paid_at >= ? THEN total_amount ELSE 0 END), 0) AS this_month
		FROM invoices WHERE status = 'paid'`, monthStart); err != nil {
		return nil, err
	}
	if err := s.DB.GetContext(ctx, &o.UnpaidInvoices,
		`SELECT COUNT(*) FROM invoices WHERE status = 'unpaid'`); err != nil {
		return nil, err
	}
	if err := s.DB.GetContext(ctx, &o.FailedProvisioning24h, `
		SELECT COUNT(*) FROM provisioning_logs
		WHERE is_success = FALSE AND created_at >= NOW() - INTERVAL 1 DAY`); err != nil {
		return nil, err
	}
	return o, nil
}

// ---- Users ----

type UserRow struct {
	ID             uint64    `db:"id" json:"id"`
	Name           string    `db:"name" json:"name"`
	Email          string    `db:"email" json:"email"`
	Phone          *string   `db:"phone" json:"phone"`
	Role           string    `db:"role" json:"role"`
	Status         string    `db:"status" json:"status"`
	ServicesCount  int       `db:"services_count" json:"services_count"`
	ActiveServices int       `db:"active_services" json:"active_services"`
	CreatedAt      time.Time `db:"created_at" json:"created_at"`
}

type UserFilter struct {
	Role   string // admin | client | "" (semua)
	Status string // active | suspended | ""
	Query  string // cari di nama / email
}

func (s *Service) ListUsers(ctx context.Context, f UserFilter, p Page) (List[UserRow], error) {
	p = p.Normalize()
	where, args := []string{"1=1"}, []any{}
	if f.Role != "" {
		where, args = append(where, "u.role = ?"), append(args, f.Role)
	}
	if f.Status != "" {
		where, args = append(where, "u.status = ?"), append(args, f.Status)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + escapeLike(q) + "%"
		where, args = append(where, "(u.name LIKE ? OR u.email LIKE ?)"), append(args, like, like)
	}
	cond := strings.Join(where, " AND ")

	var total int
	if err := s.DB.GetContext(ctx, &total, `SELECT COUNT(*) FROM users u WHERE `+cond, args...); err != nil {
		return List[UserRow]{}, err
	}
	var rows []UserRow
	err := s.DB.SelectContext(ctx, &rows, `
		SELECT u.id, u.name, u.email, u.phone, u.role, u.status, u.created_at,
		       COUNT(s.id) AS services_count,
		       COALESCE(SUM(s.status = 'active'), 0) AS active_services
		FROM users u LEFT JOIN services s ON s.user_id = u.id
		WHERE `+cond+`
		GROUP BY u.id
		ORDER BY u.id DESC
		LIMIT ? OFFSET ?`, append(args, p.PerPage, p.offset())...)
	return newList(rows, p, total), err
}

// SetUserStatus mengubah status akun. Saat ditangguhkan, semua sesi login
// user itu dicabut, sehingga refresh token lamanya tidak bisa dipakai lagi.
// (Access token yang sudah terbit juga langsung ditolak, karena middleware
// Authenticate mengecek status user di DB pada setiap request.)
func (s *Service) SetUserStatus(ctx context.Context, adminID, userID uint64, status string) (*UserRow, error) {
	if status != "active" && status != "suspended" {
		return nil, ErrBadStatus
	}
	if userID == adminID && status == "suspended" {
		return nil, ErrSelf
	}
	tx, err := s.DB.BeginTxx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var role string
	err = tx.GetContext(ctx, &role, `SELECT role FROM users WHERE id = ? FOR UPDATE`, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if role == "admin" && userID != adminID {
		return nil, ErrTargetAdmin
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET status = ? WHERE id = ?`, status, userID); err != nil {
		return nil, err
	}
	if status == "suspended" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE user_sessions SET revoked_at = NOW() WHERE user_id = ? AND revoked_at IS NULL`, userID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	var u UserRow
	err = s.DB.GetContext(ctx, &u, `
		SELECT u.id, u.name, u.email, u.phone, u.role, u.status, u.created_at,
		       COUNT(s.id) AS services_count,
		       COALESCE(SUM(s.status = 'active'), 0) AS active_services
		FROM users u LEFT JOIN services s ON s.user_id = u.id
		WHERE u.id = ? GROUP BY u.id`, userID)
	return &u, err
}

// ---- Servers ----

type ServerRow struct {
	ID                  uint                    `db:"id" json:"id"`
	Name                string                  `db:"name" json:"name"`
	IPAddress           string                  `db:"ip_address" json:"ip_address"`
	OSType              string                  `db:"os_type" json:"os_type"`
	WebServer           string                  `db:"web_server" json:"web_server"`
	AgentEndpoint       string                  `db:"agent_endpoint" json:"agent_endpoint"`
	MaxVPSSlots         int                     `db:"max_vps_slots" json:"max_vps_slots"`
	MaxHostingSlots     int                     `db:"max_hosting_slots" json:"max_hosting_slots"`
	UsedVPSSlots        int                     `db:"used_vps_slots" json:"used_vps_slots"`
	UsedHosting         int                     `db:"used_hosting_slots" json:"used_hosting_slots"`
	VPSRAMReserveMB     int                     `db:"vps_ram_reserve_mb" json:"vps_ram_reserve_mb"`
	VPSStorageReserveGB int                     `db:"vps_storage_reserve_gb" json:"vps_storage_reserve_gb"`
	CapacityStatus      string                  `json:"capacity_status"`
	Capacity            *agent.CapacitySnapshot `json:"capacity,omitempty"`
	IsActive            bool                    `db:"is_active" json:"is_active"`
	CreatedAt           time.Time               `db:"created_at" json:"created_at"`
}

// ListServers: slot terpakai dihitung sama seperti di checkout
// (status selain 'terminated', termasuk yang masih pending).
func (s *Service) ListServers(ctx context.Context) ([]ServerRow, error) {
	var rows []ServerRow
	err := s.DB.SelectContext(ctx, &rows, `
		SELECT sv.id, sv.name, sv.ip_address, sv.os_type, sv.web_server, sv.agent_endpoint,
		       sv.max_vps_slots, sv.max_hosting_slots, sv.vps_ram_reserve_mb, sv.vps_storage_reserve_gb,
	       sv.is_active, sv.created_at,
		       COALESCE(SUM(s.service_type = 'vps' AND s.status <> 'terminated'), 0) AS used_vps_slots,
		       COALESCE(SUM(s.service_type = 'shared_hosting' AND s.status <> 'terminated'), 0) AS used_hosting_slots
		FROM servers sv LEFT JOIN services s ON s.server_id = sv.id
		GROUP BY sv.id
		ORDER BY sv.id`)
	if rows == nil {
		rows = []ServerRow{}
	}
	return rows, err
}

// ---- Products ----

type ProductRow struct {
	ID           uint      `db:"id" json:"id"`
	ServerID     uint      `db:"server_id" json:"server_id"`
	ServerName   string    `db:"server_name" json:"server_name"`
	Type         string    `db:"type" json:"type"`
	Name         string    `db:"name" json:"name"`
	CPUCores     int       `db:"cpu_cores" json:"cpu_cores"`
	RAMMB        int       `db:"ram_mb" json:"ram_mb"`
	DiskGB       int       `db:"disk_gb" json:"disk_gb"`
	BandwidthGB  int       `db:"bandwidth_gb" json:"bandwidth_gb"`
	MaxDatabases int       `db:"max_databases" json:"max_databases"`
	MaxDomains   int       `db:"max_domains" json:"max_domains"`
	ShellAccess  bool      `db:"shell_access" json:"shell_access"`
	PriceMonthly float64   `db:"price_monthly" json:"price_monthly"`
	IsActive     bool      `db:"is_active" json:"is_active"`
	ActiveCount  int       `db:"active_services" json:"active_services"`
	UpdatedAt    time.Time `db:"updated_at" json:"updated_at"`
}

const productSelect = `
	SELECT p.id, p.server_id, sv.name AS server_name, p.type, p.name, p.cpu_cores, p.ram_mb,
	       p.disk_gb, p.bandwidth_gb, p.max_databases, p.max_domains, p.shell_access,
	       p.price_monthly, p.is_active, p.updated_at,
	       (SELECT COUNT(*) FROM services s WHERE s.product_id = p.id AND s.status <> 'terminated') AS active_services
	FROM products p JOIN servers sv ON sv.id = p.server_id`

// ListProducts: termasuk produk nonaktif (beda dengan /api/products publik).
func (s *Service) ListProducts(ctx context.Context) ([]ProductRow, error) {
	var rows []ProductRow
	err := s.DB.SelectContext(ctx, &rows, productSelect+` ORDER BY p.id`)
	if rows == nil {
		rows = []ProductRow{}
	}
	return rows, err
}

// ProductUpdate: semua field opsional; hanya yang dikirim yang diubah.
// type dan server_id sengaja tidak bisa diubah karena layanan yang sudah
// berjalan bergantung pada keduanya.
type ProductUpdate struct {
	Name         *string  `json:"name"`
	CPUCores     *int     `json:"cpu_cores"`
	RAMMB        *int     `json:"ram_mb"`
	DiskGB       *int     `json:"disk_gb"`
	BandwidthGB  *int     `json:"bandwidth_gb"`
	MaxDatabases *int     `json:"max_databases"`
	MaxDomains   *int     `json:"max_domains"`
	ShellAccess  *bool    `json:"shell_access"`
	PriceMonthly *float64 `json:"price_monthly"`
	IsActive     *bool    `json:"is_active"`
}

// Validate mengembalikan error per field (kosong = valid). Batas angka
// mengikuti tipe kolom di schema.sql (TINYINT UNSIGNED = maks 255).
func (u ProductUpdate) Validate() map[string]string {
	errs := map[string]string{}
	if u.Name != nil {
		n := strings.TrimSpace(*u.Name)
		if len(n) < 3 || len(n) > 100 {
			errs["name"] = "Nama produk 3-100 karakter"
		}
	}
	checkInt := func(field string, v *int, min, max int) {
		if v != nil && (*v < min || *v > max) {
			errs[field] = fmt.Sprintf("Harus antara %d dan %d", min, max)
		}
	}
	checkInt("cpu_cores", u.CPUCores, 1, 255)
	checkInt("ram_mb", u.RAMMB, 128, 1048576)
	checkInt("disk_gb", u.DiskGB, 1, 100000)
	checkInt("bandwidth_gb", u.BandwidthGB, 1, 1000000)
	checkInt("max_databases", u.MaxDatabases, 0, 255)
	checkInt("max_domains", u.MaxDomains, 0, 255)
	if u.PriceMonthly != nil {
		p := *u.PriceMonthly
		if p < 1000 || p > 100000000 || p != float64(int64(p)) {
			errs["price_monthly"] = "Harga bulanan harus bilangan bulat Rp1.000 - Rp100.000.000"
		}
	}
	return errs
}

func (s *Service) UpdateProduct(ctx context.Context, id uint64, u ProductUpdate) (*ProductRow, error) {
	sets, args := []string{}, []any{}
	add := func(col string, v any) { sets, args = append(sets, col+" = ?"), append(args, v) }
	if u.Name != nil {
		add("name", strings.TrimSpace(*u.Name))
	}
	if u.CPUCores != nil {
		add("cpu_cores", *u.CPUCores)
	}
	if u.RAMMB != nil {
		add("ram_mb", *u.RAMMB)
	}
	if u.DiskGB != nil {
		add("disk_gb", *u.DiskGB)
	}
	if u.BandwidthGB != nil {
		add("bandwidth_gb", *u.BandwidthGB)
	}
	if u.MaxDatabases != nil {
		add("max_databases", *u.MaxDatabases)
	}
	if u.MaxDomains != nil {
		add("max_domains", *u.MaxDomains)
	}
	if u.ShellAccess != nil {
		add("shell_access", *u.ShellAccess)
	}
	if u.PriceMonthly != nil {
		add("price_monthly", *u.PriceMonthly)
	}
	if u.IsActive != nil {
		add("is_active", *u.IsActive)
	}
	if len(sets) == 0 {
		return nil, ErrNothingToSet
	}
	res, err := s.DB.ExecContext(ctx,
		`UPDATE products SET `+strings.Join(sets, ", ")+` WHERE id = ?`, append(args, id)...)
	if err != nil {
		return nil, err
	}
	_ = res // RowsAffected = 0 jika nilainya sama; keberadaan dicek di bawah.
	var row ProductRow
	err = s.DB.GetContext(ctx, &row, productSelect+` WHERE p.id = ?`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &row, err
}

// ---- Invoices ----

type InvoiceRow struct {
	ID            uint64     `db:"id" json:"id"`
	InvoiceNumber string     `db:"invoice_number" json:"invoice_number"`
	UserID        uint64     `db:"user_id" json:"user_id"`
	UserName      string     `db:"user_name" json:"user_name"`
	UserEmail     string     `db:"user_email" json:"user_email"`
	ServiceID     uint64     `db:"service_id" json:"service_id"`
	Domain        string     `db:"domain" json:"domain"`
	TotalAmount   float64    `db:"total_amount" json:"total_amount"`
	Status        string     `db:"status" json:"status"`
	DueDate       time.Time  `db:"due_date" json:"due_date"`
	PaidAt        *time.Time `db:"paid_at" json:"paid_at"`
	PaymentMethod *string    `db:"payment_method" json:"payment_method"`
	CreatedAt     time.Time  `db:"created_at" json:"created_at"`
}

func (s *Service) ListInvoices(ctx context.Context, status string, p Page) (List[InvoiceRow], error) {
	p = p.Normalize()
	cond, args := "1=1", []any{}
	if status != "" {
		cond, args = "i.status = ?", append(args, status)
	}
	var total int
	if err := s.DB.GetContext(ctx, &total, `SELECT COUNT(*) FROM invoices i WHERE `+cond, args...); err != nil {
		return List[InvoiceRow]{}, err
	}
	var rows []InvoiceRow
	err := s.DB.SelectContext(ctx, &rows, `
		SELECT i.id, i.invoice_number, i.user_id, u.name AS user_name, u.email AS user_email,
		       i.service_id, s.domain, i.total_amount, i.status, i.due_date, i.paid_at, i.created_at,
		       (SELECT t.payment_method FROM transactions t
		         WHERE t.invoice_id = i.id AND t.status = 'success'
		         ORDER BY t.id DESC LIMIT 1) AS payment_method
		FROM invoices i
		JOIN users u ON u.id = i.user_id
		JOIN services s ON s.id = i.service_id
		WHERE `+cond+`
		ORDER BY i.id DESC
		LIMIT ? OFFSET ?`, append(args, p.PerPage, p.offset())...)
	return newList(rows, p, total), err
}

// ---- Logs ----

type ProvisioningLog struct {
	ID        uint64    `db:"id" json:"id"`
	ServiceID uint64    `db:"service_id" json:"service_id"`
	Domain    string    `db:"domain" json:"domain"`
	Action    string    `db:"action" json:"action"`
	Command   *string   `db:"command_executed" json:"command_executed"`
	Output    *string   `db:"output_log" json:"output_log"`
	IsSuccess bool      `db:"is_success" json:"is_success"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

// WebhookLog: payload mentah sengaja tidak ikut di daftar (bisa besar dan
// berisi data pembayaran); cukup ringkasannya untuk memantau.
type WebhookLog struct {
	ID             uint64    `db:"id" json:"id"`
	Gateway        string    `db:"gateway" json:"gateway"`
	EventType      *string   `db:"event_type" json:"event_type"`
	ReferenceID    *string   `db:"reference_id" json:"reference_id"`
	SignatureValid bool      `db:"signature_valid" json:"signature_valid"`
	IsProcessed    bool      `db:"is_processed" json:"is_processed"`
	IPAddress      string    `db:"ip_address" json:"ip_address"`
	CreatedAt      time.Time `db:"created_at" json:"created_at"`
}

func (s *Service) ProvisioningLogs(ctx context.Context, serviceID uint64, onlyFailed bool, p Page) (List[ProvisioningLog], error) {
	p = p.Normalize()
	where, args := []string{"1=1"}, []any{}
	if serviceID > 0 {
		where, args = append(where, "l.service_id = ?"), append(args, serviceID)
	}
	if onlyFailed {
		where = append(where, "l.is_success = FALSE")
	}
	cond := strings.Join(where, " AND ")
	var total int
	if err := s.DB.GetContext(ctx, &total, `SELECT COUNT(*) FROM provisioning_logs l WHERE `+cond, args...); err != nil {
		return List[ProvisioningLog]{}, err
	}
	var rows []ProvisioningLog
	err := s.DB.SelectContext(ctx, &rows, `
		SELECT l.id, l.service_id, s.domain, l.action, l.command_executed, l.output_log, l.is_success, l.created_at
		FROM provisioning_logs l JOIN services s ON s.id = l.service_id
		WHERE `+cond+`
		ORDER BY l.id DESC
		LIMIT ? OFFSET ?`, append(args, p.PerPage, p.offset())...)
	return newList(rows, p, total), err
}

func (s *Service) WebhookLogs(ctx context.Context, onlyFailed bool, p Page) (List[WebhookLog], error) {
	p = p.Normalize()
	cond := "1=1"
	if onlyFailed {
		cond = "(signature_valid = FALSE OR is_processed = FALSE)"
	}
	var total int
	if err := s.DB.GetContext(ctx, &total, `SELECT COUNT(*) FROM webhook_logs WHERE `+cond); err != nil {
		return List[WebhookLog]{}, err
	}
	var rows []WebhookLog
	err := s.DB.SelectContext(ctx, &rows, `
		SELECT id, gateway, event_type, reference_id, signature_valid, is_processed, ip_address, created_at
		FROM webhook_logs WHERE `+cond+`
		ORDER BY id DESC
		LIMIT ? OFFSET ?`, p.PerPage, p.offset())
	return newList(rows, p, total), err
}

// escapeLike mencegah % dan _ dari input user dianggap wildcard LIKE.
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
