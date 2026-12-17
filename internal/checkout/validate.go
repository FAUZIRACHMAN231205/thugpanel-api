// Package checkout: logika pembelian paket dari FE-Billing.
package checkout

import (
	"net/mail"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Request adalah body POST /api/checkout.
type Request struct {
	Name        string `json:"name"`
	Email       string `json:"email"`
	Phone       string `json:"phone"`
	Password    string `json:"password"`
	ProductID   uint   `json:"product_id"`
	ProjectName string `json:"project_name"`
}

// FieldErrors: pesan error per field, supaya frontend bisa menampilkannya
// di bawah input yang salah.
type FieldErrors map[string]string

var (
	phoneRe = regexp.MustCompile(`^\+?[0-9]{8,15}$`)
	// subdomain: huruf kecil/angka/tanda minus, 3-32 karakter,
	// tidak boleh diawali/diakhiri minus.
	subdomainRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{1,30}[a-z0-9])$`)
	nonSlugRe   = regexp.MustCompile(`[^a-z0-9-]+`)
	dashesRe    = regexp.MustCompile(`-{2,}`)
)

// Nama yang tidak boleh dipakai pelanggan karena dipakai sistem.
var reservedSubdomains = map[string]bool{
	"www": true, "api": true, "admin": true, "panel": true, "billing": true,
	"mail": true, "smtp": true, "ftp": true, "ns1": true, "ns2": true,
	"root": true, "localhost": true, "static": true, "cdn": true,
}

// Slugify mengubah "Toko Budi Jaya!" menjadi "toko-budi-jaya".
func Slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "_", "-")
	s = nonSlugRe.ReplaceAllString(s, "-")
	s = dashesRe.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

// Normalize merapikan input (trim, huruf kecil email) lalu memvalidasi.
// Mengembalikan subdomain hasil slug dan error per field (nil jika valid).
func (r *Request) Normalize() (subdomain string, errs FieldErrors) {
	errs = FieldErrors{}
	r.Name = strings.TrimSpace(r.Name)
	r.Email = strings.ToLower(strings.TrimSpace(r.Email))
	r.Phone = strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(r.Phone), " ", ""), "-", "")

	if n := utf8.RuneCountInString(r.Name); n < 2 || n > 100 {
		errs["name"] = "Nama wajib diisi (2-100 karakter)"
	}
	if a, err := mail.ParseAddress(r.Email); err != nil || a.Address != r.Email || len(r.Email) > 150 {
		errs["email"] = "Format email tidak valid"
	}
	if r.Phone != "" && !phoneRe.MatchString(r.Phone) {
		errs["phone"] = "Nomor HP hanya angka, 8-15 digit (boleh diawali +)"
	}
	// bcrypt hanya memakai 72 byte pertama, jadi batasi di 72.
	if len(r.Password) < 8 || len(r.Password) > 72 {
		errs["password"] = "Password 8-72 karakter"
	}
	if r.ProductID == 0 {
		errs["product_id"] = "Paket wajib dipilih"
	}

	subdomain = Slugify(r.ProjectName)
	switch {
	case !subdomainRe.MatchString(subdomain):
		errs["project_name"] = "Nama proyek 3-32 karakter: huruf, angka, atau tanda minus"
	case reservedSubdomains[subdomain]:
		errs["project_name"] = "Nama proyek ini tidak boleh dipakai"
	}

	if len(errs) == 0 {
		return subdomain, nil
	}
	return subdomain, errs
}
