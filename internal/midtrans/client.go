// Package midtrans adalah klien kecil untuk Midtrans Snap + Status API.
//
// Referensi:
//   - Snap:   https://docs.midtrans.com/docs/snap-snap-integration-guide
//   - Notifikasi & signature: https://docs.midtrans.com/reference/receiving-notifications
//   - Siklus status: https://docs.midtrans.com/docs/transaction-status-cycle
package midtrans

import (
	"bytes"
	"context"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const (
	SandboxSnapURL    = "https://app.sandbox.midtrans.com/snap/v1/transactions"
	ProductionSnapURL = "https://app.midtrans.com/snap/v1/transactions"
	SandboxAPIURL     = "https://api.sandbox.midtrans.com"
	ProductionAPIURL  = "https://api.midtrans.com"
)

var ErrNotConfigured = errors.New("MIDTRANS_SERVER_KEY belum diisi")

type Client struct {
	ServerKey string
	// SignatureKey: "Signature Secret Key" dari dashboard (Settings > Access
	// Keys > Payment). Sejak 28 Okt 2026 Midtrans menghitung signature
	// notifikasi dengan kunci ini, BUKAN dengan Server Key.
	// https://docs.midtrans.com/docs/access-keys
	SignatureKey string
	SnapURL      string // endpoint create transaction Snap
	APIURL       string // base URL Core API (untuk cek status)
	HTTP         *http.Client
}

func NewClient(serverKey, signatureKey string, production bool, snapURL, apiURL string) *Client {
	c := &Client{ServerKey: serverKey, SignatureKey: signatureKey, SnapURL: SandboxSnapURL, APIURL: SandboxAPIURL,
		HTTP: &http.Client{Timeout: 15 * time.Second}}
	if production {
		c.SnapURL, c.APIURL = ProductionSnapURL, ProductionAPIURL
	}
	// Override (dipakai saat tes dengan server Midtrans tiruan).
	if snapURL != "" {
		c.SnapURL = snapURL
	}
	if apiURL != "" {
		c.APIURL = apiURL
	}
	return c
}

func (c *Client) Configured() bool { return c.ServerKey != "" }

// ---- Snap ----

type SnapRequest struct {
	TransactionDetails struct {
		OrderID     string `json:"order_id"`
		GrossAmount int64  `json:"gross_amount"` // Rupiah, bilangan bulat
	} `json:"transaction_details"`
	CustomerDetails struct {
		FirstName string `json:"first_name"`
		Email     string `json:"email"`
		Phone     string `json:"phone,omitempty"`
	} `json:"customer_details"`
	ItemDetails []SnapItem  `json:"item_details"`
	Expiry      *SnapExpiry `json:"expiry,omitempty"`
}

type SnapItem struct {
	ID       string `json:"id"`
	Price    int64  `json:"price"`
	Quantity int    `json:"quantity"`
	Name     string `json:"name"`
}

type SnapExpiry struct {
	Unit     string `json:"unit"` // "minute"
	Duration int64  `json:"duration"`
}

type SnapResponse struct {
	Token       string `json:"token"`
	RedirectURL string `json:"redirect_url"`
}

// CreateSnap membuat transaksi Snap dan mengembalikan token + redirect_url.
func (c *Client) CreateSnap(ctx context.Context, req SnapRequest) (*SnapResponse, error) {
	if !c.Configured() {
		return nil, ErrNotConfigured
	}
	body, _ := json.Marshal(req)
	var out SnapResponse
	status, raw, err := c.do(ctx, http.MethodPost, c.SnapURL, body, &out)
	if err != nil {
		return nil, err
	}
	if status != http.StatusCreated && status != http.StatusOK || out.Token == "" {
		return nil, fmt.Errorf("snap gagal: HTTP %d: %s", status, truncate(raw, 300))
	}
	return &out, nil
}

// ---- Status API ----

// Status adalah sebagian isi respons GET /v2/{order_id}/status.
// Field lain diabaikan (Midtrans bisa menambah field kapan saja).
type Status struct {
	StatusCode        string `json:"status_code"`
	OrderID           string `json:"order_id"`
	TransactionID     string `json:"transaction_id"`
	TransactionStatus string `json:"transaction_status"`
	FraudStatus       string `json:"fraud_status"`
	GrossAmount       string `json:"gross_amount"`
	PaymentType       string `json:"payment_type"`
	VANumbers         []struct {
		Bank     string `json:"bank"`
		VANumber string `json:"va_number"`
	} `json:"va_numbers"`
	PermataVANumber string `json:"permata_va_number"`
}

var ErrTransactionNotFound = errors.New("transaksi tidak ditemukan di Midtrans")

// GetStatus menanyakan status transaksi LANGSUNG ke Midtrans. Dipakai di
// webhook sebagai sumber kebenaran, jadi isi body webhook tidak dipercaya
// begitu saja (anjuran Midtrans: verifikasi dengan GET Status).
func (c *Client) GetStatus(ctx context.Context, orderID string) (*Status, []byte, error) {
	if !c.Configured() {
		return nil, nil, ErrNotConfigured
	}
	var st Status
	code, raw, err := c.do(ctx, http.MethodGet, c.APIURL+"/v2/"+url.PathEscape(orderID)+"/status", nil, &st)
	if err != nil {
		return nil, raw, err
	}
	if code == http.StatusNotFound || st.StatusCode == "404" {
		return nil, raw, ErrTransactionNotFound
	}
	if code != http.StatusOK || st.TransactionStatus == "" {
		return nil, raw, fmt.Errorf("status API: HTTP %d: %s", code, truncate(raw, 300))
	}
	return &st, raw, nil
}

// VerifySignature: SHA512(order_id + status_code + gross_amount + SignatureSecretKey).
// gross_amount dipakai persis seperti string di notifikasi (mis. "50000.00").
func (c *Client) VerifySignature(orderID, statusCode, grossAmount, signature string) bool {
	if c.SignatureKey == "" || signature == "" {
		return false
	}
	sum := sha512.Sum512([]byte(orderID + statusCode + grossAmount + c.SignatureKey))
	expected := hex.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(expected), []byte(signature)) == 1
}

func (c *Client) do(ctx context.Context, method, u string, body []byte, out any) (int, []byte, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	// Basic auth: base64("SERVER_KEY:") (password kosong).
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(c.ServerKey+":")))

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("hubungi midtrans: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, out) // body error bisa bukan JSON; status code yang menentukan
	}
	return resp.StatusCode, raw, nil
}

func truncate(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "..."
	}
	return string(b)
}
