package auth

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var secret = []byte("0123456789abcdef0123456789abcdef")

func TestAccessTokenRoundTrip(t *testing.T) {
	ts := &TokenService{Secret: secret, AccessTTL: time.Minute}
	tok, err := ts.NewAccessToken(42, "admin")
	if err != nil {
		t.Fatal(err)
	}
	id, role, err := ts.ParseAccessToken(tok)
	if err != nil || id != 42 || role != "admin" {
		t.Fatalf("got id=%d role=%s err=%v", id, role, err)
	}
}

func TestAccessTokenRejected(t *testing.T) {
	ts := &TokenService{Secret: secret, AccessTTL: time.Minute}
	good, _ := ts.NewAccessToken(1, "client")

	expired, _ := (&TokenService{Secret: secret, AccessTTL: -time.Minute}).NewAccessToken(1, "client")
	otherKey, _ := (&TokenService{Secret: []byte("kunci-lain-kunci-lain-kunci-lain!"), AccessTTL: time.Minute}).NewAccessToken(1, "admin")
	none, _ := jwt.NewWithClaims(jwt.SigningMethodNone, Claims{Role: "admin",
		RegisteredClaims: jwt.RegisteredClaims{Subject: "1", Issuer: "thugpanel-api"}}).SignedString(jwt.UnsafeAllowNoneSignatureType)

	for name, tok := range map[string]string{
		"kedaluwarsa": expired,
		"kunci lain":  otherKey,
		"alg none":    none,
		"diubah":      good[:len(good)-2] + "xx",
		"bukan token": "abc",
	} {
		if _, _, err := ts.ParseAccessToken(tok); err == nil {
			t.Errorf("%s: seharusnya ditolak", name)
		}
	}
}

func TestHashTokenStable(t *testing.T) {
	if HashToken("a") != HashToken("a") || HashToken("a") == HashToken("b") || len(HashToken("a")) != 64 {
		t.Fatal("hash tidak sesuai")
	}
}

func TestPassword(t *testing.T) {
	h, err := HashPassword("rahasia123")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(h, "rahasia123") || CheckPassword(h, "salah") || CheckPassword("", "rahasia123") {
		t.Fatal("cek password salah")
	}
}
