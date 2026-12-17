package handler

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/jmoiron/sqlx"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/auth"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/httpx"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/middleware"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/repository"
)

// Aturan rate limit login (dari CLAUDE.md): maks 5 gagal / 15 menit,
// dihitung per email DAN per IP.
const (
	loginWindowMinutes = 15
	maxFailsPerEmail   = 5
	maxFailsPerIP      = 5
)

type AuthHandler struct {
	DB       *sqlx.DB
	Users    *repository.UserRepository
	Sessions *repository.SessionRepository
	Attempts *repository.LoginAttemptRepository
	Tokens   *auth.TokenService
	Cookies  auth.Cookies
}

// UserDTO: data user yang aman dikirim ke frontend (tanpa password_hash).
type UserDTO struct {
	ID     uint64  `json:"id"`
	Name   string  `json:"name"`
	Email  string  `json:"email"`
	Phone  *string `json:"phone"`
	Role   string  `json:"role"`
	Status string  `json:"status"`
}

func toUserDTO(u *repository.User) UserDTO {
	d := UserDTO{ID: u.ID, Name: u.Name, Email: u.Email, Role: u.Role, Status: u.Status}
	if u.Phone.Valid {
		d.Phone = &u.Phone.String
	}
	return d
}

type authResponse struct {
	User UserDTO `json:"user"`
	// csrf_token juga ada di cookie; dikirim di body supaya frontend
	// mudah menyimpannya untuk header X-CSRF-Token.
	CSRFToken       string `json:"csrf_token"`
	AccessExpiresIn int    `json:"access_expires_in"` // detik
}

// Login: POST /api/auth/login  body: {"email": "...", "password": "..."}
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "INVALID_JSON", "Format request tidak valid")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || req.Password == "" {
		httpx.Error(w, http.StatusUnprocessableEntity, "VALIDATION_ERROR", "Email dan password wajib diisi")
		return
	}
	ctx := r.Context()
	ip := httpx.ClientIP(r)

	// 1. Rate limit dicek SEBELUM password, supaya brute force berhenti.
	byEmail, byIP, err := h.Attempts.CountRecent(ctx, email, ip, loginWindowMinutes)
	if err != nil {
		h.internal(w, "count attempts", err)
		return
	}
	if byEmail >= maxFailsPerEmail || byIP >= maxFailsPerIP {
		w.Header().Set("Retry-After", strconv.Itoa(loginWindowMinutes*60))
		httpx.Error(w, http.StatusTooManyRequests, "TOO_MANY_ATTEMPTS",
			"Terlalu banyak percobaan login gagal. Coba lagi dalam 15 menit")
		return
	}

	// 2. Cek user + password. Pesan error sama untuk "email tidak ada" dan
	//    "password salah", supaya penyerang tidak bisa menebak email terdaftar.
	u, err := h.Users.FindByEmail(ctx, email)
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		h.internal(w, "find user", err)
		return
	}
	hash := ""
	if u != nil {
		hash = u.PasswordHash
	}
	if !auth.CheckPassword(hash, req.Password) {
		if err := h.Attempts.RecordFailure(ctx, email, ip); err != nil {
			log.Printf("record login failure: %v", err)
		}
		httpx.Error(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Email atau password salah")
		return
	}
	if u.Status != "active" {
		httpx.Error(w, http.StatusForbidden, "ACCOUNT_SUSPENDED", "Akun Anda sedang ditangguhkan")
		return
	}

	// 3. Sukses: reset hitungan gagal, buat sesi baru.
	if err := h.Attempts.ClearForEmail(ctx, email); err != nil {
		log.Printf("clear login attempts: %v", err)
	}
	refresh, err := auth.RandomToken()
	if err != nil {
		h.internal(w, "random token", err)
		return
	}
	if err := h.Sessions.Create(ctx, nil, u.ID, auth.HashToken(refresh), ip, r.UserAgent(), int64(h.Cookies.RefreshTTL.Seconds())); err != nil {
		h.internal(w, "create session", err)
		return
	}
	h.issue(w, u, refresh)
}

