package auth

import (
	"net/http"
	"time"
)

const (
	AccessCookie  = "access_token"
	RefreshCookie = "refresh_token"
	CSRFCookie    = "csrf_token"
	CSRFHeader    = "X-CSRF-Token"
)

type Cookies struct {
	Secure     bool
	AccessTTL  time.Duration
	RefreshTTL time.Duration
}

// Set menulis 3 cookie:
//   - access_token: HttpOnly, dikirim ke semua endpoint.
//   - refresh_token: HttpOnly, hanya dikirim ke /api/auth (lebih sempit = lebih aman).
//   - csrf_token: TIDAK HttpOnly, supaya JavaScript frontend bisa membacanya
//     dan mengirim ulang lewat header X-CSRF-Token (pola double-submit).
func (c Cookies) Set(w http.ResponseWriter, access, refresh, csrf string) {
	c.write(w, AccessCookie, access, "/", c.AccessTTL, true)
	c.write(w, RefreshCookie, refresh, "/api/auth", c.RefreshTTL, true)
	c.write(w, CSRFCookie, csrf, "/", c.RefreshTTL, false)
}

// Clear menghapus semua cookie auth (logout).
func (c Cookies) Clear(w http.ResponseWriter) {
	c.write(w, AccessCookie, "", "/", -1, true)
	c.write(w, RefreshCookie, "", "/api/auth", -1, true)
	c.write(w, CSRFCookie, "", "/", -1, false)
}

func (c Cookies) write(w http.ResponseWriter, name, value, path string, ttl time.Duration, httpOnly bool) {
	ck := &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		HttpOnly: httpOnly,
		Secure:   c.Secure,
		SameSite: http.SameSiteLaxMode,
	}
	if ttl < 0 {
		ck.MaxAge = -1
	} else {
		ck.MaxAge = int(ttl.Seconds())
	}
	http.SetCookie(w, ck)
}
