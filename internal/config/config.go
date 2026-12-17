// Package config membaca konfigurasi aplikasi dari environment (.env).
package config

import (
	"fmt"
	"os"
	"strings"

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
