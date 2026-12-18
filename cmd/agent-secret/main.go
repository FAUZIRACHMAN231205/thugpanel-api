// cmd/agent-secret: membuat secret HMAC baru untuk agent sebuah server,
// menyimpannya TERENKRIPSI (APP_ENCRYPTION_KEY) di servers.agent_secret_encrypted,
// lalu mencetak nilai aslinya SEKALI untuk diisi ke AGENT_SECRET di server host.
//
//	go run ./cmd/agent-secret -server 1 [-endpoint http://10.0.0.5:8081]
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/url"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/auth"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/config"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/database"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/secretbox"
)

func main() {
	serverID := flag.Uint("server", 1, "id server di tabel servers")
	endpoint := flag.String("endpoint", "", "opsional: ganti agent_endpoint, mis. http://10.0.0.5:8081")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	box, err := secretbox.New(cfg.EncryptionKey)
	if err != nil {
		log.Fatalf("APP_ENCRYPTION_KEY: %v", err)
	}
	if *endpoint != "" {
		u, err := url.Parse(*endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			log.Fatal("-endpoint harus URL http(s)://host:port")
		}
	}
	db, err := database.Connect(cfg.DSN())
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer db.Close()

	secret, err := auth.RandomToken()
	if err != nil {
		log.Fatal(err)
	}
	enc, err := box.Encrypt(secret)
	if err != nil {
		log.Fatal(err)
	}
	q := `UPDATE servers SET agent_secret_encrypted = ? WHERE id = ?`
	args := []any{enc, *serverID}
	if *endpoint != "" {
		q = `UPDATE servers SET agent_secret_encrypted = ?, agent_endpoint = ? WHERE id = ?`
		args = []any{enc, *endpoint, *serverID}
	}
	res, err := db.ExecContext(context.Background(), q, args...)
	if err != nil {
		log.Fatalf("update servers: %v", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		log.Fatalf("server id %d tidak ditemukan", *serverID)
	}
	fmt.Printf("Secret agent server %d diperbarui.\n\nIsi di server host (mis. /etc/thugpanel-agent.env):\n\n  AGENT_SECRET=%s\n\n"+
		"Lalu: systemctl restart thugpanel-agent\nNilai ini tidak ditampilkan lagi.\n", *serverID, secret)
}
