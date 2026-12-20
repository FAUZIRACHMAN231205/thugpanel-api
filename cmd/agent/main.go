// cmd/agent: daemon di server host (Rocky Linux + Incus). Dijalankan sebagai
// root lewat systemd (lihat deploy/thugpanel-agent.service).
//
// Konfigurasi (environment / file .env di folder kerja):
//
//	AGENT_SECRET       wajib, sama dengan hasil `go run ./cmd/agent-secret` di sisi API
//	AGENT_LISTEN       default 127.0.0.1:8081
//	AGENT_DRY_RUN      true = hanya log perintah (uji coba tanpa Incus)
//	AGENT_VPS_SUBNET   default 10.10.10.0/24 (IP VPS wajib di sini)
//	AGENT_SSH_PORTS    default 2201-2299
//	AGENT_NGINX_CONF_DIR default /etc/nginx/conf.d
//	INCUS_STORAGE_POOL  nama storage pool Incus yang dipakai dan diukur untuk VPS
//	AGENT_SELINUX      true = chcon public_html (Rocky Linux dengan SELinux enforcing)
package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joho/godotenv"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agentd"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/config"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	_ = godotenv.Load()

	secret := os.Getenv("AGENT_SECRET")
	if len(secret) < 32 {
		log.Fatal("AGENT_SECRET wajib diisi, minimal 32 karakter (buat dengan go run ./cmd/agent-secret di sisi API)")
	}
	_, subnet, err := net.ParseCIDR(env("AGENT_VPS_SUBNET", "10.10.10.0/24"))
	if err != nil {
		log.Fatalf("AGENT_VPS_SUBNET: %v", err)
	}
	minPort, maxPort, err := config.ParsePortRange(env("AGENT_SSH_PORTS", "2201-2299"))
	if err != nil {
		log.Fatalf("AGENT_SSH_PORTS: %v", err)
	}

	dry := env("AGENT_DRY_RUN", "false") == "true"
	ex := &agentd.Executor{
		Run:          agentd.ExecRunner{},
		Incus:        env("AGENT_INCUS_BIN", "incus"),
		StoragePool:  os.Getenv("INCUS_STORAGE_POOL"),
		NginxConfDir: env("AGENT_NGINX_CONF_DIR", "/etc/nginx/conf.d"),
		VPSSubnet:    subnet,
		SSHPortMin:   minPort,
		SSHPortMax:   maxPort,
		SELinux:      env("AGENT_SELINUX", "false") == "true",
		DryRun:       dry,
	}
	if dry {
		ex.Run = agentd.DryRunner{}
		log.Println("MODE DRY-RUN: perintah hanya dicatat, tidak dijalankan")
	}

	addr := env("AGENT_LISTEN", "127.0.0.1:8081")
	if host, _, _ := net.SplitHostPort(addr); host == "" || host == "0.0.0.0" || host == "::" {
		log.Println("PERINGATAN: agent mendengarkan di semua interface. Batasi dengan firewall " +
			"supaya hanya IP server API yang bisa mengakses port ini.")
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           (&agentd.Server{Verifier: &agent.Verifier{Secret: []byte(secret)}, Exec: ex}).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      16 * time.Minute, // create_vps bisa beberapa menit
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		log.Printf("thugpanel-agent jalan di %s", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	log.Println("mematikan agent (menunggu aksi yang sedang berjalan)...")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	_ = srv.Shutdown(ctx)
}
