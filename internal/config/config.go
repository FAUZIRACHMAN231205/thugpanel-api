// Package config membaca konfigurasi aplikasi dari environment (.env).
package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	AppHost              string
	AppPort              string
	AllowLocalRoleSwitch bool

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

	// Enkripsi data rahasia yang perlu dibaca ulang (secret agent, password root VPS)
	EncryptionKey string

	// Agent & provisioning
	AgentMode         string   // "mock" (default, pengembangan) atau "http" (agent sungguhan)
	VPSIPPool         []string // IP internal yang boleh dibagikan ke VPS
	SSHPortMin        int      // rentang port forward SSH VPS
	SSHPortMax        int
	ProvisionInterval time.Duration // jeda worker memeriksa layanan berstatus provisioning

	// Siklus layanan (tahap 8)
	BillingInterval    time.Duration
	RenewDaysBefore    int // invoice perpanjangan dibuat sekian hari sebelum jatuh tempo
	SuspendAfterDays   int // suspend sekian hari setelah jatuh tempo jika belum dibayar
	TerminateAfterDays int // terminate sekian hari setelah suspend
}

// Load membaca file .env (jika ada) lalu mengisi Config dari environment.
// Variabel environment yang sudah di-set di sistem tidak ditimpa oleh .env.
func Load() (*Config, error) {
	_ = godotenv.Load() // .env opsional; di server bisa pakai env sistem

	cfg := &Config{
		AppHost:              getEnv("APP_HOST", "127.0.0.1"),
		AppPort:              getEnv("APP_PORT", "8080"),
		AllowLocalRoleSwitch: getEnv("ALLOW_LOCAL_ROLE_SWITCH", "false") == "true",
		DBHost:               getEnv("DB_HOST", "127.0.0.1"),
		DBPort:               getEnv("DB_PORT", "3306"),
		DBUser:               os.Getenv("DB_USER"),
		DBPass:               os.Getenv("DB_PASSWORD"),
		DBName:               getEnv("DB_NAME", "thugpanel_db"),

		CORSOrigins: splitList(getEnv("CORS_ALLOWED_ORIGINS", "http://localhost:3000,http://localhost:3001")),
	}
	if cfg.AllowLocalRoleSwitch {
		ip := net.ParseIP(cfg.AppHost)
		if ip == nil || !ip.IsLoopback() {
			return nil, errors.New("ALLOW_LOCAL_ROLE_SWITCH hanya boleh dipakai jika APP_HOST adalah alamat loopback (127.0.0.1 atau ::1)")
		}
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
	if cfg.CookieSecure {
		if len(cfg.CORSOrigins) == 0 {
			return nil, fmt.Errorf("CORS_ALLOWED_ORIGINS wajib memuat origin frontend saat COOKIE_SECURE=true")
		}
		for _, origin := range cfg.CORSOrigins {
			if origin == "*" || !strings.HasPrefix(origin, "https://") {
				return nil, fmt.Errorf("COOKIE_SECURE=true mengharuskan setiap CORS_ALLOWED_ORIGINS memakai HTTPS dan tanpa wildcard")
			}
		}
	}
	cfg.BaseDomain = strings.ToLower(getEnv("BASE_DOMAIN", "thugpanel.test"))
	cfg.InvoiceTTL = time.Duration(getInt("INVOICE_DUE_HOURS", 24)) * time.Hour
	cfg.MidtransServerKey = os.Getenv("MIDTRANS_SERVER_KEY")
	cfg.MidtransSigningKey = os.Getenv("MIDTRANS_SIGNATURE_KEY")
	cfg.MidtransProduction = getEnv("MIDTRANS_IS_PRODUCTION", "false") == "true"
	cfg.MidtransSnapURL = os.Getenv("MIDTRANS_SNAP_URL")
	cfg.MidtransAPIURL = os.Getenv("MIDTRANS_API_URL")
	cfg.HostingDBDSN = os.Getenv("HOSTING_DB_DSN")
	cfg.HostingDBHost = getEnv("HOSTING_DB_HOST", "localhost")

	cfg.EncryptionKey = os.Getenv("APP_ENCRYPTION_KEY")
	if len(cfg.EncryptionKey) < 32 {
		return nil, fmt.Errorf("APP_ENCRYPTION_KEY wajib diisi di .env, minimal 32 karakter acak (beda dari JWT_SECRET)")
	}
	cfg.AgentMode = getEnv("AGENT_MODE", "mock")
	if cfg.AgentMode != "mock" && cfg.AgentMode != "http" {
		return nil, fmt.Errorf("AGENT_MODE harus mock atau http")
	}
	if cfg.MidtransProduction {
		if !cfg.CookieSecure {
			return nil, fmt.Errorf("COOKIE_SECURE=true wajib saat MIDTRANS_IS_PRODUCTION=true")
		}
		if cfg.AgentMode != "http" {
			return nil, fmt.Errorf("AGENT_MODE=http wajib saat MIDTRANS_IS_PRODUCTION=true; mode mock tidak membuat layanan")
		}
		if cfg.MidtransServerKey == "" || cfg.MidtransSigningKey == "" {
			return nil, fmt.Errorf("MIDTRANS_SERVER_KEY dan MIDTRANS_SIGNATURE_KEY wajib saat MIDTRANS_IS_PRODUCTION=true")
		}
	}
	pool, err := ParseIPRange(getEnv("VPS_IP_POOL", "10.10.10.101-10.10.10.150"))
	if err != nil {
		return nil, fmt.Errorf("VPS_IP_POOL: %w", err)
	}
	cfg.VPSIPPool = pool
	cfg.SSHPortMin, cfg.SSHPortMax, err = ParsePortRange(getEnv("VPS_SSH_PORTS", "2201-2299"))
	if err != nil {
		return nil, fmt.Errorf("VPS_SSH_PORTS: %w", err)
	}
	cfg.ProvisionInterval = time.Duration(getInt("PROVISION_INTERVAL_SECONDS", 15)) * time.Second

	// Periksa siklus layanan lebih sering agar permintaan terminasi manual segera diproses.
	cfg.BillingInterval = time.Duration(getInt("BILLING_INTERVAL_SECONDS", 15)) * time.Second
	cfg.RenewDaysBefore = getInt("RENEW_DAYS_BEFORE", 7)
	cfg.SuspendAfterDays = getInt("SUSPEND_AFTER_DAYS", 3)
	cfg.TerminateAfterDays = getInt("TERMINATE_AFTER_DAYS", 14)
	if cfg.RenewDaysBefore < 1 || cfg.SuspendAfterDays < 1 || cfg.TerminateAfterDays < 1 || cfg.BillingInterval < time.Second {
		return nil, fmt.Errorf("RENEW_DAYS_BEFORE, SUSPEND_AFTER_DAYS, TERMINATE_AFTER_DAYS, BILLING_INTERVAL_SECONDS harus >= 1")
	}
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

// ParseIPRange: "10.10.10.101-10.10.10.150" -> daftar IP (maks. 1024, IPv4, satu /24).
func ParseIPRange(s string) ([]string, error) {
	a, b, ok := strings.Cut(s, "-")
	lo, hi := net.ParseIP(strings.TrimSpace(a)).To4(), net.ParseIP(strings.TrimSpace(b)).To4()
	if !ok || lo == nil || hi == nil || !lo.IsPrivate() {
		return nil, errors.New("format harus IP_AWAL-IP_AKHIR (IPv4 privat), mis. 10.10.10.101-10.10.10.150")
	}
	if lo[0] != hi[0] || lo[1] != hi[1] || lo[2] != hi[2] || lo[3] > hi[3] || lo[3] == 0 || hi[3] == 255 {
		return nil, errors.New("rentang harus dalam satu /24 dan tidak memakai .0 / .255")
	}
	var out []string
	for i := int(lo[3]); i <= int(hi[3]); i++ {
		out = append(out, fmt.Sprintf("%d.%d.%d.%d", lo[0], lo[1], lo[2], i))
	}
	return out, nil
}

// ParsePortRange: "2201-2299" -> 2201, 2299.
func ParsePortRange(s string) (int, int, error) {
	a, b, ok := strings.Cut(s, "-")
	lo, err1 := strconv.Atoi(strings.TrimSpace(a))
	hi, err2 := strconv.Atoi(strings.TrimSpace(b))
	if !ok || err1 != nil || err2 != nil || lo < 1024 || hi > 65535 || lo > hi {
		return 0, 0, errors.New("format harus MIN-MAX, mis. 2201-2299")
	}
	return lo, hi, nil
}
