// Package payment: membuat pembayaran Snap untuk invoice, memproses webhook
// Midtrans, dan membatalkan invoice yang tidak dibayar sampai jatuh tempo.
package payment

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/midtrans"
)

var (
	ErrInvoiceNotFound = errors.New("invoice tidak ditemukan")
	ErrInvoiceNotOpen  = errors.New("invoice sudah tidak bisa dibayar")
)

type Service struct {
	DB       *sqlx.DB
	Midtrans *midtrans.Client
	// ExpiryGrace: invoice baru dibatalkan setelah due_date + grace, supaya
	// pembayaran di detik terakhir yang notifikasinya telat tetap tercatat.
	ExpiryGrace time.Duration
	// RenewalPayDays: invoice perpanjangan masih boleh dibayar sampai
	// due_date + sekian hari (= batas suspend + batas terminate, tahap 8).
	// Membayar invoice overdue akan membuka kembali layanan yang di-suspend.
	RenewalPayDays int
}

// Payment dikirim ke frontend untuk membuka popup Snap.
type Payment struct {
	OrderID     string    `json:"order_id"`
	Token       string    `json:"token"`        // untuk window.snap.pay(token)
	RedirectURL string    `json:"redirect_url"` // alternatif: buka halaman Midtrans
	ExpiresAt   time.Time `json:"expires_at"`
}

// payUntil: batas bayar. Layanan baru (pending): sebelum due_date.
// Perpanjangan (active/suspended): boleh telat sampai sebelum layanan dihapus.
const payUntil = `(CASE WHEN sv.status IN ('active', 'suspended')
	THEN i.due_date + INTERVAL ? DAY ELSE i.due_date END)`

type invoiceForPay struct {
	ID            uint64         `db:"id"`
	InvoiceNumber string         `db:"invoice_number"`
	Total         string         `db:"total_amount"`
	Status        string         `db:"status"`
	DueDate       time.Time      `db:"due_date"`
	PayUntil      time.Time      `db:"pay_until"`
	MinutesLeft   int64          `db:"minutes_left"`
	UserName      string         `db:"user_name"`
	UserEmail     string         `db:"user_email"`
	UserPhone     sql.NullString `db:"user_phone"`
	ProductID     uint           `db:"product_id"`
	ProductName   string         `db:"product_name"`
}

// CreateForInvoice mengembalikan pembayaran Snap untuk invoice unpaid.
// Jika sudah ada transaksi pending yang belum kedaluwarsa, transaksi itu
// dipakai ulang (token Snap boleh dibuka berkali-kali), jadi tombol
// "Bayar" yang diklik berulang tidak membuat tagihan ganda di Midtrans.
func (s *Service) CreateForInvoice(ctx context.Context, invoiceNumber string) (*Payment, error) {
	var inv invoiceForPay
	err := s.DB.GetContext(ctx, &inv, `
		SELECT i.id, i.invoice_number, i.total_amount, i.status, i.due_date,
		       `+payUntil+` AS pay_until, TIMESTAMPDIFF(MINUTE, NOW(), `+payUntil+`) AS minutes_left,
		       u.name AS user_name, u.email AS user_email, u.phone AS user_phone,
		       p.id AS product_id, p.name AS product_name
		FROM invoices i
		JOIN users u ON u.id = i.user_id
		JOIN services sv ON sv.id = i.service_id
		JOIN products p ON p.id = sv.product_id
		WHERE i.invoice_number = ?`, s.RenewalPayDays, s.RenewalPayDays, invoiceNumber)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvoiceNotFound
	}
	if err != nil {
		return nil, err
	}
	if (inv.Status != "unpaid" && inv.Status != "overdue") || inv.MinutesLeft < 1 {
		return nil, ErrInvoiceNotOpen
	}

	// Pakai ulang transaksi pending yang masih berlaku.
	var existing struct {
		OrderID string    `db:"reference_id"`
		URL     string    `db:"payment_url"`
		Expires time.Time `db:"expires_at"`
	}
	err = s.DB.GetContext(ctx, &existing, `
		SELECT reference_id, payment_url, expires_at FROM transactions
		WHERE invoice_id = ? AND gateway = 'midtrans' AND status = 'pending'
		  AND payment_url IS NOT NULL AND expires_at > NOW()
		ORDER BY id DESC LIMIT 1`, inv.ID)
	if err == nil {
		return &Payment{OrderID: existing.OrderID, Token: tokenFromURL(existing.URL),
			RedirectURL: existing.URL, ExpiresAt: existing.Expires}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	amount, err := rupiah(inv.Total)
	if err != nil {
		return nil, err
	}
	suffix := make([]byte, 3)
	if _, err := rand.Read(suffix); err != nil {
		return nil, err
	}
	// order_id unik per percobaan bayar (Midtrans menolak order_id ganda).
	orderID := inv.InvoiceNumber + "-" + hex.EncodeToString(suffix)

	var req midtrans.SnapRequest
	req.TransactionDetails.OrderID = orderID
	req.TransactionDetails.GrossAmount = amount
	req.CustomerDetails.FirstName = inv.UserName
	req.CustomerDetails.Email = inv.UserEmail
	req.CustomerDetails.Phone = inv.UserPhone.String
	req.ItemDetails = []midtrans.SnapItem{{
		ID: strconv.Itoa(int(inv.ProductID)), Price: amount, Quantity: 1, Name: cut(inv.ProductName+" (1 bulan)", 50),
	}}
	// Snap kedaluwarsa bersamaan dengan invoice.
	req.Expiry = &midtrans.SnapExpiry{Unit: "minute", Duration: inv.MinutesLeft}

	snap, err := s.Midtrans.CreateSnap(ctx, req)
	if err != nil {
		return nil, err
	}

	if _, err := s.DB.ExecContext(ctx, `
		INSERT INTO transactions (invoice_id, gateway, reference_id, payment_url, amount, status, expires_at)
		VALUES (?, 'midtrans', ?, ?, ?, 'pending', ?)`,
		inv.ID, orderID, snap.RedirectURL, inv.Total, inv.PayUntil); err != nil {
		return nil, fmt.Errorf("simpan transaksi: %w", err)
	}
	return &Payment{OrderID: orderID, Token: snap.Token, RedirectURL: snap.RedirectURL, ExpiresAt: inv.PayUntil}, nil
}

