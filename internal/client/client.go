// Package client: data untuk dashboard client ThugPanel.
//
// ATURAN IDOR: setiap query di sini WAJIB memakai "user_id = ?" dari token
// login. Layanan milik orang lain diperlakukan seolah tidak ada (404),
// supaya penyerang bahkan tidak tahu id itu ada.
package client

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/auth"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/hostingdb"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/provision"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/secretbox"
)

var (
	ErrNotFound          = errors.New("layanan tidak ditemukan")
	ErrNotHosting        = errors.New("fitur ini hanya untuk shared hosting")
	ErrNotVPS            = errors.New("fitur ini hanya untuk VPS")
	ErrNotActive         = errors.New("layanan belum aktif atau sedang ditangguhkan")
	ErrDBLimit           = errors.New("jumlah database sudah mencapai batas paket")
	ErrDBExists          = errors.New("nama database sudah dipakai")
	ErrDBNotConfigured   = errors.New("pembuatan database belum dikonfigurasi di server")
	ErrBadName           = errors.New("nama database tidak valid")
	ErrBadAction         = errors.New("aksi tidak valid")
	ErrVPSNotProvisioned = errors.New("VPS belum selesai dibuat")
	ErrAgentFailed       = errors.New("server host gagal menjalankan perintah")
)

type Service struct {
	DB        *sqlx.DB
	Databases *hostingdb.Provisioner // nil = fitur database belum dikonfigurasi
	Agents    agent.Provider
	Box       *secretbox.Box // dekripsi password root VPS
}

// ---- Layanan ----

type ServiceSummary struct {
	ID          uint64     `db:"id" json:"id"`
	ServiceType string     `db:"service_type" json:"service_type"`
	Domain      string     `db:"domain" json:"domain"`
	Status      string     `db:"status" json:"status"`
	SSLStatus   string     `db:"ssl_status" json:"ssl_status"`
	NextDueDate *time.Time `db:"next_due_date" json:"next_due_date"`
	ProductID   uint       `db:"product_id" json:"product_id"`
	ProductName string     `db:"product_name" json:"product_name"`
	CreatedAt   time.Time  `db:"created_at" json:"created_at"`
}

const summaryCols = `s.id, s.service_type, s.domain, s.status, s.ssl_status, s.next_due_date,
	p.id AS product_id, p.name AS product_name, s.created_at`

// ListServices: layanan milik user, kecuali yang terminated (pesanan batal).
func (c *Service) ListServices(ctx context.Context, userID uint64) ([]ServiceSummary, error) {
	out := []ServiceSummary{}
	err := c.DB.SelectContext(ctx, &out, `
		SELECT `+summaryCols+`
		FROM services s JOIN products p ON p.id = s.product_id
		WHERE s.user_id = ? AND s.status <> 'terminated'
		ORDER BY s.id DESC`, userID)
	return out, err
}

type VPSInfo struct {
	VMName     string        `db:"vm_name" json:"vm_name"`
	OSImage    string        `db:"os_image" json:"os_image"`
	InternalIP string        `db:"internal_ip" json:"internal_ip"`
	SSHPort    sql.NullInt64 `db:"ssh_port" json:"-"`
	PowerState string        `db:"power_state" json:"power_state"`
	// Untuk ditampilkan: ssh root@<SSHHost> -p <SSHPortValue>
	SSHHost      string `db:"-" json:"ssh_host"`
	SSHPortValue *int64 `db:"-" json:"ssh_port"`
}

type ServiceDetail struct {
	ServiceSummary
	SystemUsername   string   `json:"system_username"`
	PHPVersion       string   `json:"php_version,omitempty"`
	PHPRuntimeStatus string   `json:"php_runtime_status,omitempty"`
	HomeDirectory    *string  `json:"home_directory"`
	ServerIP         string   `json:"server_ip"`
	Specs            Specs    `json:"specs"`
	DatabasesUsed    int      `json:"databases_used"`
	VPS              *VPSInfo `json:"vps"` // null untuk shared hosting / VPS yang belum dibuat
}

