// Package secretbox mengenkripsi data rahasia yang harus bisa dibaca lagi
// (secret agent, password awal root VPS) dengan AES-256-GCM.
//
// Kunci diturunkan dari APP_ENCRYPTION_KEY lewat SHA-256, jadi isi .env cukup
// string acak panjang (mis. hasil `go run ./cmd/genkey`). Format simpan:
// "v1:" + base64(nonce || ciphertext).
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

const prefix = "v1:"

var ErrInvalid = errors.New("data terenkripsi tidak valid atau kunci salah")

type Box struct{ aead cipher.AEAD }

// New membuat Box. key minimal 32 karakter.
func New(key string) (*Box, error) {
	if len(key) < 32 {
		return nil, errors.New("kunci enkripsi minimal 32 karakter")
	}
	sum := sha256.Sum256([]byte(key))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

func (b *Box) Encrypt(plain string) (string, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := b.aead.Seal(nonce, nonce, []byte(plain), nil)
	return prefix + base64.StdEncoding.EncodeToString(out), nil
}

func (b *Box) Decrypt(enc string) (string, error) {
	if !strings.HasPrefix(enc, prefix) {
		return "", ErrInvalid
	}
	raw, err := base64.StdEncoding.DecodeString(enc[len(prefix):])
	if err != nil || len(raw) < b.aead.NonceSize() {
		return "", ErrInvalid
	}
	n := b.aead.NonceSize()
	plain, err := b.aead.Open(nil, raw[:n], raw[n:], nil)
	if err != nil {
		return "", ErrInvalid
	}
	return string(plain), nil
}
