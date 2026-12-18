-- Tambahkan aksi audit untuk pemasangan/penghapusan vhost domain kustom.
-- Jalankan satu kali setelah migrasi service_domains (jika database lama).
-- Pilih database aplikasi sebelum menjalankan migrasi ini.

ALTER TABLE provisioning_logs
    MODIFY COLUMN action ENUM(
        'create_vps', 'start_vps', 'stop_vps', 'restart_vps',
        'create_hosting', 'add_vhost', 'remove_vhost',
        'suspend', 'unsuspend', 'terminate'
    ) NOT NULL;