type Specs struct {
	CPUCores     uint8 `db:"cpu_cores" json:"cpu_cores"`
	RAMMB        uint  `db:"ram_mb" json:"ram_mb"`
	DiskGB       uint  `db:"disk_gb" json:"disk_gb"`
	BandwidthGB  uint  `db:"bandwidth_gb" json:"bandwidth_gb"`
	MaxDatabases uint8 `db:"max_databases" json:"max_databases"`
	MaxDomains   uint8 `db:"max_domains" json:"max_domains"`
	ShellAccess  bool  `db:"shell_access" json:"shell_access"`
}

func (c *Service) GetService(ctx context.Context, userID, serviceID uint64) (*ServiceDetail, error) {
	var row struct {
		ServiceSummary
		Specs
		SystemUsername   string         `db:"system_username"`
		PHPVersion       string         `db:"php_version"`
		PHPRuntimeStatus string         `db:"php_runtime_status"`
		HomeDirectory    sql.NullString `db:"home_directory"`
		ServerIP         string         `db:"server_ip"`
		DatabasesUsed    int            `db:"databases_used"`
	}
	err := c.DB.GetContext(ctx, &row, `
		SELECT `+summaryCols+`, s.system_username, s.php_version, s.php_runtime_status, s.home_directory, sv.ip_address AS server_ip,
		       p.cpu_cores, p.ram_mb, p.disk_gb, p.bandwidth_gb, p.max_databases, p.max_domains, p.shell_access,
		       (SELECT COUNT(*) FROM service_databases d WHERE d.service_id = s.id) AS databases_used
		FROM services s
		JOIN products p ON p.id = s.product_id
		JOIN servers sv ON sv.id = s.server_id
		WHERE s.id = ? AND s.user_id = ? AND s.status <> 'terminated'`, serviceID, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d := &ServiceDetail{ServiceSummary: row.ServiceSummary, SystemUsername: row.SystemUsername,
		ServerIP: row.ServerIP, Specs: row.Specs, DatabasesUsed: row.DatabasesUsed}
	if row.ServiceType == "shared_hosting" {
		d.PHPVersion = row.PHPVersion
		d.PHPRuntimeStatus = row.PHPRuntimeStatus
	}
	if row.HomeDirectory.Valid {
		d.HomeDirectory = &row.HomeDirectory.String
	}
	if d.ServiceType == "vps" {
		var v VPSInfo
		err := c.DB.GetContext(ctx, &v,
			`SELECT vm_name, os_image, internal_ip, ssh_port, power_state FROM vps_instances WHERE service_id = ?`, serviceID)
		if err == nil {
			v.SSHHost = row.ServerIP
			if v.SSHPort.Valid {
				v.SSHPortValue = &v.SSHPort.Int64
			}
			d.VPS = &v
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return d, nil
}

// ---- Invoice ----

type Invoice struct {
	ID            uint64     `db:"id" json:"id"`
	InvoiceNumber string     `db:"invoice_number" json:"invoice_number"`
	ServiceID     uint64     `db:"service_id" json:"service_id"`
	Domain        string     `db:"domain" json:"domain"`
	Subtotal      float64    `db:"subtotal" json:"subtotal"`
	Tax           float64    `db:"tax" json:"tax"`
	TotalAmount   float64    `db:"total_amount" json:"total_amount"`
	Status        string     `db:"status" json:"status"`
	DueDate       time.Time  `db:"due_date" json:"due_date"`
	PaidAt        *time.Time `db:"paid_at" json:"paid_at"`
	CreatedAt     time.Time  `db:"created_at" json:"created_at"`
}

func (c *Service) ListInvoices(ctx context.Context, userID uint64) ([]Invoice, error) {
	out := []Invoice{}
	err := c.DB.SelectContext(ctx, &out, `
		SELECT i.id, i.invoice_number, i.service_id, s.domain, i.subtotal, i.tax, i.total_amount,
		       i.status, i.due_date, i.paid_at, i.created_at
		FROM invoices i JOIN services s ON s.id = i.service_id
		WHERE i.user_id = ?
		ORDER BY i.id DESC`, userID)
	return out, err
}

// ---- Database (shared hosting) ----

type Database struct {
	ID        uint64    `db:"id" json:"id"`
	DBName    string    `db:"db_name" json:"db_name"`
	DBUser    string    `db:"db_user" json:"db_user"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

type CreatedDatabase struct {
	Database
	// Password hanya ditampilkan SEKALI saat dibuat dan tidak disimpan di
	// database kita (tabel service_databases memang tidak punya kolomnya).
	Password string `json:"password"`
	Host     string `json:"host"`
}

var dbSuffixRe = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

func (c *Service) ListDatabases(ctx context.Context, userID, serviceID uint64) ([]Database, error) {
	if _, err := c.ownedHosting(ctx, c.DB, userID, serviceID, false); err != nil {
		return nil, err
	}
	out := []Database{}
	err := c.DB.SelectContext(ctx, &out,
		`SELECT id, db_name, db_user, created_at FROM service_databases WHERE service_id = ? ORDER BY id`, serviceID)
	return out, err
}

// CreateDatabase: nama akhir = <system_username>_<suffix>, mis. u1001_web.
func (c *Service) CreateDatabase(ctx context.Context, userID, serviceID uint64, suffix string) (*CreatedDatabase, error) {
	if c.Databases == nil {
		return nil, ErrDBNotConfigured
	}
	if !dbSuffixRe.MatchString(suffix) {
		return nil, ErrBadName
	}
	tx, err := c.DB.BeginTxx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Kunci baris service supaya dua request bersamaan tidak sama-sama lolos
	// cek batas max_databases.
	svc, err := c.ownedHosting(ctx, tx, userID, serviceID, true)
	if err != nil {
		return nil, err
	}
	if svc.Status != "active" {
		return nil, ErrNotActive
	}
	var used int
	if err := tx.GetContext(ctx, &used, `SELECT COUNT(*) FROM service_databases WHERE service_id = ?`, serviceID); err != nil {
		return nil, err
	}
	if used >= svc.MaxDatabases {
		return nil, ErrDBLimit
	}

	name := svc.Username + "_" + suffix
	var exists bool
	if err := tx.GetContext(ctx, &exists,
		`SELECT EXISTS(SELECT 1 FROM service_databases WHERE db_name = ? OR db_user = ?)`, name, name); err != nil {
		return nil, err
	}
	if exists {
		return nil, ErrDBExists
	}

	password, err := auth.RandomToken()
	if err != nil {
		return nil, err
	}
	password = password[:24]

	res, err := tx.ExecContext(ctx,
		`INSERT INTO service_databases (service_id, db_name, db_user) VALUES (?, ?, ?)`, serviceID, name, name)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()

	// Buat database sungguhan. Jika gagal, transaksi di-rollback sehingga
	// tidak ada baris "hantu" di service_databases.
	if err := c.Databases.Create(ctx, name, name, password); err != nil {
		return nil, fmt.Errorf("buat database: %w", err)
	}
	if err := tx.Commit(); err != nil {
		_ = c.Databases.Drop(ctx, name, name)
		return nil, err
	}

	out := &CreatedDatabase{Password: password, Host: c.Databases.Host}
	out.ID, out.DBName, out.DBUser, out.CreatedAt = uint64(id), name, name, time.Now()
	return out, nil
}

func (c *Service) DeleteDatabase(ctx context.Context, userID, serviceID, dbID uint64) error {
	if c.Databases == nil {
		return ErrDBNotConfigured
	}
	tx, err := c.DB.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	svc, err := c.ownedHosting(ctx, tx, userID, serviceID, true)
	if err != nil {
		return err
	}
	if svc.Status != "active" {
		return ErrNotActive
	}
	var d Database
	err = tx.GetContext(ctx, &d,
		`SELECT id, db_name, db_user, created_at FROM service_databases WHERE id = ? AND service_id = ? FOR UPDATE`, dbID, serviceID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM service_databases WHERE id = ?`, d.ID); err != nil {
		return err
	}
	if err := c.Databases.Drop(ctx, d.DBName, d.DBUser); err != nil {
		return err
	}
	return tx.Commit()
}

type hostingRow struct {
	Status       string `db:"status"`
	ServiceType  string `db:"service_type"`
	Username     string `db:"system_username"`
	MaxDatabases int    `db:"max_databases"`
}

func (c *Service) ownedHosting(ctx context.Context, q sqlx.QueryerContext, userID, serviceID uint64, lock bool) (*hostingRow, error) {
	query := `SELECT s.status, s.service_type, s.system_username, p.max_databases
		FROM services s JOIN products p ON p.id = s.product_id
		WHERE s.id = ? AND s.user_id = ? AND s.status <> 'terminated'`
	if lock {
		query += ` FOR UPDATE`
	}
	var h hostingRow
	err := sqlx.GetContext(ctx, q, &h, query, serviceID, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if h.ServiceType != "shared_hosting" {
		return nil, ErrNotHosting
	}
	return &h, nil
}

// ---- Power VPS ----

var powerActions = map[string]struct{ action, state string }{
	"start":   {agent.ActionStartVPS, "running"},
	"stop":    {agent.ActionStopVPS, "stopped"},
	"restart": {agent.ActionRestartVPS, "running"},
}

// Power menjalankan start/stop/restart VPS lewat agent, lalu mencatatnya
// di provisioning_logs (berhasil maupun gagal).
func (c *Service) Power(ctx context.Context, userID, serviceID uint64, action string) (string, error) {
	pa, ok := powerActions[action]
	if !ok {
		return "", ErrBadAction
	}
	row, err := c.ownedVPS(ctx, userID, serviceID)
	if err != nil {
		return "", err
	}
	if row.Status != "active" {
		return "", ErrNotActive
	}
	if !row.VMName.Valid {
		return "", ErrVPSNotProvisioned
	}

	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	var res agent.Result
	cl, agentErr := c.Agents.ForServer(ctx, row.ServerID)
	if agentErr == nil {
		res, agentErr = cl.Exec(ctx, agent.Request{Action: pa.action, VMName: row.VMName.String})
	}
	output := res.Output
	if agentErr != nil {
		output = strings.TrimSpace(output + "\nERROR: " + agentErr.Error())
	}
	// Log tetap ditulis walau ctx request sudah habis waktu.
	logCtx, cancelLog := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelLog()
	if err := provision.InsertLog(logCtx, c.DB, serviceID, pa.action, res.Command, output, agentErr == nil); err != nil {
		return "", err
	}
	if agentErr != nil {
		return "", fmt.Errorf("%w: %v", ErrAgentFailed, agentErr)
	}
	if _, err := c.DB.ExecContext(logCtx,
		`UPDATE vps_instances SET power_state = ? WHERE service_id = ?`, pa.state, serviceID); err != nil {
		return "", err
	}
	return pa.state, nil
}

// RootPassword: password awal root VPS (didekripsi), hanya untuk pemiliknya.
func (c *Service) RootPassword(ctx context.Context, userID, serviceID uint64) (string, error) {
	row, err := c.ownedVPS(ctx, userID, serviceID)
	if err != nil {
		return "", err
	}
	if row.Status != "active" && row.Status != "suspended" || !row.Password.Valid {
		return "", ErrVPSNotProvisioned
	}
	pw, err := c.Box.Decrypt(row.Password.String)
	if err != nil {
		return "", fmt.Errorf("dekripsi password root service %d: %w", serviceID, err)
	}
	return pw, nil
}

type vpsRow struct {
	Status      string         `db:"status"`
	ServiceType string         `db:"service_type"`
	ServerID    uint           `db:"server_id"`
	VMName      sql.NullString `db:"vm_name"`
	Password    sql.NullString `db:"root_password_encrypted"`
}

func (c *Service) ownedVPS(ctx context.Context, userID, serviceID uint64) (*vpsRow, error) {
	var row vpsRow
	err := c.DB.GetContext(ctx, &row, `
		SELECT s.status, s.service_type, s.server_id, v.vm_name, v.root_password_encrypted
		FROM services s LEFT JOIN vps_instances v ON v.service_id = s.id
		WHERE s.id = ? AND s.user_id = ? AND s.status <> 'terminated'`, serviceID, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if row.ServiceType != "vps" {
		return nil, ErrNotVPS
	}
	return &row, nil
}
