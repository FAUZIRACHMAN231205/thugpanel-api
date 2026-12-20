// Package billing: siklus layanan dan tagihan bulanan (tahap 8).
//
// Worker ini berjalan berkala dan melakukan, berurutan:
//
//  1. Buat invoice perpanjangan RenewDaysBefore hari sebelum next_due_date.
//  2. Invoice perpanjangan yang lewat due_date -> overdue.
//  3. Overdue lebih dari SuspendAfterDays -> layanan di-suspend lewat agent.
//  4. Sudah di-suspend dan overdue lebih dari SuspendAfterDays +
//     TerminateAfterDays -> layanan dihapus (terminate), slot kembali.
//  5. Layanan suspended yang tidak punya invoice overdue lagi (sudah
//     dibayar; webhook memajukan next_due_date) -> unsuspend lewat agent.
//
// Panggilan agent dilakukan di LUAR transaksi DB. Status layanan hanya
// diubah setelah agent sukses; kalau gagal, dicatat di provisioning_logs
// dan dicoba lagi setelah RetryAfter.
package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/provision"
)

// DBDropper menghapus database pelanggan hosting (hostingdb.Provisioner).
type DBDropper interface {
	Drop(ctx context.Context, dbName, dbUser string) error
}

type Worker struct {
	DB        *sqlx.DB
	Agents    agent.Provider
	Databases DBDropper // nil = database pelanggan tidak dihapus saat terminate

	RenewDaysBefore    int           // default 7
	SuspendAfterDays   int           // default 3
	TerminateAfterDays int           // default 14 (dihitung sejak suspend)
	RetryAfter         time.Duration // default 5 menit
}

func (w *Worker) defaults() {
	if w.RenewDaysBefore == 0 {
		w.RenewDaysBefore = 7
	}
	if w.SuspendAfterDays == 0 {
		w.SuspendAfterDays = 3
	}
	if w.TerminateAfterDays == 0 {
		w.TerminateAfterDays = 14
	}
	if w.RetryAfter == 0 {
		w.RetryAfter = 5 * time.Minute
	}
}

