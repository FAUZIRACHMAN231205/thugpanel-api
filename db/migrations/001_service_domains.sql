-- Upgrade database lama untuk domain kustom shared hosting.
-- Jalankan hanya jika tabel service_domains belum ada.
-- Pilih database aplikasi sebelum mengimpor migrasi ini.

CREATE TABLE service_domains (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    service_id BIGINT UNSIGNED NOT NULL,
    domain VARCHAR(253) NOT NULL UNIQUE,
    verification_token_hash CHAR(64) NULL,
    verification_expires_at DATETIME NULL,
    status ENUM('pending_verification', 'verified', 'active', 'deleting') NOT NULL DEFAULT 'pending_verification',
    verified_at TIMESTAMP NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    FOREIGN KEY (service_id) REFERENCES services(id) ON DELETE CASCADE,
    INDEX idx_service_domain_status (service_id, status)
) ENGINE=InnoDB;
