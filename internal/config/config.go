// Package config membaca konfigurasi aplikasi dari environment (.env).
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	AppPort string

	DBHost string
	DBPort string
	DBUser string
	DBPass string
	DBName string

	// CORSOrigins: daftar origin frontend yang boleh memanggil API.
	CORSOrigins []string

	// Auth
	JWTSecret    []byte        // kunci tanda tangan access token (min. 32 karakter)
	AccessTTL    time.Duration // umur access token
	RefreshTTL   time.Duration // umur refresh token / sesi login
	CookieSecure bool          // true di produksi (HTTPS); false untuk localhost

	// Checkout
	BaseDomain string        // domain induk subdomain pelanggan
	InvoiceTTL time.Duration // batas waktu bayar invoice

	// Midtrans
	MidtransServerKey  string
	MidtransSigningKey string // Signature Secret Key (verifikasi webhook)
	MidtransProduction bool
	MidtransSnapURL    string // override (tes); kosong = default sandbox/production
	MidtransAPIURL     string // override (tes)

	// Database pelanggan shared hosting (fitur Databases di panel)
	HostingDBDSN  string // akun MySQL ber-hak CREATE/DROP DATABASE & USER; kosong = fitur nonaktif
	HostingDBHost string // host untuk user MySQL pelanggan, default "localhost"
}

// Load membaca file .env (jika ada) lalu mengisi Config dari environment.
// Variabel environment yang sudah di-set di sistem tidak ditimpa oleh .env.
func Load() (*Config, error) {
	_ = godotenv.Load() // .env opsional; di server bisa pakai env sistem

	cfg := &Config{
		AppPort: getEnv("APP_PORT", "8080"),
		DBHost:  getEnv("DB_HOST", "127.0.0.1"),
		DBPort:  getEnv("DB_PORT", "3306"),
		DBUser:  os.Getenv("DB_USER"),
		DBPass:  os.Getenv("DB_PASSWORD"),
		DBName:  getEnv("DB_NAME", "server_db"),

		CORSOrigins: splitList(getEnv("CORS_ALLOWED_ORIGINS", "http://localhost:3000,http://localhost:3001")),
	}

	if cfg.DBUser == "" {
		return nil, fmt.Errorf("DB_USER wajib diisi di .env")
	}

	secret := os.Getenv("JWT_SECRET")
	if len(secret) < 32 {
		return nil, fmt.Errorf("JWT_SECRET wajib diisi di .env, minimal 32 karakter acak")
	}
	cfg.JWTSecret = []byte(secret)
	cfg.AccessTTL = time.Duration(getInt("ACCESS_TOKEN_MINUTES", 15)) * time.Minute
	cfg.RefreshTTL = time.Duration(getInt("REFRESH_TOKEN_DAYS", 7)) * 24 * time.Hour
	cfg.CookieSecure = getEnv("COOKIE_SECURE", "false") == "true"
	cfg.BaseDomain = strings.ToLower(getEnv("BASE_DOMAIN", "thugpanel.test"))
	cfg.InvoiceTTL = time.Duration(getInt("INVOICE_DUE_HOURS", 24)) * time.Hour
	cfg.MidtransServerKey = os.Getenv("MIDTRANS_SERVER_KEY")
	cfg.MidtransSigningKey = os.Getenv("MIDTRANS_SIGNATURE_KEY")
	cfg.MidtransProduction = getEnv("MIDTRANS_IS_PRODUCTION", "false") == "true"
	cfg.MidtransSnapURL = os.Getenv("MIDTRANS_SNAP_URL")
	cfg.MidtransAPIURL = os.Getenv("MIDTRANS_API_URL")
	cfg.HostingDBDSN = os.Getenv("HOSTING_DB_DSN")
	cfg.HostingDBHost = getEnv("HOSTING_DB_HOST", "localhost")
	return cfg, nil
}

// DSN membentuk connection string MySQL. parseTime=true supaya kolom
// DATETIME/TIMESTAMP otomatis jadi time.Time di Go.
func (c *Config) DSN() string {
	return fmt.Sprintf("%s:%s@tcp(%s:%s)/%s?parseTime=true&loc=Local&charset=utf8mb4",
		c.DBUser, c.DBPass, c.DBHost, c.DBPort, c.DBName)
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// splitList memecah "a, b,c" menjadi ["a","b","c"] dan membuang yang kosong.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func getInt(key string, fallback int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil && v > 0 {
		return v
	}
	return fallback
}
