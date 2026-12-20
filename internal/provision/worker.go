// Package provision: worker latar yang membuat layanan yang sudah dibayar.
//
// Alur: webhook Midtrans mengubah service pending -> provisioning. Worker ini
// mengambil service berstatus provisioning, menyuruh agent membuat VPS /
// akun hosting, mencatat hasilnya di provisioning_logs, lalu mengubah status
// menjadi active. Jika gagal, dicoba ulang setelah RetryAfter, maksimal
// MaxAttempts kali; setelah itu menunggu admin (log gagal terlihat di
// GET /api/admin/logs?failed=1).
package provision

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/auth"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/capacity"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/secretbox"
)

type Worker struct {
	DB         *sqlx.DB
	Agents     agent.Provider
	Box        *secretbox.Box
	IPPool     []string
	SSHPortMin int
	SSHPortMax int

	MaxAttempts int           // default 3
	RetryAfter  time.Duration // default 5 menit
	Timeout     time.Duration // batas satu pembuatan, default 15 menit
}

var ErrPoolExhausted = errors.New("IP/port VPS habis")

// Run memeriksa antrean tiap interval sampai ctx dibatalkan.
func (w *Worker) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
			log.Printf("provisioning: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type job struct {
	ServiceID   uint64 `db:"id"`
	ServerID    uint   `db:"server_id"`
	ServiceType string `db:"service_type"`
	Domain      string `db:"domain"`
	Username    string `db:"system_username"`
	ProductName string `db:"product_name"`
	CPU         int    `db:"cpu_cores"`
	RAMMB       int    `db:"ram_mb"`
	DiskGB      int    `db:"disk_gb"`
	Shell       bool   `db:"shell_access"`
	PHPVersion  string `db:"php_version"`
}

// RunOnce memproses semua service provisioning yang siap dicoba (berurutan).
func (w *Worker) RunOnce(ctx context.Context) error {
	maxAttempts, retry := w.MaxAttempts, w.RetryAfter
	if maxAttempts == 0 {
		maxAttempts = 3
	}
	if retry == 0 {
		retry = 5 * time.Minute
	}
	jobs := []job{}
	err := w.DB.SelectContext(ctx, &jobs, `
		SELECT s.id, s.server_id, s.service_type, s.domain, s.system_username,
		       p.name AS product_name, p.cpu_cores, p.ram_mb, p.disk_gb, p.shell_access, s.php_version
		FROM services s
		JOIN products p ON p.id = s.product_id
		LEFT JOIN (
			SELECT a.service_id, COUNT(*) AS failures, MAX(a.created_at) AS last_failure
			FROM provisioning_logs a
			LEFT JOIN (
				SELECT service_id, MAX(id) AS retry_id
				FROM provisioning_logs
				WHERE action = 'retry_provisioning' AND is_success = 1
				GROUP BY service_id
			) r ON r.service_id = a.service_id
			WHERE a.action IN ('create_vps', 'create_hosting')
			  AND a.is_success = 0
			  AND a.id > COALESCE(r.retry_id, 0)
			GROUP BY a.service_id
		) f ON f.service_id = s.id
		WHERE s.status = 'provisioning'
		  AND COALESCE(f.failures, 0) < ?
		  AND (f.last_failure IS NULL OR f.last_failure < NOW() - INTERVAL ? SECOND)
		ORDER BY s.id
		LIMIT 10`, maxAttempts, int(retry.Seconds()))
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := w.provision(ctx, j); err != nil {
			log.Printf("provisioning service %d gagal: %v", j.ServiceID, err)
		} else {
			log.Printf("provisioning service %d (%s) selesai", j.ServiceID, j.ServiceType)
		}
	}
	return nil
}

