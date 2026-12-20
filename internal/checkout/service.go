package checkout

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jmoiron/sqlx"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/auth"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/capacity"
)

// Error bisnis yang diterjemahkan handler menjadi kode HTTP.
var (
	ErrProductNotFound      = errors.New("produk tidak ditemukan atau tidak aktif")
	ErrOutOfStock           = errors.New("slot paket ini sudah habis")
	ErrCapacityUnavailable  = errors.New("kapasitas VPS tidak dapat dipastikan saat ini")
	ErrCapacityInsufficient = errors.New("kapasitas host tidak cukup untuk paket VPS dan cadangan host")
	ErrEmailTaken           = errors.New("email sudah terdaftar")
	ErrDomainTaken          = errors.New("nama proyek sudah dipakai")
)

type Service struct {
	DB         *sqlx.DB
	BaseDomain string        // mis. "thugpanel.test" -> toko-budi.thugpanel.test
	InvoiceTTL time.Duration // batas waktu bayar invoice pertama
	Agents     agent.Provider
}

// Result dikirim kembali ke FE-Billing.
type Result struct {
	UserID        uint64    `json:"user_id"`
	ServiceID     uint64    `json:"service_id"`
	ServiceType   string    `json:"service_type"`
	Domain        string    `json:"domain"`
	InvoiceNumber string    `json:"invoice_number"`
	TotalAmount   float64   `json:"total_amount"`
	Status        string    `json:"status"` // "unpaid"
	DueDate       time.Time `json:"due_date"`
}

type productRow struct {
	ID       uint   `db:"id"`
	ServerID uint   `db:"server_id"`
	Type     string `db:"type"`
	Price    string `db:"price_monthly"` // DECIMAL dibaca sebagai string supaya tidak ada pembulatan float
	RAMMB    uint64 `db:"ram_mb"`
	DiskGB   uint64 `db:"disk_gb"`
}

type serverSlots struct {
	MaxVPS              int `db:"max_vps_slots"`
	MaxHosting          int `db:"max_hosting_slots"`
	VPSRAMReserveMB     int `db:"vps_ram_reserve_mb"`
	VPSStorageReserveGB int `db:"vps_storage_reserve_gb"`
}

type capacityProduct struct {
	ServerID      uint   `db:"server_id"`
	Type          string `db:"type"`
	RAMMB         uint64 `db:"ram_mb"`
	DiskGB        uint64 `db:"disk_gb"`
	ReserveRAMMB  uint64 `db:"vps_ram_reserve_mb"`
	ReserveDiskGB uint64 `db:"vps_storage_reserve_gb"`
}

