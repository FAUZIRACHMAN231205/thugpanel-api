-- Struktur kosong database produksi ThugPanel (MySQL 8+).
-- Tidak berisi data; impor seed.sql terpisah setelah memilih database target.
-- VPS bersifat on-demand: instance tidak dipre-create dan baru dibuat setelah
-- pembayaran terverifikasi. Satu server hanya menyediakan satu slot instance VPS.

-- ============================================================================
-- KLASTER 1: MANAJEMEN PENGGUNA & AKSES
-- ============================================================================

-- 1. Role katalog dan izin. Kode role dipakai agar kompatibel dengan API
-- yang membaca users.role; otorisasi tetap harus diterapkan di backend.
CREATE TABLE roles (
    code VARCHAR(32) PRIMARY KEY,
    name VARCHAR(80) NOT NULL,
    description VARCHAR(255) NULL,
    is_system BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE permissions (
    code VARCHAR(80) PRIMARY KEY,
    name VARCHAR(120) NOT NULL,
    description VARCHAR(255) NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE role_permissions (
    role_code VARCHAR(32) NOT NULL,
    permission_code VARCHAR(80) NOT NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (role_code, permission_code),
    FOREIGN KEY (role_code) REFERENCES roles(code) ON DELETE CASCADE,
    FOREIGN KEY (permission_code) REFERENCES permissions(code) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- 2. Tabel Users (Admin, CS, dan Pelanggan)
CREATE TABLE users (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    name VARCHAR(100) NOT NULL,
    email VARCHAR(150) NOT NULL UNIQUE,
    password_hash VARCHAR(255) NOT NULL, -- Wajib Bcrypt / Argon2id
    phone VARCHAR(20) NULL,
    role VARCHAR(32) NOT NULL DEFAULT 'client',
    status ENUM('active', 'suspended') NOT NULL DEFAULT 'active',
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    FOREIGN KEY (role) REFERENCES roles(code) ON UPDATE CASCADE ON DELETE RESTRICT,
    INDEX idx_users_role_status (role, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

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
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- ============================================================================
-- KLASTER 2: INFRASTRUKTUR SERVER & KATALOG PRODUK (1 SLOT VPS + 1 SHARED HOSTING)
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
    max_vps_slots TINYINT UNSIGNED NOT NULL DEFAULT 1, -- Satu VPS on-demand per server; pilihan OS berbagi slot
    max_hosting_slots INT UNSIGNED NOT NULL DEFAULT 50,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    vps_ram_reserve_mb INT UNSIGNED NOT NULL DEFAULT 2048 COMMENT 'RAM host yang disisakan untuk OS dan shared hosting sebelum VPS ditawarkan',
    vps_storage_reserve_gb INT UNSIGNED NOT NULL DEFAULT 50 COMMENT 'Storage pool Incus yang disisakan untuk OS dan shared hosting sebelum VPS ditawarkan'
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- 4. Tabel Products (pilihan paket/OS VPS menggunakan satu slot instance)
CREATE TABLE products (
    id INT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    server_id INT UNSIGNED NOT NULL,
    type ENUM('vps', 'shared_hosting') NOT NULL,
    name VARCHAR(100) NOT NULL, -- Nama paket katalog; pilihan OS VPS berbagi satu slot instance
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
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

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
    php_version ENUM('8.2', '8.3', '8.4', '8.5') NOT NULL DEFAULT '8.2', -- Runtime per akun; hanya dipakai shared hosting
    php_runtime_status ENUM('not_configured', 'active', 'failed') NOT NULL DEFAULT 'not_configured',
    ssl_status ENUM('none', 'active', 'failed') NOT NULL DEFAULT 'none',
    status ENUM('pending', 'provisioning', 'active', 'suspended', 'terminating', 'terminated', 'failed') NOT NULL DEFAULT 'pending',
    next_due_date DATE NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
    FOREIGN KEY (product_id) REFERENCES products(id) ON DELETE RESTRICT,
    FOREIGN KEY (server_id) REFERENCES servers(id) ON DELETE RESTRICT,
    INDEX idx_status_due (status, next_due_date)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- 6. Domain kustom tambahan untuk layanan shared hosting.
-- Domain pada services.domain tetap menjadi subdomain platform.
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
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- 7. Tabel VPS Instances (satu instance Incus/LXC on-demand untuk setiap layanan)
CREATE TABLE vps_instances (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    service_id BIGINT UNSIGNED NOT NULL UNIQUE,
    vm_name VARCHAR(64) NOT NULL UNIQUE, -- Nama instance/container yang dibuat setelah pembayaran (misal: tp-vps-01)
    os_image VARCHAR(100) NOT NULL DEFAULT 'ubuntu-24.04', -- Image VPS yang digunakan paket aktif
    internal_ip VARCHAR(45) NOT NULL UNIQUE, -- IP bridge internal Incus (misal: 10.10.10.101)
    ssh_port SMALLINT UNSIGNED NULL UNIQUE, -- Port forwarding SSH dari IP statis host
    root_password_encrypted TEXT NOT NULL, -- Password awal root VPS terenkripsi AES-256
    power_state ENUM('running', 'stopped', 'restarting') NOT NULL DEFAULT 'running',
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    FOREIGN KEY (service_id) REFERENCES services(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- 8. Tabel Service Databases (Manajemen DB Pelanggan pada Shared Hosting)
CREATE TABLE service_databases (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    service_id BIGINT UNSIGNED NOT NULL,
    db_name VARCHAR(64) NOT NULL UNIQUE, -- Contoh: u1001_webdb
    db_user VARCHAR(32) NOT NULL UNIQUE, -- Contoh: u1001_usr
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (service_id) REFERENCES services(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- 9. Tabel Invoices (Tagihan Pembayaran & Perpanjangan)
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
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- 10. Tabel Transactions (Mutasi & Integrasi Payment Gateway)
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
    FOREIGN KEY (invoice_id) REFERENCES invoices(id) ON DELETE RESTRICT,
    INDEX idx_reference_status (reference_id, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- ============================================================================
-- KLASTER 4: OPERASIONAL, KEAMANAN & AUDIT TRAIL
-- ============================================================================

-- 11. Tabel Provisioning Logs (Log Eksekusi Perintah Sistem Go <-> Rocky Linux)
CREATE TABLE provisioning_logs (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    service_id BIGINT UNSIGNED NOT NULL,
    action ENUM('create_vps', 'start_vps', 'stop_vps', 'restart_vps', 'create_hosting', 'add_vhost', 'remove_vhost', 'set_php_version', 'suspend', 'unsuspend', 'terminate', 'retry_provisioning') NOT NULL,
    command_executed VARCHAR(255) NULL, -- Ringkasan perintah tanpa kredensial sensitif
    output_log TEXT NULL,
    is_success BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (service_id) REFERENCES services(id) ON DELETE CASCADE,
    INDEX idx_service_action (service_id, action)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- 12. Tabel Terminal Sessions (Audit Keamanan WebSocket Terminal / xterm.js)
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
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- 13. Tabel Webhook Logs (Keamanan & Idempotency Callback Payment Gateway)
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
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- 14. Tabel Activity Logs (Audit Trail Aktivitas Portal)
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
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- 15. Tabel Login Attempts (Rate Limiter Anti Brute-Force)
CREATE TABLE login_attempts (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    identifier VARCHAR(150) NOT NULL,
    ip_address VARCHAR(45) NOT NULL,
    attempted_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_identifier_time (identifier, attempted_at),
    INDEX idx_ip_time (ip_address, attempted_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

-- 16. Tiket dukungan. CS dapat menangani semua tiket tanpa penugasan per akun.
CREATE TABLE tickets (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    user_id BIGINT UNSIGNED NOT NULL,
    ticket_number VARCHAR(32) NOT NULL UNIQUE,
    subject VARCHAR(200) NOT NULL,
    department ENUM('technical', 'billing', 'sales', 'other') NOT NULL DEFAULT 'other',
    priority ENUM('low', 'normal', 'high', 'urgent') NOT NULL DEFAULT 'normal',
    status ENUM('open', 'in_progress', 'waiting_customer', 'resolved', 'closed') NOT NULL DEFAULT 'open',
    last_replied_at TIMESTAMP NULL,
    closed_at TIMESTAMP NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE RESTRICT,
    INDEX idx_ticket_status_priority (status, priority, updated_at),
    INDEX idx_ticket_owner (user_id, updated_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE ticket_messages (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    ticket_id BIGINT UNSIGNED NOT NULL,
    author_user_id BIGINT UNSIGNED NOT NULL,
    body TEXT NOT NULL,
    is_internal BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (ticket_id) REFERENCES tickets(id) ON DELETE RESTRICT,
    FOREIGN KEY (author_user_id) REFERENCES users(id) ON DELETE RESTRICT,
    INDEX idx_ticket_messages (ticket_id, created_at),
    INDEX idx_ticket_message_author (author_user_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE ticket_attachments (
    id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    message_id BIGINT UNSIGNED NOT NULL,
    uploaded_by_user_id BIGINT UNSIGNED NOT NULL,
    storage_key VARCHAR(512) NOT NULL UNIQUE,
    original_name VARCHAR(255) NOT NULL,
    mime_type VARCHAR(127) NOT NULL,
    size_bytes BIGINT UNSIGNED NOT NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (message_id) REFERENCES ticket_messages(id) ON DELETE RESTRICT,
    FOREIGN KEY (uploaded_by_user_id) REFERENCES users(id) ON DELETE RESTRICT,
    INDEX idx_ticket_attachment_uploader (uploaded_by_user_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