// ---- Status untuk FE-Billing ----

type InvoiceStatus struct {
	InvoiceNumber string     `json:"invoice_number"`
	Status        string     `json:"status"` // unpaid | paid | overdue | cancelled
	TotalAmount   float64    `json:"total_amount"`
	DueDate       time.Time  `json:"due_date"`
	PaidAt        *time.Time `json:"paid_at"`
	ServiceStatus string     `json:"service_status"` // pending | provisioning | active | ...
}

func (s *Service) Status(ctx context.Context, invoiceNumber string) (*InvoiceStatus, error) {
	var st InvoiceStatus
	err := s.DB.QueryRowxContext(ctx, `
		SELECT i.invoice_number, i.status, i.total_amount, i.due_date, i.paid_at, sv.status
		FROM invoices i JOIN services sv ON sv.id = i.service_id
		WHERE i.invoice_number = ?`, invoiceNumber).
		Scan(&st.InvoiceNumber, &st.Status, &st.TotalAmount, &st.DueDate, &st.PaidAt, &st.ServiceStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvoiceNotFound
	}
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// ---- Pembatalan invoice kedaluwarsa ----

// ExpireOverdue membatalkan invoice pertama (layanan masih pending) yang
// lewat jatuh tempo tanpa dibayar: invoice -> cancelled, service ->
// terminated (slot kembali tersedia), transaksi pending -> expired.
//
// Ini perlu karena Midtrans hanya mengirim notifikasi "expire" jika pembeli
// sempat memilih metode bayar. Kalau popup Snap tidak pernah dibuka, tidak
// ada notifikasi sama sekali dan slot akan terkunci selamanya.
func (s *Service) ExpireOverdue(ctx context.Context) (int, error) {
	ids := []uint64{}
	if err := s.DB.SelectContext(ctx, &ids, `
		SELECT i.id FROM invoices i JOIN services sv ON sv.id = i.service_id
		WHERE i.status = 'unpaid' AND sv.status = 'pending'
		  AND i.due_date < NOW() - INTERVAL ? SECOND
		LIMIT 100`, int64(s.ExpiryGrace.Seconds())); err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		ok, err := s.expireOne(ctx, id)
		if err != nil {
			return n, err
		}
		if ok {
			n++
		}
	}
	return n, nil
}

func (s *Service) expireOne(ctx context.Context, invoiceID uint64) (bool, error) {
	tx, err := s.DB.BeginTxx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	// Kunci & cek ulang di dalam transaksi: bisa saja webhook sukses masuk
	// tepat di antara SELECT di atas dan baris ini.
	var serviceID uint64
	err = tx.GetContext(ctx, &serviceID, `
		SELECT service_id FROM invoices WHERE id = ? AND status = 'unpaid'
		  AND due_date < NOW() - INTERVAL ? SECOND FOR UPDATE`, invoiceID, int64(s.ExpiryGrace.Seconds()))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, q := range []string{
		`UPDATE invoices SET status = 'cancelled' WHERE id = ?`,
		`UPDATE transactions SET status = 'expired' WHERE invoice_id = ? AND status = 'pending'`,
	} {
		if _, err := tx.ExecContext(ctx, q, invoiceID); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE services SET status = 'terminated' WHERE id = ? AND status = 'pending'`, serviceID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// RunExpiryLoop menjalankan ExpireOverdue tiap interval sampai ctx dibatalkan.
func (s *Service) RunExpiryLoop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if n, err := s.ExpireOverdue(ctx); err != nil {
			log.Printf("expire invoice: %v", err)
		} else if n > 0 {
			log.Printf("expire invoice: %d invoice dibatalkan, slot dibebaskan", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ---- helper ----

// rupiah mengubah "50000.00" menjadi 50000. Midtrans butuh bilangan bulat.
func rupiah(dec string) (int64, error) {
	f, err := strconv.ParseFloat(dec, 64)
	if err != nil || f <= 0 || f != math.Trunc(f) {
		return 0, fmt.Errorf("nominal %q bukan rupiah bulat", dec)
	}
	return int64(f), nil
}

// tokenFromURL: redirect_url Snap berbentuk .../snap/v2/vtweb/<token>.
func tokenFromURL(u string) string {
	if i := strings.LastIndex(u, "/"); i >= 0 {
		return u[i+1:]
	}
	return ""
}

func cut(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
