-- Sumber: skema dari teman kelompok (server_db, 14 tabel). Jangan ubah tanpa diskusi.
CREATE DATABASE IF NOT EXISTS server_db
  CHARACTER SET utf8mb4
  COLLATE utf8mb4_unicode_ci;

USE server_db;

-- ============================================================================
-- KLASTER 1: MANAJEMEN PENGGUNA & AKSES
-- ============================================================================

-- 1. Tabel Users (Admin & Pelanggan)
CREATE TABLE users (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    name VARCHAR(100) NOT NULL,
    email VARCHAR(150) NOT NULL UNIQUE,
    password_hash VARCHAR(255) NOT NULL, -- Wajib Bcrypt / Argon2id
    phone VARCHAR(20) NULL,
    role ENUM('admin', 'client') NOT NULL DEFAULT 'client',
    status ENUM('active', 'suspended') NOT NULL DEFAULT 'active',
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
) ENGINE=InnoDB;

-- 2. Tabel User Sessions (Manajemen Refresh Token untuk Go + Next.js)
CREATE TABLE user_sessions (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    user_id BIGINT UNSIGNED NOT NULL,
    token_hash VARCHAR(255) NOT NULL UNIQUE,
    ip_address VARCHAR(45) NOT NULL,
    user_agent VARCHAR(255) NULL,
    expires_at TIMESTAMP NOT NULL,
    revoked_at TIMESTAMP NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    INDEX idx_user_expires (user_id, expires_at)
) ENGINE=InnoDB;

-- ============================================================================
-- KLASTER 2: INFRASTRUKTUR SERVER & KATALOG PRODUK (2 VPS + 1 SHARED HOSTING)
-- ============================================================================

-- 3. Tabel Servers (Node Host Utama Rocky Linux)
CREATE TABLE servers (
    id INT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    name VARCHAR(100) NOT NULL, -- Contoh: Host-Rocky-01
    ip_address VARCHAR(45) NOT NULL, -- IP Publik Statis Host
    os_type ENUM('rocky_linux', 'ubuntu') NOT NULL DEFAULT 'rocky_linux',
    web_server ENUM('nginx', 'apache', 'openlitespeed') NOT NULL DEFAULT 'nginx',
    agent_endpoint VARCHAR(255) NOT NULL, -- Alamat daemon/agent Go lokal atau internal
    agent_secret_encrypted TEXT NOT NULL, -- Token autentikasi agent terenkripsi AES-256
    max_vps_slots TINYINT UNSIGNED NOT NULL DEFAULT 2, -- Batas maksimal 2 VPS sesuai spesifikasi
    max_hosting_slots INT UNSIGNED NOT NULL DEFAULT 50,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
) ENGINE=InnoDB;

-- 4. Tabel Products (Katalog Paket: 2 Paket VPS & 1 Paket Shared Hosting)
CREATE TABLE products (
    id INT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    server_id INT UNSIGNED NOT NULL,
    type ENUM('vps', 'shared_hosting') NOT NULL,
    name VARCHAR(100) NOT NULL, -- Misal: 'VPS Basic', 'VPS Pro', 'Shared Hosting Starter'
    cpu_cores TINYINT UNSIGNED NOT NULL DEFAULT 1,
    ram_mb INT UNSIGNED NOT NULL DEFAULT 1024,
    disk_gb INT UNSIGNED NOT NULL DEFAULT 10,
    bandwidth_gb INT UNSIGNED NOT NULL DEFAULT 100,
    max_databases TINYINT UNSIGNED NOT NULL DEFAULT 1, -- Khusus Shared Hosting
    max_domains TINYINT UNSIGNED NOT NULL DEFAULT 1, -- Khusus Shared Hosting
    shell_access BOOLEAN NOT NULL DEFAULT TRUE, -- Izin akses Web Terminal di panel
    price_monthly DECIMAL(12, 2) NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    FOREIGN KEY (server_id) REFERENCES servers(id) ON DELETE RESTRICT
) ENGINE=InnoDB;

-- ============================================================================
-- KLASTER 3: LAYANAN AKTIF, INSTANCE VPS & SIKLUS PENAGIHAN
-- ============================================================================

