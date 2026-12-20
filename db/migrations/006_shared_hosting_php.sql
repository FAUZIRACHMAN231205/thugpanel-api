-- Runtime PHP-FPM yang dipilih untuk setiap akun shared hosting.
-- Perubahan versi hanya tersimpan setelah agent berhasil mengalihkan pool/vhost.
ALTER TABLE services
    ADD COLUMN php_version ENUM('8.2', '8.3', '8.4', '8.5') NOT NULL DEFAULT '8.2'
        AFTER home_directory,
    ADD COLUMN php_runtime_status ENUM('not_configured', 'active', 'failed') NOT NULL DEFAULT 'not_configured'
        AFTER php_version;

ALTER TABLE provisioning_logs
    MODIFY COLUMN action ENUM(
        'create_vps', 'start_vps', 'stop_vps', 'restart_vps',
        'create_hosting', 'add_vhost', 'remove_vhost', 'set_php_version',
        'suspend', 'unsuspend', 'terminate', 'retry_provisioning'
    ) NOT NULL;
