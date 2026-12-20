-- Aksi audit untuk permintaan retry provisioning manual oleh admin.
-- Jalankan satu kali setelah migrasi 002_vhost_actions.sql (jika DB lama).
-- Log kegagalan lama dipertahankan; worker menghitung ulang batas percobaan
-- sejak baris retry_provisioning terakhir.

ALTER TABLE provisioning_logs
    MODIFY COLUMN action ENUM(
        'create_vps', 'start_vps', 'stop_vps', 'restart_vps',
        'create_hosting', 'add_vhost', 'remove_vhost',
        'suspend', 'unsuspend', 'terminate', 'retry_provisioning'
    ) NOT NULL;
