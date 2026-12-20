-- Semua produk VPS pada server berbagi satu slot. Kapasitas live dibaca dari
-- agent dan dibandingkan dengan cadangan RAM/disk yang dikonfigurasi per host.
ALTER TABLE servers
    ADD COLUMN vps_ram_reserve_mb INT UNSIGNED NOT NULL DEFAULT 2048
        AFTER max_hosting_slots,
    ADD COLUMN vps_storage_reserve_gb INT UNSIGNED NOT NULL DEFAULT 50
        AFTER vps_ram_reserve_mb,
    MODIFY COLUMN max_vps_slots TINYINT UNSIGNED NOT NULL DEFAULT 1;

UPDATE servers SET max_vps_slots = 1;