// Checkout membuat users + services(pending) + invoices(unpaid) dalam SATU
// transaksi database. Kalau satu langkah gagal, semuanya dibatalkan
// (rollback), jadi tidak ada user tanpa layanan atau layanan tanpa invoice.
func (s *Service) Checkout(ctx context.Context, req Request, subdomain string) (*Result, error) {
	// Baca kapasitas langsung dari agent sebelum membuat pesanan VPS. Nilai ini
	// hanya preflight; provisioning akan memeriksa ulang setelah pembayaran.
	var snapshot *agent.CapacitySnapshot
	var preflight capacityProduct
	err := s.DB.GetContext(ctx, &preflight, `
		SELECT p.server_id, p.type, p.ram_mb, p.disk_gb,
		       sv.vps_ram_reserve_mb, sv.vps_storage_reserve_gb
		FROM products p JOIN servers sv ON sv.id = p.server_id
		WHERE p.id = ? AND p.is_active = TRUE AND sv.is_active = TRUE`, req.ProductID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrProductNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("preflight produk: %w", err)
	}
	if preflight.Type == "vps" {
		snapshot, err = s.readCapacity(ctx, preflight.ServerID)
		if err != nil {
			return nil, err
		}
		if ok, reason := capacity.Supports(snapshot, time.Now(), preflight.RAMMB, preflight.DiskGB, preflight.ReserveRAMMB, preflight.ReserveDiskGB); !ok {
			if reason == capacity.ReasonUnknown {
				return nil, ErrCapacityUnavailable
			}
			return nil, ErrCapacityInsufficient
		}
	}
	// bcrypt sengaja dijalankan SEBELUM transaksi: butuh ~0,3 detik, dan
	// kita tidak mau mengunci baris server selama itu.
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		return nil, fmt.Errorf("hash password: %w", err)
	}
	domain := subdomain + "." + s.BaseDomain

	tx, err := s.DB.BeginTxx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() // tidak berpengaruh jika sudah Commit

	// 1. Produk harus aktif.
	var p productRow
	err = tx.GetContext(ctx, &p,
		`SELECT id, server_id, type, price_monthly, ram_mb, disk_gb FROM products WHERE id = ? AND is_active = TRUE`, req.ProductID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrProductNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("baca produk: %w", err)
	}

	// 2. KUNCI baris server (FOR UPDATE). Checkout lain untuk server yang
	//    sama akan menunggu di sini sampai transaksi ini selesai, sehingga
	//    dua orang tidak bisa sama-sama mendapat slot terakhir.
	var srv serverSlots
	err = tx.GetContext(ctx, &srv,
		`SELECT max_vps_slots, max_hosting_slots, vps_ram_reserve_mb, vps_storage_reserve_gb FROM servers WHERE id = ? AND is_active = TRUE FOR UPDATE`, p.ServerID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrProductNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("kunci server: %w", err)
	}
	if p.Type == "vps" {
		if snapshot == nil || preflight.ServerID != p.ServerID {
			return nil, ErrCapacityUnavailable
		}
		if ok, reason := capacity.Supports(snapshot, time.Now(), p.RAMMB, p.DiskGB, uint64(srv.VPSRAMReserveMB), uint64(srv.VPSStorageReserveGB)); !ok {
			if reason == capacity.ReasonUnknown {
				return nil, ErrCapacityUnavailable
			}
			return nil, ErrCapacityInsufficient
		}
	}

	// 3. Baca baris layanan dengan current/locking read. Transaksi ini bisa
	//    sudah membuat snapshot REPEATABLE READ sebelum menunggu kunci server;
	//    COUNT(*) biasa lalu melihat snapshot lama dan dua checkout bisa lolos.
	//    FOR UPDATE melihat commit terbaru setelah kunci server didapat.
	var occupied []uint64
	if err := tx.SelectContext(ctx, &occupied,
		`SELECT id FROM services WHERE server_id = ? AND service_type = ? AND status <> 'terminated' FOR UPDATE`,
		p.ServerID, p.Type); err != nil {
		return nil, fmt.Errorf("hitung slot: %w", err)
	}
	used := len(occupied)
	max := srv.MaxHosting
	if p.Type == "vps" {
		max = srv.MaxVPS
	}
	if used >= max {
		return nil, ErrOutOfStock
	}

	// 4. Buat user (role client).
	var phone any
	if req.Phone != "" {
		phone = req.Phone
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO users (name, email, password_hash, phone, role, status) VALUES (?, ?, ?, ?, 'client', 'active')`,
		req.Name, req.Email, hash, phone)
	if err != nil {
		return nil, mapDuplicate(err)
	}
	userID, _ := res.LastInsertId()

	// 5. Buat service (pending). system_username wajib unik & NOT NULL,
	//    padahal nilainya (u1001) bergantung pada id. Jadi isi sementara
	//    dengan nilai acak unik, lalu langsung di-update di transaksi yang sama.
	tmp, err := auth.RandomToken()
	if err != nil {
		return nil, err
	}
	res, err = tx.ExecContext(ctx,
		`INSERT INTO services (user_id, product_id, server_id, service_type, domain, system_username, status)
		 VALUES (?, ?, ?, ?, ?, ?, 'pending')`,
		userID, p.ID, p.ServerID, p.Type, domain, "tmp"+tmp[:20])
	if err != nil {
		return nil, mapDuplicate(err)
	}
	serviceID, _ := res.LastInsertId()

	username := fmt.Sprintf("u%d", 1000+serviceID) // id 1 -> u1001
	var home any
	if p.Type == "shared_hosting" {
		home = "/home/" + username
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE services SET system_username = ?, home_directory = ? WHERE id = ?`,
		username, home, serviceID); err != nil {
		return nil, mapDuplicate(err)
	}

	// 6. Buat invoice (unpaid). Pola nomor sama: sementara, lalu INV-YYYYMM-XXXX.
	res, err = tx.ExecContext(ctx,
		`INSERT INTO invoices (user_id, service_id, invoice_number, subtotal, tax, total_amount, status, due_date)
		 VALUES (?, ?, ?, ?, 0, ?, 'unpaid', NOW() + INTERVAL ? SECOND)`,
		userID, serviceID, "TMP-"+tmp[20:40], p.Price, p.Price, int64(s.InvoiceTTL.Seconds()))
	if err != nil {
		return nil, fmt.Errorf("buat invoice: %w", err)
	}
	invoiceID, _ := res.LastInsertId()
	if _, err := tx.ExecContext(ctx,
		`UPDATE invoices SET invoice_number = CONCAT('INV-', DATE_FORMAT(created_at, '%Y%m'), '-', LPAD(id, 4, '0')) WHERE id = ?`,
		invoiceID); err != nil {
		return nil, fmt.Errorf("nomor invoice: %w", err)
	}

	out := Result{UserID: uint64(userID), ServiceID: uint64(serviceID), ServiceType: p.Type, Domain: domain, Status: "unpaid"}
	if err := tx.QueryRowxContext(ctx,
		`SELECT invoice_number, total_amount, due_date FROM invoices WHERE id = ?`, invoiceID).
		Scan(&out.InvoiceNumber, &out.TotalAmount, &out.DueDate); err != nil {
		return nil, fmt.Errorf("baca invoice: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return &out, nil
}

func (s *Service) readCapacity(ctx context.Context, serverID uint) (*agent.CapacitySnapshot, error) {
	if s.Agents == nil {
		return nil, ErrCapacityUnavailable
	}
	checkCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cl, err := s.Agents.ForServer(checkCtx, serverID)
	if err != nil {
		return nil, ErrCapacityUnavailable
	}
	result, err := cl.Exec(checkCtx, agent.Request{Action: agent.ActionReadCapacity})
	if err != nil || result.Capacity == nil {
		return nil, ErrCapacityUnavailable
	}
	return result.Capacity, nil
}

// mapDuplicate menerjemahkan error MySQL 1062 (duplicate key) menjadi error
// yang bisa dimengerti user. Cek ini tetap perlu walau sudah dicek di awal,
// karena dua request bisa datang hampir bersamaan.
func mapDuplicate(err error) error {
	var me *mysql.MySQLError
	if errors.As(err, &me) && me.Number == 1062 {
		switch {
		case strings.Contains(me.Message, "email"):
			return ErrEmailTaken
		case strings.Contains(me.Message, "domain"):
			return ErrDomainTaken
		}
	}
	return err
}