func (w *Worker) provision(ctx context.Context, j job) error {
	timeout := w.Timeout
	if timeout == 0 {
		timeout = 15 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var req agent.Request
	action := agent.ActionCreateHosting
	var cl agent.Client
	var err error
	if j.ServiceType == "vps" {
		action = agent.ActionCreateVPS
		cl, err = w.vpsCapacityClient(ctx, j)
		if err != nil {
			_ = w.logResult(ctx, j.ServiceID, action, agent.Result{}, err)
			return err
		}
		r, err := w.vpsRequest(ctx, j)
		if err != nil {
			// Belum sempat memanggil agent (mis. IP habis): tetap dicatat
			// supaya admin tahu dan percobaan ulang ikut dibatasi.
			_ = w.logResult(ctx, j.ServiceID, action, agent.Result{}, err)
			return err
		}
		req = r
	} else {
		req = agent.Request{Action: action, Username: j.Username, Domain: j.Domain, Shell: j.Shell, PHPVersion: j.PHPVersion}
	}

	if cl == nil {
		cl, err = w.Agents.ForServer(ctx, j.ServerID)
		if err != nil {
			_ = w.logResult(ctx, j.ServiceID, action, agent.Result{}, err)
			return err
		}
	}
	res, agentErr := cl.Exec(ctx, req)
	// Log pakai context baru: kalau ctx habis waktu, log tetap harus masuk.
	logCtx, cancelLog := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelLog()
	if err := w.logResult(logCtx, j.ServiceID, action, res, agentErr); err != nil {
		return err
	}
	if agentErr != nil {
		return agentErr
	}

	tx, err := w.DB.BeginTxx(logCtx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if action == agent.ActionCreateVPS {
		if _, err := tx.ExecContext(logCtx,
			`UPDATE vps_instances SET power_state = 'running' WHERE service_id = ?`, j.ServiceID); err != nil {
			return err
		}
	}
	phpState := "not_configured"
	if action == agent.ActionCreateHosting {
		phpState = "active"
	}
	if _, err := tx.ExecContext(logCtx,
		`UPDATE services SET status = 'active', php_runtime_status = ? WHERE id = ? AND status = 'provisioning'`, phpState, j.ServiceID); err != nil {
		return err
	}
	return tx.Commit()
}

// vpsCapacityClient membaca kapasitas terbaru sebelum alokasi IP/port dan
// create_vps. Kapasitas yang gagal dibaca atau di bawah headroom yang disepakati
// dicatat sebagai kegagalan provisioning; service berbayar tetap menunggu retry.
func (w *Worker) vpsCapacityClient(ctx context.Context, j job) (agent.Client, error) {
	if w.Agents == nil {
		return nil, errors.New("agent kapasitas VPS tidak dikonfigurasi")
	}
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cl, err := w.Agents.ForServer(probeCtx, j.ServerID)
	if err != nil {
		return nil, fmt.Errorf("agent kapasitas tidak tersedia: %w", err)
	}
	result, err := cl.Exec(probeCtx, agent.Request{Action: agent.ActionReadCapacity})
	if err != nil {
		return nil, fmt.Errorf("pengukuran kapasitas VPS gagal: %w", err)
	}
	if result.Capacity == nil {
		return nil, errors.New("agent tidak mengirim pengukuran kapasitas VPS")
	}
	var reserve struct {
		RAMMB  uint64 `db:"vps_ram_reserve_mb"`
		DiskGB uint64 `db:"vps_storage_reserve_gb"`
	}
	if err := w.DB.GetContext(ctx, &reserve, `SELECT vps_ram_reserve_mb, vps_storage_reserve_gb FROM servers WHERE id=? AND is_active=TRUE`, j.ServerID); err != nil {
		return nil, fmt.Errorf("kebijakan kapasitas server tidak tersedia: %w", err)
	}
	ok, reason := capacity.Supports(result.Capacity, time.Now(), uint64(j.RAMMB), uint64(j.DiskGB), reserve.RAMMB, reserve.DiskGB)
	if !ok {
		return nil, fmt.Errorf("%s: RAM bebas %d bytes, pool %s bebas %d bytes; kebutuhan paket+cadangan RAM %d MB, storage %d GB",
			strings.ToUpper(reason), result.Capacity.RAMAvailableBytes, result.Capacity.StoragePool, result.Capacity.StorageFreeBytes,
			uint64(j.RAMMB)+reserve.RAMMB, uint64(j.DiskGB)+reserve.DiskGB)
	}
	return cl, nil
}

// vpsRequest memakai baris vps_instances yang sudah ada (percobaan ulang)
// atau mengalokasikan nama, IP, port SSH, dan password root baru.
func (w *Worker) vpsRequest(ctx context.Context, j job) (agent.Request, error) {
	var v struct {
		VMName   string        `db:"vm_name"`
		OSImage  string        `db:"os_image"`
		IP       string        `db:"internal_ip"`
		SSHPort  sql.NullInt64 `db:"ssh_port"`
		Password string        `db:"root_password_encrypted"`
	}
	err := w.DB.GetContext(ctx, &v, `
		SELECT vm_name, os_image, internal_ip, ssh_port, root_password_encrypted
		FROM vps_instances WHERE service_id = ?`, j.ServiceID)
	if errors.Is(err, sql.ErrNoRows) {
		if err := w.allocate(ctx, j); err != nil {
			return agent.Request{}, err
		}
		return w.vpsRequest(ctx, j)
	}
	if err != nil {
		return agent.Request{}, err
	}
	pw, err := w.Box.Decrypt(v.Password)
	if err != nil {
		return agent.Request{}, fmt.Errorf("password root: %w", err)
	}
	return agent.Request{
		Action: agent.ActionCreateVPS, VMName: v.VMName, OSImage: v.OSImage,
		CPU: j.CPU, RAMMB: j.RAMMB, DiskGB: j.DiskGB,
		IPv4: v.IP, SSHPort: int(v.SSHPort.Int64), RootPassword: pw,
	}, nil
}

func (w *Worker) allocate(ctx context.Context, j job) error {
	tx, err := w.DB.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var used []struct {
		IP   string        `db:"internal_ip"`
		Port sql.NullInt64 `db:"ssh_port"`
	}
	// FOR UPDATE: kunci baris yang ada supaya dua alokasi tidak bentrok
	// (UNIQUE di internal_ip/ssh_port tetap jadi pengaman terakhir).
	if err := tx.SelectContext(ctx, &used, `SELECT internal_ip, ssh_port FROM vps_instances FOR UPDATE`); err != nil {
		return err
	}
	usedIP, usedPort := map[string]bool{}, map[int]bool{}
	for _, u := range used {
		usedIP[u.IP] = true
		if u.Port.Valid {
			usedPort[int(u.Port.Int64)] = true
		}
	}
	ip, port := FirstFree(w.IPPool, usedIP, w.SSHPortMin, w.SSHPortMax, usedPort)
	if ip == "" || port == 0 {
		return ErrPoolExhausted
	}

	pw, err := auth.RandomToken()
	if err != nil {
		return err
	}
	enc, err := w.Box.Encrypt(pw[:20])
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO vps_instances (service_id, vm_name, os_image, internal_ip, ssh_port, root_password_encrypted, power_state)
		VALUES (?, ?, ?, ?, ?, ?, 'stopped')`,
		j.ServiceID, agent.VMName(j.ServiceID), OSImageFor(j.ProductName), ip, port, enc); err != nil {
		return err
	}
	return tx.Commit()
}

// FirstFree memilih IP dan port pertama yang belum dipakai.
func FirstFree(pool []string, usedIP map[string]bool, minPort, maxPort int, usedPort map[int]bool) (string, int) {
	ip, port := "", 0
	for _, p := range pool {
		if !usedIP[p] {
			ip = p
			break
		}
	}
	for p := minPort; p <= maxPort && p > 0; p++ {
		if !usedPort[p] {
			port = p
			break
		}
	}
	return ip, port
}

// OSImageFor: tabel products tidak punya kolom OS, jadi OS dibaca dari nama
// paket ("VPS Debian 12 Bookworm" -> debian-12). Default Ubuntu 24.04.
func OSImageFor(productName string) string {
	if strings.Contains(strings.ToLower(productName), "debian") {
		return "debian-12"
	}
	return "ubuntu-24.04"
}

func (w *Worker) logResult(ctx context.Context, serviceID uint64, action string, res agent.Result, err error) error {
	output := res.Output
	if err != nil {
		if output != "" {
			output += "\n"
		}
		output += "ERROR: " + err.Error()
	}
	return InsertLog(ctx, w.DB, serviceID, action, res.Command, output, err == nil)
}

// InsertLog menulis provisioning_logs dengan panjang kolom yang aman.
func InsertLog(ctx context.Context, db sqlx.ExecerContext, serviceID uint64, action, command, output string, ok bool) error {
	if len(command) > 255 {
		command = command[:252] + "..."
	}
	if len(output) > 60000 {
		output = "...\n" + output[len(output)-60000:]
	}
	var cmd any
	if command != "" {
		cmd = command
	}
	_, err := db.ExecContext(ctx, `
		INSERT INTO provisioning_logs (service_id, action, command_executed, output_log, is_success)
		VALUES (?, ?, ?, ?, ?)`, serviceID, action, cmd, output, ok)
	return err
}
