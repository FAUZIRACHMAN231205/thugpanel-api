package handler

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"

	"github.com/go-chi/chi/v5"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/httpx"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/midtrans"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/payment"
)

var invoiceNumberRe = regexp.MustCompile(`^INV-[0-9]{6}-[0-9]{4,}$`)

type PaymentHandler struct {
	Service *payment.Service
}

// Pay: POST /api/invoices/{invoice_number}/pay — buat (atau pakai ulang)
// pembayaran Snap. Dipakai FE-Billing kalau popup tertutup / ingin bayar lagi.
func (h *PaymentHandler) Pay(w http.ResponseWriter, r *http.Request) {
	no := chi.URLParam(r, "invoice_number")
	if !invoiceNumberRe.MatchString(no) {
		httpx.Error(w, http.StatusNotFound, "INVOICE_NOT_FOUND", "Invoice tidak ditemukan")
		return
	}
	p, err := h.Service.CreateForInvoice(r.Context(), no)
	if err != nil {
		writePaymentError(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, p)
}

func writePaymentError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, payment.ErrInvoiceNotFound):
		httpx.Error(w, http.StatusNotFound, "INVOICE_NOT_FOUND", "Invoice tidak ditemukan")
	case errors.Is(err, payment.ErrInvoiceNotOpen):
		httpx.Error(w, http.StatusConflict, "INVOICE_NOT_PAYABLE", "Invoice sudah dibayar, dibatalkan, atau lewat jatuh tempo")
	case errors.Is(err, midtrans.ErrNotConfigured):
		httpx.Error(w, http.StatusServiceUnavailable, "PAYMENT_NOT_CONFIGURED", "Pembayaran belum dikonfigurasi di server")
	default:
		log.Printf("payment: %v", err)
		httpx.Error(w, http.StatusBadGateway, "PAYMENT_GATEWAY_ERROR", "Gagal menghubungi payment gateway, coba lagi")
	}
}

// Status: GET /api/invoices/{invoice_number}/status — dipakai FE-Billing
// untuk halaman "menunggu pembayaran" (polling tiap beberapa detik).
func (h *PaymentHandler) Status(w http.ResponseWriter, r *http.Request) {
	no := chi.URLParam(r, "invoice_number")
	if !invoiceNumberRe.MatchString(no) {
		httpx.Error(w, http.StatusNotFound, "INVOICE_NOT_FOUND", "Invoice tidak ditemukan")
		return
	}
	st, err := h.Service.Status(r.Context(), no)
	if errors.Is(err, payment.ErrInvoiceNotFound) {
		httpx.Error(w, http.StatusNotFound, "INVOICE_NOT_FOUND", "Invoice tidak ditemukan")
		return
	}
	if err != nil {
		log.Printf("invoice status: %v", err)
		httpx.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Terjadi kesalahan server")
		return
	}
	httpx.JSON(w, http.StatusOK, st)
}

// MidtransWebhook: POST /api/webhooks/midtrans — dipanggil server Midtrans.
// Kode respons penting: 2xx = diterima; selain itu Midtrans akan mengulang.
func (h *PaymentHandler) MidtransWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "INVALID_BODY", "Body tidak valid")
		return
	}
	ctx := r.Context()
	ip := httpx.ClientIP(r)
	headers := payment.HeadersJSON(r.Header)

	var n payment.Notification
	if err := json.Unmarshal(body, &n); err != nil || n.OrderID == "" {
		// Kolom payload bertipe JSON, jadi body yang bukan JSON dibungkus dulu.
		wrapped, _ := json.Marshal(map[string]string{"raw": string(body)})
		if _, lerr := h.Service.LogWebhook(ctx, nil, headers, wrapped, ip); lerr != nil {
			log.Printf("webhook log: %v", lerr)
		}
		httpx.Error(w, http.StatusBadRequest, "INVALID_NOTIFICATION", "Notifikasi tidak valid")
		return
	}

	logID, err := h.Service.LogWebhook(ctx, &n, headers, body, ip)
	if err != nil {
		log.Printf("webhook log: %v", err)
		httpx.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Gagal menyimpan log")
		return
	}

	switch err := h.Service.HandleNotification(ctx, logID, n); {
	case err == nil:
		httpx.JSON(w, http.StatusOK, map[string]bool{"received": true})
	case errors.Is(err, payment.ErrBadSignature):
		log.Printf("webhook: signature salah untuk order %s dari %s", n.OrderID, ip)
		httpx.Error(w, http.StatusForbidden, "INVALID_SIGNATURE", "Signature tidak valid")
	case errors.Is(err, payment.ErrGatewayDown):
		httpx.Error(w, http.StatusServiceUnavailable, "GATEWAY_UNAVAILABLE", "Coba lagi nanti")
	case errors.Is(err, payment.ErrAmountMismatch):
		httpx.Error(w, http.StatusUnprocessableEntity, "AMOUNT_MISMATCH", "Nominal tidak sesuai")
	default:
		log.Printf("webhook %s: %v", n.OrderID, err)
		httpx.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Terjadi kesalahan server")
	}
}
