package payment

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/midtrans"
)

// Notification: field dari body webhook Midtrans yang kita perlukan.
type Notification struct {
	OrderID           string `json:"order_id"`
	StatusCode        string `json:"status_code"`
	GrossAmount       string `json:"gross_amount"`
	SignatureKey      string `json:"signature_key"`
	TransactionStatus string `json:"transaction_status"`
}

// Error webhook -> kode HTTP di handler.
var (
	ErrBadSignature   = errors.New("signature tidak valid")
	ErrGatewayDown    = errors.New("status API midtrans gagal") // 503 -> Midtrans akan mengulang
	ErrAmountMismatch = errors.New("nominal tidak sama dengan invoice")
)

// LogWebhook menyimpan notifikasi mentah ke webhook_logs SEBELUM diproses
// apa pun (aturan CLAUDE.md), supaya selalu ada jejak untuk audit/debug.
func (s *Service) LogWebhook(ctx context.Context, n *Notification, headers, payload []byte, ip string) (uint64, error) {
	var ref, event any
	if n != nil {
		ref, event = nullable(n.OrderID), nullable(n.TransactionStatus)
	}
	res, err := s.DB.ExecContext(ctx, `
		INSERT INTO webhook_logs (gateway, event_type, reference_id, signature_valid, is_processed, headers, payload, ip_address)
		VALUES ('midtrans', ?, ?, FALSE, FALSE, ?, ?, ?)`,
		event, ref, string(headers), string(payload), ip)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	return uint64(id), nil
}

