package repository

import (
	"context"

	"github.com/jmoiron/sqlx"
)

// ProductRow adalah satu baris hasil query katalog produk, sudah termasuk
// hitungan slot dari server tempat produk itu berjalan.
type ProductRow struct {
	ID                  uint    `db:"id"`
	ServerID            uint    `db:"server_id"`
	Type                string  `db:"type"`
	Name                string  `db:"name"`
	CPUCores            uint8   `db:"cpu_cores"`
	RAMMB               uint    `db:"ram_mb"`
	DiskGB              uint    `db:"disk_gb"`
	BandwidthGB         uint    `db:"bandwidth_gb"`
	MaxDatabases        uint8   `db:"max_databases"`
	MaxDomains          uint8   `db:"max_domains"`
	ShellAccess         bool    `db:"shell_access"`
	PriceMonthly        float64 `db:"price_monthly"`
	MaxSlots            int     `db:"max_slots"`
	UsedSlots           int     `db:"used_slots"`
	VPSRAMReserveMB     int     `db:"vps_ram_reserve_mb"`
	VPSStorageReserveGB int     `db:"vps_storage_reserve_gb"`
}

type ProductRepository struct {
	DB *sqlx.DB
}

// listActiveProducts:
//   - hanya produk aktif di server aktif;
//   - max_slots diambil dari servers sesuai tipe (max_vps_slots / max_hosting_slots);
//   - used_slots = jumlah services di server itu dengan tipe yang sama dan
//     status selain 'terminated'. Status 'pending' ikut dihitung supaya slot
//     tidak terjual dua kali selama menunggu pembayaran.
//
// Catatan: pilihan image/paket VPS pada server yang sama memakai kuota
// max_vps_slots yang sama; batas saat ini satu instance VPS on-demand per server.
const listActiveProducts = `
SELECT
    p.id, p.server_id, p.type, p.name,
    p.cpu_cores, p.ram_mb, p.disk_gb, p.bandwidth_gb,
    p.max_databases, p.max_domains, p.shell_access, p.price_monthly,
    CASE p.type WHEN 'vps' THEN s.max_vps_slots ELSE s.max_hosting_slots END AS max_slots,
    s.vps_ram_reserve_mb, s.vps_storage_reserve_gb,
    COALESCE(u.used, 0) AS used_slots
FROM products p
JOIN servers s ON s.id = p.server_id AND s.is_active = TRUE
LEFT JOIN (
    SELECT server_id, service_type, COUNT(*) AS used
    FROM services
    WHERE status <> 'terminated'
    GROUP BY server_id, service_type
) u ON u.server_id = p.server_id AND u.service_type = p.type
WHERE p.is_active = TRUE
ORDER BY p.id`

func (r *ProductRepository) ListActive(ctx context.Context) ([]ProductRow, error) {
	rows := []ProductRow{}
	if err := r.DB.SelectContext(ctx, &rows, listActiveProducts); err != nil {
		return nil, err
	}
	return rows, nil
}
