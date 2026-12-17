package httpx

import (
	"encoding/json"
	"net"
	"net/http"
)

// DecodeJSON membaca body JSON (maks 64 KB) ke dst.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	return json.NewDecoder(r.Body).Decode(dst)
}

// ClientIP mengambil IP dari koneksi TCP langsung.
//
// Sengaja TIDAK membaca header X-Forwarded-For / X-Real-IP: header itu bisa
// diisi bebas oleh penyerang untuk mengakali rate limit login. Kalau nanti
// API dipasang di belakang Nginx, tambahkan pembacaan header itu HANYA
// untuk request yang datang dari IP Nginx.
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
