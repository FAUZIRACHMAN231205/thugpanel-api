package handler

import (
	"errors"
	"log"
	"net/http"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/checkout"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/httpx"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/payment"
)

type CheckoutHandler struct {
	Service  *checkout.Service
	Payments *payment.Service
}

// checkoutResponse = hasil checkout + data pembayaran Snap.
type checkoutResponse struct {
	*checkout.Result
	// Payment null jika Midtrans sedang gagal; pesanan tetap tersimpan dan
	// frontend bisa mencoba lagi lewat POST /api/invoices/{nomor}/pay.
	Payment      *payment.Payment `json:"payment"`
	PaymentError *string          `json:"payment_error"`
}

// Checkout: POST /api/checkout (publik, dipanggil FE-Billing).
// Body: {"name","email","phone","password","product_id","project_name"}
func (h *CheckoutHandler) Checkout(w http.ResponseWriter, r *http.Request) {
	var req checkout.Request
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "INVALID_JSON", "Format request tidak valid")
		return
	}
	subdomain, fieldErrs := req.Normalize()
	if fieldErrs != nil {
		httpx.ValidationError(w, fieldErrs)
		return
	}

	res, err := h.Service.Checkout(r.Context(), req, subdomain)
	switch {
	case err == nil:
		out := checkoutResponse{Result: res}
		if p, perr := h.Payments.CreateForInvoice(r.Context(), res.InvoiceNumber); perr != nil {
			log.Printf("checkout %s: buat pembayaran: %v", res.InvoiceNumber, perr)
			msg := "Pesanan tersimpan, tetapi pembayaran belum bisa dibuat. Coba lagi sebentar."
			out.PaymentError = &msg
		} else {
			out.Payment = p
		}
		httpx.JSON(w, http.StatusCreated, out)
	case errors.Is(err, checkout.ErrProductNotFound):
		httpx.Error(w, http.StatusNotFound, "PRODUCT_NOT_FOUND", "Paket tidak ditemukan atau tidak aktif")
	case errors.Is(err, checkout.ErrOutOfStock):
		httpx.Error(w, http.StatusConflict, "OUT_OF_STOCK", "Maaf, slot paket ini sudah habis")
	case errors.Is(err, checkout.ErrCapacityUnavailable):
		httpx.Error(w, http.StatusServiceUnavailable, "CAPACITY_UNAVAILABLE", "Kapasitas VPS sedang tidak dapat dipastikan. Muat ulang katalog atau coba lagi nanti.")
	case errors.Is(err, checkout.ErrCapacityInsufficient):
		httpx.Error(w, http.StatusConflict, "CAPACITY_INSUFFICIENT", "Ruang host untuk VPS saat ini tidak mencukupi")
	case errors.Is(err, checkout.ErrEmailTaken):
		httpx.Error(w, http.StatusConflict, "EMAIL_TAKEN", "Email sudah terdaftar. Silakan login di ThugPanel")
	case errors.Is(err, checkout.ErrDomainTaken):
		httpx.Error(w, http.StatusConflict, "DOMAIN_TAKEN", "Nama proyek sudah dipakai, coba nama lain")
	default:
		log.Printf("checkout: %v", err)
		httpx.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Terjadi kesalahan server")
	}
}