-- 5. Tabel Services (Induk Layanan Aktif Pelanggan)
CREATE TABLE services (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    user_id BIGINT UNSIGNED NOT NULL,
    product_id INT UNSIGNED NOT NULL,
    server_id INT UNSIGNED NOT NULL,
    service_type ENUM('vps', 'shared_hosting') NOT NULL,
    domain VARCHAR(255) NOT NULL UNIQUE, -- Domain utama atau hostname VPS
    system_username VARCHAR(32) NOT NULL UNIQUE, -- User OS Linux (untuk Shared Hosting)
    home_directory VARCHAR(255) NULL, -- Contoh: /home/u1001_budi (untuk Shared Hosting)
    ssl_status ENUM('none', 'active', 'failed') NOT NULL DEFAULT 'none',
    status ENUM('pending', 'provisioning', 'active', 'suspended', 'terminated') NOT NULL DEFAULT 'pending',
    next_due_date DATE NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
    FOREIGN KEY (product_id) REFERENCES products(id) ON DELETE RESTRICT,
    FOREIGN KEY (server_id) REFERENCES servers(id) ON DELETE RESTRICT,
    INDEX idx_status_due (status, next_due_date)
) ENGINE=InnoDB;

-- 6. Tabel VPS Instances (Detail Spesifik untuk 2 Layanan VPS via Incus/LXC)
CREATE TABLE vps_instances (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    service_id BIGINT UNSIGNED NOT NULL UNIQUE,
    vm_name VARCHAR(64) NOT NULL UNIQUE, -- Nama instance/container di Incus/LXC (misal: sanpanel-vps-01)
    os_image VARCHAR(100) NOT NULL DEFAULT 'ubuntu-24.04', -- 'ubuntu-24.04' atau 'debian-12'
    internal_ip VARCHAR(45) NOT NULL UNIQUE, -- IP bridge internal Incus (misal: 10.10.10.101)
    ssh_port SMALLINT UNSIGNED NULL UNIQUE, -- Port forwarding SSH dari IP Statis (misal: 2201, 2202)
    root_password_encrypted TEXT NOT NULL, -- Password awal root VPS terenkripsi AES-256
    power_state ENUM('running', 'stopped', 'restarting') NOT NULL DEFAULT 'running',
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    FOREIGN KEY (service_id) REFERENCES services(id) ON DELETE CASCADE
) ENGINE=InnoDB;

-- 7. Tabel Service Databases (Manajemen DB Pelanggan pada Shared Hosting)
CREATE TABLE service_databases (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    service_id BIGINT UNSIGNED NOT NULL,
    db_name VARCHAR(64) NOT NULL UNIQUE, -- Contoh: u1001_webdb
    db_user VARCHAR(32) NOT NULL UNIQUE, -- Contoh: u1001_usr
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (service_id) REFERENCES services(id) ON DELETE CASCADE
) ENGINE=InnoDB;

-- 8. Tabel Invoices (Tagihan Pembayaran & Perpanjangan)
CREATE TABLE invoices (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    user_id BIGINT UNSIGNED NOT NULL,
    service_id BIGINT UNSIGNED NOT NULL,
    invoice_number VARCHAR(50) NOT NULL UNIQUE, -- Format: INV-YYYYMM-XXXX
    subtotal DECIMAL(12, 2) NOT NULL,
    tax DECIMAL(12, 2) NOT NULL DEFAULT 0.00,
    total_amount DECIMAL(12, 2) NOT NULL,
    status ENUM('unpaid', 'paid', 'overdue', 'cancelled') NOT NULL DEFAULT 'unpaid',
    due_date TIMESTAMP NOT NULL,
    paid_at TIMESTAMP NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
    FOREIGN KEY (service_id) REFERENCES services(id) ON DELETE RESTRICT,
    INDEX idx_invoice_status (status, due_date)
) ENGINE=InnoDB;

