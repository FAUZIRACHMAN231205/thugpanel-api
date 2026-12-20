-- Tambahkan status antara untuk terminasi manual maupun otomatis.
-- Status ini tetap memakai slot sampai cleanup agent berhasil.
ALTER TABLE services
    MODIFY COLUMN status ENUM('pending', 'provisioning', 'active', 'suspended', 'terminating', 'terminated')
    NOT NULL DEFAULT 'pending';