// HandleNotification memproses satu notifikasi yang sudah di-log.
//
//  1. Cek signature (SHA512) -> kalau salah, berhenti.
//  2. Tanya status asli ke Midtrans (Status API) -> sumber kebenaran.
//  3. Dalam satu transaksi DB, dengan baris dikunci (FOR UPDATE):
//     update transactions / invoices / services sesuai status.
//     Idempoten: notifikasi yang sama datang 2x tidak mengubah apa-apa lagi.
func (s *Service) HandleNotification(ctx context.Context, logID uint64, n Notification) error {
	if !s.Midtrans.VerifySignature(n.OrderID, n.StatusCode, n.GrossAmount, n.SignatureKey) {
		return ErrBadSignature
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE webhook_logs SET signature_valid = TRUE WHERE id = ?`, logID); err != nil {
		return err
	}

	// Order yang tidak kita kenal (aplikasi lain di akun Midtrans yang sama,
	// atau tes dari dashboard): tandai diproses dan balas 200 supaya
	// Midtrans tidak mengulang terus. Tidak perlu tanya Status API.
	var known bool
	if err := s.DB.GetContext(ctx, &known,
		`SELECT EXISTS(SELECT 1 FROM transactions WHERE reference_id = ? AND gateway = 'midtrans')`, n.OrderID); err != nil {
		return err
	}
	if !known {
		log.Printf("webhook: order_id %s tidak dikenal, diabaikan", n.OrderID)
		_, err := s.DB.ExecContext(ctx, `UPDATE webhook_logs SET is_processed = TRUE WHERE id = ?`, logID)
		return err
	}

	st, raw, err := s.Midtrans.GetStatus(ctx, n.OrderID)
	if err != nil {
		log.Printf("webhook %s: %v", n.OrderID, err)
		return ErrGatewayDown
	}
	outcome := midtrans.Decide(st.TransactionStatus, st.FraudStatus)

	tx, err := s.DB.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var t struct {
		ID        uint64 `db:"id"`
		InvoiceID uint64 `db:"invoice_id"`
		Status    string `db:"status"`
		Amount    string `db:"amount"`
		InvStatus string `db:"inv_status"`
		ServiceID uint64 `db:"service_id"`
		InvTotal  string `db:"total_amount"`
	}
	err = tx.GetContext(ctx, &t, `
		SELECT t.id, t.invoice_id, t.status, t.amount, i.status AS inv_status, i.service_id, i.total_amount
		FROM transactions t JOIN invoices i ON i.id = t.invoice_id
		WHERE t.reference_id = ? AND t.gateway = 'midtrans'
		FOR UPDATE`, n.OrderID)
	if errors.Is(err, sql.ErrNoRows) {
		return s.markProcessed(ctx, tx, logID) // tidak mungkin terjadi (sudah dicek di atas)
	}
	if err != nil {
		return err
	}

	// Nominal dari Midtrans harus sama dengan nominal invoice.
	if !sameAmount(st.GrossAmount, t.InvTotal) {
		log.Printf("PERINGATAN webhook %s: nominal %s != invoice %s", n.OrderID, st.GrossAmount, t.InvTotal)
		return ErrAmountMismatch
	}

	va := st.PermataVANumber
	if len(st.VANumbers) > 0 {
		va = st.VANumbers[0].VANumber
	}
	// Simpan detail terbaru dari Status API (bukan dari body webhook).
	if _, err := tx.ExecContext(ctx, `
		UPDATE transactions SET gateway_transaction_id = COALESCE(gateway_transaction_id, ?),
		       payment_method = ?, va_number = ?, raw_payload = ?
		WHERE id = ?`,
		nullable(st.TransactionID), nullable(st.PaymentType), nullable(va), string(raw), t.ID); err != nil {
		return fmt.Errorf("update detail transaksi: %w", err)
	}

	switch outcome {
	case midtrans.OutcomeSuccess:
		if t.Status == "success" {
			break // sudah diproses sebelumnya (notifikasi dobel)
		}
		if err := exec(ctx, tx,
			`UPDATE transactions SET status = 'success' WHERE id = ?`, t.ID); err != nil {
			return err
		}
		if t.InvStatus != "unpaid" && t.InvStatus != "overdue" {
			// Contoh: invoice sudah dibatalkan karena kedaluwarsa, lalu
			// notifikasi bayar datang sangat telat. Jangan aktifkan diam-diam;
			// catat untuk ditangani admin (refund / aktivasi manual).
			log.Printf("PERINGATAN: pembayaran %s sukses tetapi invoice berstatus %s, perlu cek manual",
				n.OrderID, t.InvStatus)
			break
		}
		if err := exec(ctx, tx,
			`UPDATE invoices SET status = 'paid', paid_at = NOW() WHERE id = ?`, t.InvoiceID); err != nil {
			return err
		}
		// Layanan baru: pending -> provisioning (diambil worker di tahap 8).
		if err := exec(ctx, tx, `
			UPDATE services SET status = 'provisioning', next_due_date = CURDATE() + INTERVAL 1 MONTH
			WHERE id = ? AND status = 'pending'`, t.ServiceID); err != nil {
			return err
		}
		// Perpanjangan (tahap 8): jatuh tempo maju 1 bulan dari due_date
		// invoice ini. Layanan yang di-suspend dibuka lagi oleh worker
		// billing (memanggil agent di luar transaksi ini).
		if err := exec(ctx, tx, `
			UPDATE services s JOIN invoices i ON i.id = ?
			SET s.next_due_date = DATE(i.due_date) + INTERVAL 1 MONTH
			WHERE s.id = ? AND s.status IN ('active', 'suspended')
			  AND (s.next_due_date IS NULL OR s.next_due_date < DATE(i.due_date) + INTERVAL 1 MONTH)`,
			t.InvoiceID, t.ServiceID); err != nil {
			return err
		}

	case midtrans.OutcomePending:
		// Tidak ada perubahan status; detail VA sudah disimpan di atas.

	case midtrans.OutcomeFailed, midtrans.OutcomeExpired:
		newStatus := "failed"
		if outcome == midtrans.OutcomeExpired {
			newStatus = "expired"
		}
		// Jangan turunkan transaksi yang sudah sukses (notifikasi bisa datang
		// tidak berurutan). Invoice dibiarkan unpaid: pembeli masih boleh
		// mencoba bayar lagi sampai due_date; pembatalan diurus ExpireOverdue.
		if err := exec(ctx, tx,
			`UPDATE transactions SET status = ? WHERE id = ? AND status = 'pending'`, newStatus, t.ID); err != nil {
			return err
		}

	case midtrans.OutcomeRefunded:
		if err := exec(ctx, tx,
			`UPDATE transactions SET status = 'refunded' WHERE id = ?`, t.ID); err != nil {
			return err
		}
		log.Printf("PERINGATAN: transaksi %s di-refund/chargeback, layanan perlu dicek admin", n.OrderID)
	}

	return s.markProcessed(ctx, tx, logID)
}

func (s *Service) markProcessed(ctx context.Context, tx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	Commit() error
}, logID uint64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE webhook_logs SET is_processed = TRUE WHERE id = ?`, logID); err != nil {
		return err
	}
	return tx.Commit()
}

func exec(ctx context.Context, tx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, q string, args ...any) error {
	_, err := tx.ExecContext(ctx, q, args...)
	return err
}

// sameAmount membandingkan "50000.00" (Midtrans) dengan "50000.00" (DB)
// sebagai angka, bukan string.
func sameAmount(a, b string) bool {
	x, err1 := strconv.ParseFloat(a, 64)
	y, err2 := strconv.ParseFloat(b, 64)
	return err1 == nil && err2 == nil && x == y
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// HeadersJSON merapikan header request jadi JSON untuk webhook_logs.
func HeadersJSON(h map[string][]string) []byte {
	keep := map[string]string{}
	for _, k := range []string{"Content-Type", "User-Agent", "X-Forwarded-For"} {
		if v, ok := h[k]; ok && len(v) > 0 {
			keep[k] = v[0]
		}
	}
	b, _ := json.Marshal(keep)
	return b
}
