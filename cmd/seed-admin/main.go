// cmd/seed-admin: membuat akun admin pertama.
//
//	go run ./cmd/seed-admin -email admin@thugpanel.test -name "Admin"
//
// Password diketik saat diminta (tidak tampil di layar, dan tidak
// tersimpan di riwayat terminal seperti kalau ditulis sebagai argumen).
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/auth"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/config"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/database"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/repository"
)

func main() {
	email := flag.String("email", "", "email admin (wajib)")
	name := flag.String("name", "Administrator", "nama admin")
	flag.Parse()

	e := strings.ToLower(strings.TrimSpace(*email))
	if e == "" || !strings.Contains(e, "@") {
		log.Fatal("pakai: go run ./cmd/seed-admin -email admin@contoh.test [-name \"Nama\"]")
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	db, err := database.Connect(cfg.DSN())
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer db.Close()

	users := &repository.UserRepository{DB: db}
	ctx := context.Background()
	if _, err := users.FindByEmail(ctx, e); err == nil {
		log.Fatalf("email %s sudah terdaftar, tidak ada yang diubah", e)
	}

	pw := readPassword("Password admin (min. 8 karakter): ")
	if len(pw) < 8 {
		log.Fatal("password minimal 8 karakter")
	}
	if readPassword("Ulangi password: ") != pw {
		log.Fatal("password tidak sama")
	}

	hash, err := auth.HashPassword(pw)
	if err != nil {
		log.Fatalf("hash: %v", err)
	}
	id, err := users.CreateAdmin(ctx, strings.TrimSpace(*name), e, hash)
	if err != nil {
		log.Fatalf("simpan admin: %v", err)
	}
	fmt.Printf("Admin dibuat: id=%d email=%s\n", id, e)
}

// readPassword membaca password tanpa menampilkannya. Jika input bukan
// terminal (mis. di-pipe saat tes otomatis), dibaca sebagai baris biasa.
func readPassword(prompt string) string {
	fmt.Print(prompt)
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		b, err := term.ReadPassword(fd)
		fmt.Println()
		if err != nil {
			log.Fatalf("baca password: %v", err)
		}
		return string(b)
	}
	line, _ := stdin.ReadString('\n')
	return strings.TrimRight(line, "\r\n")
}

var stdin = bufio.NewReader(os.Stdin)