// Run menjalankan RunOnce tiap interval sampai ctx dibatalkan.
func (w *Worker) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := w.RunOnce(ctx); err != nil && ctx.Err() == nil {
			log.Printf("billing: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Summary: jumlah yang diproses dalam satu putaran (untuk log & tes).
type Summary struct {
	Invoiced, Overdue, Suspended, Terminated, Unsuspended int
}

func (s Summary) Empty() bool { return s == Summary{} }

func (w *Worker) RunOnce(ctx context.Context) error {
	w.defaults()
	var sum Summary
	var err error
	if sum.Invoiced, err = w.createRenewalInvoices(ctx); err != nil {
		return fmt.Errorf("invoice perpanjangan: %w", err)
	}
	if sum.Overdue, err = w.markOverdue(ctx); err != nil {
		return fmt.Errorf("tandai overdue: %w", err)
	}
	if sum.Suspended, err = w.lifecycle(ctx, agent.ActionSuspend); err != nil {
		return err
	}
	if sum.Terminated, err = w.lifecycle(ctx, agent.ActionTerminate); err != nil {
		return err
	}
	if sum.Unsuspended, err = w.lifecycle(ctx, agent.ActionUnsuspend); err != nil {
		return err
	}
	if !sum.Empty() {
		log.Printf("billing: %d invoice baru, %d overdue, %d suspend, %d terminate, %d unsuspend",
			sum.Invoiced, sum.Overdue, sum.Suspended, sum.Terminated, sum.Unsuspended)
	}
	return nil
}

// ---- 1. Invoice perpanjangan ----

// dueCond: layanan yang sudah masuk jendela tagihan tetapi belum punya
// invoice (selain cancelled) untuk periode next_due_date-nya.
const dueCond = `
	s.status IN ('active', 'suspended') AND s.next_due_date IS NOT NULL
	AND s.next_due_date <= CURDATE() + INTERVAL ? DAY
	AND NOT EXISTS (SELECT 1 FROM invoices i
	                WHERE i.service_id = s.id AND i.status <> 'cancelled'
	                  AND DATE(i.due_date) >= s.next_due_date)`

func (w *Worker) createRenewalInvoices(ctx context.Context) (int, error) {
	ids := []uint64{}
	if err := w.DB.SelectContext(ctx, &ids,
		`SELECT s.id FROM services s WHERE `+dueCond+` ORDER BY s.id LIMIT 100`, w.RenewDaysBefore); err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		ok, err := w.createInvoice(ctx, id)
		if err != nil {
			return n, err
		}
		if ok {
			n++
		}
	}
	return n, nil
}

func (w *Worker) createInvoice(ctx context.Context, serviceID uint64) (bool, error) {
	tx, err := w.DB.BeginTxx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	// Kunci baris service lalu cek ulang: dua worker (atau dua putaran yang
	// tumpang tindih) tidak boleh membuat invoice ganda.
	var row struct {
		UserID uint64 `db:"user_id"`
		Price  string `db:"price_monthly"`
	}
	err = tx.GetContext(ctx, &row, `
		SELECT s.user_id, p.price_monthly
		FROM services s JOIN products p ON p.id = s.product_id
		WHERE s.id = ? AND `+dueCond+` FOR UPDATE`, serviceID, w.RenewDaysBefore)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Jatuh tempo = akhir hari next_due_date. Nomor invoice: pola sama
	// dengan checkout (sementara, lalu INV-YYYYMM-XXXX dari id).
	res, err := tx.ExecContext(ctx, `
		INSERT INTO invoices (user_id, service_id, invoice_number, subtotal, tax, total_amount, status, due_date)
		SELECT ?, s.id, CONCAT('TMP-R', s.id, '-', UNIX_TIMESTAMP()), ?, 0, ?, 'unpaid',
		       TIMESTAMP(s.next_due_date, '23:59:59')
		FROM services s WHERE s.id = ?`, row.UserID, row.Price, row.Price, serviceID)
	if err != nil {
		return false, err
	}
	id, _ := res.LastInsertId()
	if _, err := tx.ExecContext(ctx,
		`UPDATE invoices SET invoice_number = CONCAT('INV-', DATE_FORMAT(created_at, '%Y%m'), '-', LPAD(id, 4, '0')) WHERE id = ?`,
		id); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// ---- 2. Overdue ----

// markOverdue hanya menyentuh invoice perpanjangan (layanan active /
// suspended). Invoice pembelian pertama (layanan pending) diurus oleh
// payment.ExpireOverdue: dibatalkan, bukan overdue.
func (w *Worker) markOverdue(ctx context.Context) (int, error) {
	res, err := w.DB.ExecContext(ctx, `
		UPDATE invoices i JOIN services s ON s.id = i.service_id
		SET i.status = 'overdue'
		WHERE i.status = 'unpaid' AND i.due_date < NOW()
		  AND s.status IN ('active', 'suspended')`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ---- 3-5. Suspend / terminate / unsuspend ----

type target struct {
	ServiceID   uint64         `db:"id"`
	ServerID    uint           `db:"server_id"`
	ServiceType string         `db:"service_type"`
	Domain      string         `db:"domain"`
	Username    string         `db:"system_username"`
	VMName      sql.NullString `db:"vm_name"`
}

// candidates: layanan yang perlu aksi ini, kecuali yang baru saja gagal
// (dicoba lagi setelah RetryAfter).
func (w *Worker) candidates(ctx context.Context, action string) ([]target, error) {
	var cond string
	var args []any
	switch action {
	case agent.ActionSuspend:
		cond = `s.status = 'active' AND EXISTS (SELECT 1 FROM invoices i WHERE i.service_id = s.id
			AND i.status = 'overdue' AND i.due_date < NOW() - INTERVAL ? DAY)`
		args = []any{w.SuspendAfterDays}
	case agent.ActionTerminate:
		cond = `(s.status = 'terminating' OR (s.status = 'suspended' AND EXISTS (SELECT 1 FROM invoices i WHERE i.service_id = s.id
			AND i.status = 'overdue' AND i.due_date < NOW() - INTERVAL ? DAY)))`
		args = []any{w.SuspendAfterDays + w.TerminateAfterDays}
	case agent.ActionUnsuspend:
		cond = `s.status = 'suspended' AND NOT EXISTS (SELECT 1 FROM invoices i WHERE i.service_id = s.id
			AND i.status = 'overdue')`
	}
	args = append(args, action, int(w.RetryAfter.Seconds()))
	out := []target{}
	err := w.DB.SelectContext(ctx, &out, `
		SELECT s.id, s.server_id, s.service_type, s.domain, s.system_username, v.vm_name
		FROM services s LEFT JOIN vps_instances v ON v.service_id = s.id
		WHERE `+cond+`
		  AND NOT EXISTS (SELECT 1 FROM provisioning_logs l WHERE l.service_id = s.id
		      AND l.action = ? AND l.is_success = 0 AND l.created_at > NOW() - INTERVAL ? SECOND)
		ORDER BY s.id LIMIT 20`, args...)
	return out, err
}

func (w *Worker) lifecycle(ctx context.Context, action string) (int, error) {
	list, err := w.candidates(ctx, action)
	if err != nil {
		return 0, fmt.Errorf("cari kandidat %s: %w", action, err)
	}
	n := 0
	for _, t := range list {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		if err := w.apply(ctx, action, t); err != nil {
			log.Printf("billing: %s service %d gagal: %v", action, t.ServiceID, err)
			continue
		}
		n++
	}
	return n, nil
}

func (w *Worker) apply(ctx context.Context, action string, t target) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	if action == agent.ActionTerminate {
		// Tandai dulu sebelum side effect eksternal. Status ini tetap memakan slot,
		// dan retry worker dapat melanjutkan cleanup setelah kegagalan.
		_, err := w.DB.ExecContext(ctx, `UPDATE services SET status = 'terminating'
			WHERE id = ? AND (status = 'suspended' OR status = 'terminating')`, t.ServiceID)
		if err != nil {
			return err
		}
	}

	req := agent.Request{Action: action}
	if t.ServiceType == "vps" {
		req.VMName = t.VMName.String
	} else {
		req.Username, req.Domain = t.Username, t.Domain
		if action == agent.ActionSuspend || action == agent.ActionUnsuspend || action == agent.ActionTerminate {
			if err := w.DB.SelectContext(ctx, &req.VhostDomains,
				`SELECT domain FROM service_domains WHERE service_id = ? AND status = 'active' ORDER BY id`, t.ServiceID); err != nil {
				return fmt.Errorf("daftar domain kustom layanan %d: %w", t.ServiceID, err)
			}
		}
	}

	// VPS yang belum pernah berhasil dibuat tidak punya container: tidak ada
	// yang perlu dipanggil di agent, cukup ubah status.
	skipAgent := t.ServiceType == "vps" && !t.VMName.Valid
	if !skipAgent {
		res, agentErr := w.callAgent(ctx, t.ServerID, req)
		logCtx, cancelLog := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelLog()
		output := res.Output
		if agentErr != nil {
			output += "\nERROR: " + agentErr.Error()
		}
		if err := provision.InsertLog(logCtx, w.DB, t.ServiceID, action, res.Command, output, agentErr == nil); err != nil {
			return err
		}
		if agentErr != nil {
			return agentErr
		}
	}

	if action == agent.ActionTerminate && t.ServiceType == "shared_hosting" {
		if err := w.dropDatabases(ctx, t.ServiceID); err != nil {
			_ = provision.InsertLog(context.Background(), w.DB, t.ServiceID, action, "drop databases", "ERROR: "+err.Error(), false)
			return err
		}
	}
	return w.updateStatus(ctx, action, t.ServiceID)
}

func (w *Worker) callAgent(ctx context.Context, serverID uint, req agent.Request) (agent.Result, error) {
	cl, err := w.Agents.ForServer(ctx, serverID)
	if err != nil {
		return agent.Result{}, err
	}
	return cl.Exec(ctx, req)
}

func (w *Worker) dropDatabases(ctx context.Context, serviceID uint64) error {
	dbs := []struct {
		Name string `db:"db_name"`
		User string `db:"db_user"`
	}{}
	if err := w.DB.SelectContext(ctx, &dbs,
		`SELECT db_name, db_user FROM service_databases WHERE service_id = ?`, serviceID); err != nil {
		return err
	}
	if len(dbs) == 0 {
		return nil
	}
	if w.Databases == nil {
		return fmt.Errorf("HOSTING_DB_DSN belum dikonfigurasi; %d database service %d belum dapat dihapus", len(dbs), serviceID)
	}
	for _, d := range dbs {
		if err := w.Databases.Drop(ctx, d.Name, d.User); err != nil {
			return err
		}
	}
	_, err := w.DB.ExecContext(ctx, `DELETE FROM service_databases WHERE service_id = ?`, serviceID)
	return err
}

func (w *Worker) updateStatus(ctx context.Context, action string, serviceID uint64) error {
	tx, err := w.DB.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var qs []string
	switch action {
	case agent.ActionSuspend:
		qs = []string{
			`UPDATE services SET status = 'suspended' WHERE id = ? AND status = 'active'`,
			`UPDATE vps_instances SET power_state = 'stopped' WHERE service_id = ?`,
		}
	case agent.ActionUnsuspend:
		qs = []string{
			`UPDATE services SET status = 'active' WHERE id = ? AND status = 'suspended'`,
			`UPDATE vps_instances SET power_state = 'running' WHERE service_id = ?`,
		}
	case agent.ActionTerminate:
		qs = []string{
			`UPDATE services SET status = 'terminated' WHERE id = ? AND status = 'terminating'`,
			`DELETE FROM service_domains WHERE service_id = ?`,
			// IP & port SSH VPS kembali ke pool.
			`DELETE FROM vps_instances WHERE service_id = ?`,
			`UPDATE invoices SET status = 'cancelled' WHERE service_id = ? AND status IN ('unpaid', 'overdue')`,
			`UPDATE transactions t JOIN invoices i ON i.id = t.invoice_id SET t.status = 'expired'
			 WHERE i.service_id = ? AND t.status = 'pending'`,
		}
	}
	for _, q := range qs {
		if _, err := tx.ExecContext(ctx, q, serviceID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