-- 9. Tabel Transactions (Mutasi & Integrasi Payment Gateway)
CREATE TABLE transactions (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    invoice_id BIGINT UNSIGNED NOT NULL,
    gateway VARCHAR(50) NOT NULL, -- 'midtrans', 'xendit', 'doku', 'manual_transfer'
    payment_method VARCHAR(50) NULL, -- 'qris', 'bca_va', 'mandiri_va', dll
    reference_id VARCHAR(100) NOT NULL UNIQUE, -- Order ID / External ID unik ke gateway
    gateway_transaction_id VARCHAR(100) NULL UNIQUE,
    payment_url TEXT NULL,
    va_number VARCHAR(50) NULL,
    amount DECIMAL(12, 2) NOT NULL,
    status ENUM('pending', 'success', 'failed', 'expired', 'refunded') NOT NULL DEFAULT 'pending',
    expires_at TIMESTAMP NULL,
    raw_payload JSON NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    FOREIGN KEY (invoice_id) REFERENCES invoices(id) ON DELETE CASCADE,
    INDEX idx_reference_status (reference_id, status)
) ENGINE=InnoDB;

-- ============================================================================
-- KLASTER 4: OPERASIONAL, KEAMANAN & AUDIT TRAIL
-- ============================================================================

-- 10. Tabel Provisioning Logs (Log Eksekusi Perintah Sistem Go <-> Rocky Linux)
CREATE TABLE provisioning_logs (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    service_id BIGINT UNSIGNED NOT NULL,
    action ENUM('create_vps', 'start_vps', 'stop_vps', 'restart_vps', 'create_hosting', 'suspend', 'unsuspend', 'terminate') NOT NULL,
    command_executed VARCHAR(255) NULL, -- Ringkasan perintah tanpa kredensial sensitif
    output_log TEXT NULL,
    is_success BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (service_id) REFERENCES services(id) ON DELETE CASCADE,
    INDEX idx_service_action (service_id, action)
) ENGINE=InnoDB;

-- 11. Tabel Terminal Sessions (Audit Keamanan WebSocket Terminal / xterm.js)
CREATE TABLE terminal_sessions (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    user_id BIGINT UNSIGNED NOT NULL,
    service_id BIGINT UNSIGNED NOT NULL,
    session_ticket_hash VARCHAR(255) NOT NULL UNIQUE, -- Tiket sekali pakai sebelum koneksi WS
    target_type ENUM('vps_ssh', 'hosting_shell') NOT NULL,
    ip_address VARCHAR(45) NOT NULL,
    started_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    ended_at TIMESTAMP NULL,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
    FOREIGN KEY (service_id) REFERENCES services(id) ON DELETE CASCADE,
    INDEX idx_user_started (user_id, started_at)
) ENGINE=InnoDB;

-- 12. Tabel Webhook Logs (Keamanan & Idempotency Callback Payment Gateway)
CREATE TABLE webhook_logs (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    gateway VARCHAR(50) NOT NULL,
    event_type VARCHAR(100) NULL,
    reference_id VARCHAR(100) NULL,
    signature_valid BOOLEAN NOT NULL DEFAULT FALSE,
    is_processed BOOLEAN NOT NULL DEFAULT FALSE,
    headers JSON NULL,
    payload JSON NOT NULL,
    ip_address VARCHAR(45) NOT NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_ref_processed (reference_id, is_processed)
) ENGINE=InnoDB;

-- 13. Tabel Activity Logs (Audit Trail Aktivitas Portal)
CREATE TABLE activity_logs (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    user_id BIGINT UNSIGNED NULL,
    action VARCHAR(100) NOT NULL,
    description TEXT NULL,
    ip_address VARCHAR(45) NOT NULL,
    user_agent VARCHAR(255) NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE SET NULL,
    INDEX idx_action_created (action, created_at)
) ENGINE=InnoDB;

-- 14. Tabel Login Attempts (Rate Limiter Anti Brute-Force)
CREATE TABLE login_attempts (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    identifier VARCHAR(150) NOT NULL,
    ip_address VARCHAR(45) NOT NULL,
    attempted_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_identifier_time (identifier, attempted_at),
    INDEX idx_ip_time (ip_address, attempted_at)
) ENGINE=InnoDB;