// Refresh: POST /api/auth/refresh — tukar refresh token lama dengan yang baru
// (rotasi). Token lama langsung dicabut dan tidak bisa dipakai lagi.
func (h *AuthHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(auth.RefreshCookie)
	if err != nil || c.Value == "" {
		httpx.Error(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Silakan login terlebih dahulu")
		return
	}
	ctx := r.Context()

	tx, err := h.DB.BeginTxx(ctx, nil)
	if err != nil {
		h.internal(w, "begin tx", err)
		return
	}
	defer tx.Rollback() // aman dipanggil walau sudah commit

	s, err := h.Sessions.FindByHashForUpdate(ctx, tx, auth.HashToken(c.Value))
	if errors.Is(err, repository.ErrNotFound) {
		h.Cookies.Clear(w)
		httpx.Error(w, http.StatusUnauthorized, "SESSION_INVALID", "Sesi tidak valid, silakan login ulang")
		return
	}
	if err != nil {
		h.internal(w, "find session", err)
		return
	}

	if s.Revoked {
		// Token yang sudah dirotasi dipakai lagi = kemungkinan dicuri.
		// Cabut SEMUA sesi user ini supaya pencuri ikut tertendang.
		if err := h.Sessions.RevokeAllForUser(ctx, tx, s.UserID); err != nil {
			h.internal(w, "revoke all", err)
			return
		}
		if err := tx.Commit(); err != nil {
			h.internal(w, "commit", err)
			return
		}
		log.Printf("PERINGATAN: refresh token lama dipakai ulang untuk user %d, semua sesi dicabut", s.UserID)
		h.Cookies.Clear(w)
		httpx.Error(w, http.StatusUnauthorized, "SESSION_REVOKED", "Sesi dicabut demi keamanan, silakan login ulang")
		return
	}
	if s.Expired {
		h.Cookies.Clear(w)
		httpx.Error(w, http.StatusUnauthorized, "SESSION_EXPIRED", "Sesi habis, silakan login ulang")
		return
	}

	u, err := h.Users.FindByID(ctx, s.UserID)
	if err != nil {
		h.internal(w, "find user", err)
		return
	}
	if u.Status != "active" {
		_ = h.Sessions.Revoke(ctx, tx, s.ID)
		_ = tx.Commit()
		h.Cookies.Clear(w)
		httpx.Error(w, http.StatusForbidden, "ACCOUNT_SUSPENDED", "Akun Anda sedang ditangguhkan")
		return
	}

	refresh, err := auth.RandomToken()
	if err != nil {
		h.internal(w, "random token", err)
		return
	}
	if err := h.Sessions.Revoke(ctx, tx, s.ID); err != nil {
		h.internal(w, "revoke old", err)
		return
	}
	if err := h.Sessions.Create(ctx, tx, u.ID, auth.HashToken(refresh), httpx.ClientIP(r), r.UserAgent(), int64(h.Cookies.RefreshTTL.Seconds())); err != nil {
		h.internal(w, "create session", err)
		return
	}
	if err := tx.Commit(); err != nil {
		h.internal(w, "commit", err)
		return
	}
	h.issue(w, u, refresh)
}

// Logout: POST /api/auth/logout — cabut sesi saat ini dan hapus cookie.
// Tidak butuh access token yang masih hidup, supaya tetap bisa logout
// walau access token sudah kedaluwarsa.
func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(auth.RefreshCookie); err == nil && c.Value != "" {
		if err := h.Sessions.RevokeByHash(r.Context(), auth.HashToken(c.Value)); err != nil {
			h.internal(w, "revoke session", err)
			return
		}
	}
	h.Cookies.Clear(w)
	httpx.JSON(w, http.StatusOK, map[string]bool{"logged_out": true})
}

// Me: GET /api/me — data user yang sedang login.
func (h *AuthHandler) Me(w http.ResponseWriter, r *http.Request) {
	httpx.JSON(w, http.StatusOK, toUserDTO(middleware.CurrentUser(r)))
}

// issue membuat access token + CSRF token, menulis cookie, dan mengirim respons.
func (h *AuthHandler) issue(w http.ResponseWriter, u *repository.User, refresh string) {
	access, err := h.Tokens.NewAccessToken(u.ID, u.Role)
	if err != nil {
		h.internal(w, "sign jwt", err)
		return
	}
	csrf, err := auth.RandomToken()
	if err != nil {
		h.internal(w, "csrf token", err)
		return
	}
	h.Cookies.Set(w, access, refresh, csrf)
	httpx.JSON(w, http.StatusOK, authResponse{
		User:            toUserDTO(u),
		CSRFToken:       csrf,
		AccessExpiresIn: int(h.Tokens.AccessTTL.Seconds()),
	})
}

func (h *AuthHandler) internal(w http.ResponseWriter, what string, err error) {
	log.Printf("auth: %s: %v", what, err)
	httpx.Error(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Terjadi kesalahan server")
}
