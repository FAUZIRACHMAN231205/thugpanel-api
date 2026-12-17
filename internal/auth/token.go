// Package auth berisi logika token: access token (JWT), refresh token, dan CSRF.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Claims adalah isi access token.
type Claims struct {
	Role string `json:"role"`
	jwt.RegisteredClaims
}

type TokenService struct {
	Secret    []byte
	AccessTTL time.Duration
}

// NewAccessToken membuat JWT berumur pendek berisi user id (sub) dan role.
func (t *TokenService) NewAccessToken(userID uint64, role string) (string, error) {
	now := time.Now()
	claims := Claims{
		Role: role,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   strconv.FormatUint(userID, 10),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(t.AccessTTL)),
			Issuer:    "thugpanel-api",
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(t.Secret)
}

// ParseAccessToken memvalidasi tanda tangan + masa berlaku, lalu
// mengembalikan user id dan role.
func (t *TokenService) ParseAccessToken(token string) (uint64, string, error) {
	var c Claims
	_, err := jwt.ParseWithClaims(token, &c, func(*jwt.Token) (any, error) { return t.Secret, nil },
		jwt.WithValidMethods([]string{"HS256"}), // cegah serangan "alg: none"
		jwt.WithIssuer("thugpanel-api"),
	)
	if err != nil {
		return 0, "", err
	}
	id, err := strconv.ParseUint(c.Subject, 10, 64)
	if err != nil || id == 0 {
		return 0, "", errors.New("subject token tidak valid")
	}
	return id, c.Role, nil
}

// RandomToken membuat token acak 32 byte (untuk refresh token & CSRF).
func RandomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken: yang disimpan di DB hanya hash SHA-256 dari refresh token,
// jadi kalau DB bocor, token aslinya tidak bisa dipakai. (SHA-256 cukup
// karena token-nya acak 256 bit; bcrypt hanya perlu untuk password manusia.)
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
