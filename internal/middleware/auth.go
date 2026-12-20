// Package middleware berisi middleware HTTP: autentikasi, CSRF, dan role.
package middleware

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/auth"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/httpx"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/repository"
)

type ctxKey int

const userKey ctxKey = 1

// CurrentUser mengambil user yang sudah login dari context request.
// Hanya valid di dalam route yang memakai Authenticate.
func CurrentUser(r *http.Request) *repository.User {
	u, _ := r.Context().Value(userKey).(*repository.User)
	return u
}

type Auth struct {
	Tokens               *auth.TokenService
	Users                *repository.UserRepository
	AllowLocalRoleSwitch bool
}

// Authenticate mewajibkan access token yang valid, dari cookie access_token
// atau header "Authorization: Bearer <token>". User dibaca ulang dari DB
// supaya akun yang di-suspend admin langsung tidak bisa akses.
func (a *Auth) Authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Dev-only role selection. The API config refuses this mode on a
		// non-loopback bind, and this request check refuses non-loopback peers.
		if role := r.Header.Get("X-Local-Dev-Role"); role != "" && a.AllowLocalRoleSwitch {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			ip := net.ParseIP(host)
			if err != nil || ip == nil || !ip.IsLoopback() {
				httpx.Error(w, http.StatusForbidden, "LOCAL_ROLE_SWITCH_DENIED", "Pemilih role lokal hanya tersedia dari koneksi loopback")
				return
			}
			if role != "admin" && role != "client" {
				httpx.Error(w, http.StatusBadRequest, "LOCAL_ROLE_INVALID", "Role lokal harus admin atau client")
				return
			}
			u, err := a.Users.FindFirstActiveByRole(r.Context(), role)
			if errors.Is(err, repository.ErrNotFound) {
				httpx.Error(w, http.StatusForbidden, "LOCAL_ROLE_UNAVAILABLE", "Tidak ada akun aktif untuk role lokal ini")
				return
			}
			if err != nil {
				log.Printf("auth: load local role user: %v", err)
				httpx.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Terjadi kesalahan server")
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey, u)))
			return
		}

		token := ""
		if c, err := r.Cookie(auth.AccessCookie); err == nil {
			token = c.Value
		} else if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
			token = strings.TrimPrefix(h, "Bearer ")
		}
		if token == "" {
			httpx.Error(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Silakan login terlebih dahulu")
			return
		}

		userID, _, err := a.Tokens.ParseAccessToken(token)
		if err != nil {
			httpx.Error(w, http.StatusUnauthorized, "TOKEN_INVALID", "Sesi tidak valid atau kedaluwarsa")
			return
		}

		u, err := a.Users.FindByID(r.Context(), userID)
		if errors.Is(err, repository.ErrNotFound) {
			httpx.Error(w, http.StatusUnauthorized, "TOKEN_INVALID", "Sesi tidak valid atau kedaluwarsa")
			return
		}
		if err != nil {
			log.Printf("auth: load user: %v", err)
			httpx.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Terjadi kesalahan server")
			return
		}
		if u.Status != "active" {
			httpx.Error(w, http.StatusForbidden, "ACCOUNT_SUSPENDED", "Akun Anda sedang ditangguhkan")
			return
		}

		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey, u)))
	})
}

// RequireRole membatasi route untuk role tertentu (mis. "admin").
// Harus dipasang SETELAH Authenticate.
func RequireRole(role string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			u := CurrentUser(r)
			if u == nil || u.Role != role {
				httpx.Error(w, http.StatusForbidden, "FORBIDDEN", "Anda tidak punya akses ke fitur ini")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CSRF (pola double-submit cookie): untuk method yang mengubah data
// (POST/PUT/PATCH/DELETE) DAN request membawa cookie login, header
// X-CSRF-Token wajib sama dengan cookie csrf_token.
//
// Request tanpa cookie login (mis. webhook Midtrans, atau curl dengan
// Authorization: Bearer) tidak dicek, karena browser tidak bisa dipaksa
// mengirim header Authorization dari situs lain.
func CSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if !hasCookie(r, auth.AccessCookie) && !hasCookie(r, auth.RefreshCookie) {
			next.ServeHTTP(w, r)
			return
		}
		c, err := r.Cookie(auth.CSRFCookie)
		header := r.Header.Get(auth.CSRFHeader)
		if err != nil || c.Value == "" || header == "" ||
			subtle.ConstantTimeCompare([]byte(c.Value), []byte(header)) != 1 {
			httpx.Error(w, http.StatusForbidden, "CSRF_INVALID", "Token CSRF tidak valid")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func hasCookie(r *http.Request, name string) bool {
	c, err := r.Cookie(name)
	return err == nil && c.Value != ""
}
