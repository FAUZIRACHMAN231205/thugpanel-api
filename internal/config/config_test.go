package config

import (
	"testing"
)

func TestParseIPRange(t *testing.T) {
	ips, err := ParseIPRange("10.10.10.101-10.10.10.103")
	if err != nil || len(ips) != 3 || ips[0] != "10.10.10.101" || ips[2] != "10.10.10.103" {
		t.Fatalf("got %v, %v", ips, err)
	}
	for _, bad := range []string{"", "10.10.10.1", "8.8.8.1-8.8.8.5", "10.10.10.9-10.10.10.1", "10.10.10.1-10.10.11.5", "10.10.10.0-10.10.10.5"} {
		if _, err := ParseIPRange(bad); err == nil {
			t.Errorf("%q seharusnya ditolak", bad)
		}
	}
}

func TestParsePortRange(t *testing.T) {
	if lo, hi, err := ParsePortRange("2201-2299"); err != nil || lo != 2201 || hi != 2299 {
		t.Fatalf("got %d %d %v", lo, hi, err)
	}
	for _, bad := range []string{"22-80", "3000-2000", "abc", "2201"} {
		if _, _, err := ParsePortRange(bad); err == nil {
			t.Errorf("%q seharusnya ditolak", bad)
		}
	}
}

func TestSecureCookieRequiresExplicitAllowedOrigins(t *testing.T) {
	for key, value := range map[string]string{
		"DB_USER": "app", "JWT_SECRET": "01234567890123456789012345678901",
		"APP_ENCRYPTION_KEY": "abcdefghijklmnopqrstuvwxyz123456",
	} {
		t.Setenv(key, value)
	}
	t.Setenv("COOKIE_SECURE", "true")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://billing.example.test,https://panel.example.test")
	if _, err := Load(); err != nil {
		t.Fatalf("secure HTTPS origins should be accepted: %v", err)
	}

	for _, origins := range []string{"", "*", "http://panel.example.test", "https://panel.example.test,*"} {
		t.Setenv("CORS_ALLOWED_ORIGINS", origins)
		if _, err := Load(); err == nil {
			t.Errorf("secure cookies should reject CORS origins %q", origins)
		}
	}
}

func TestAppHostDefaultsToLoopback(t *testing.T) {
	for key, value := range map[string]string{
		"DB_USER": "app", "JWT_SECRET": "01234567890123456789012345678901",
		"APP_ENCRYPTION_KEY": "abcdefghijklmnopqrstuvwxyz123456", "APP_HOST": "",
	} {
		t.Setenv(key, value)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AppHost != "127.0.0.1" {
		t.Fatalf("default API bind host = %q, want loopback", cfg.AppHost)
	}
}

func TestProductionPaymentRequiresSecureCookiesAndHTTPAgent(t *testing.T) {
	for key, value := range map[string]string{
		"DB_USER": "app", "JWT_SECRET": "01234567890123456789012345678901",
		"APP_ENCRYPTION_KEY":     "abcdefghijklmnopqrstuvwxyz123456",
		"MIDTRANS_IS_PRODUCTION": "true",
		"MIDTRANS_SERVER_KEY":    "server-key",
		"MIDTRANS_SIGNATURE_KEY": "signature-key",
		"COOKIE_SECURE":          "false",
		"CORS_ALLOWED_ORIGINS":   "https://billing.example.test,https://panel.example.test",
		"AGENT_MODE":             "mock",
	} {
		t.Setenv(key, value)
	}
	if _, err := Load(); err == nil {
		t.Fatal("production payments must reject insecure cookies and mock agent")
	}
	t.Setenv("COOKIE_SECURE", "true")
	if _, err := Load(); err == nil {
		t.Fatal("production payments must reject mock agent")
	}
	t.Setenv("AGENT_MODE", "http")
	if _, err := Load(); err != nil {
		t.Fatalf("secure production configuration should be accepted: %v", err)
	}
}
