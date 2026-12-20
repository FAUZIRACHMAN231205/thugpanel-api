-- Seed servers + products. Pilih database target sebelum mengimpor file ini.

-- Role sistem dan permission dasar. CS dapat melihat konteks layanan pelanggan
-- untuk dukungan dan menangani tiket siapa pun; aksi finansial/infrastruktur
-- tetap khusus admin. Client dibatasi ke data miliknya oleh backend.
INSERT INTO roles (code, name, description, is_system) VALUES
('admin', 'Admin', 'Akses penuh untuk administrasi panel', TRUE),
('cs', 'Customer Service', 'Menangani tiket dan membantu seluruh pelanggan', TRUE),
('client', 'Pelanggan', 'Mengakses akun dan layanan milik sendiri', TRUE);

INSERT INTO permissions (code, name, description) VALUES
('users.read_all', 'Lihat pelanggan', 'Melihat data profil dasar pelanggan'),
('services.read_all', 'Lihat layanan', 'Melihat layanan dan domain untuk dukungan'),
('invoices.read_all', 'Lihat status tagihan', 'Melihat status dan ringkasan invoice tanpa mengubah pembayaran'),
('tickets.manage_all', 'Tangani semua tiket', 'Membaca, membalas, memperbarui status, dan menutup tiket semua pelanggan'),
('tickets.manage_own', 'Kelola tiket sendiri', 'Pelanggan mengelola tiket yang dibuat oleh akunnya'),
('services.manage_own', 'Kelola layanan sendiri', 'Pelanggan mengelola aksi yang tersedia untuk layanannya'),
('invoices.read_own', 'Lihat tagihan sendiri', 'Pelanggan hanya melihat invoice miliknya'),
('users.manage', 'Kelola akun pengguna', 'Mengubah status dan role akun'),
('catalog.manage', 'Kelola katalog', 'Mengubah paket dan harga'),
('billing.manage', 'Kelola pembayaran', 'Mengonfirmasi transfer dan mengelola transaksi'),
('infrastructure.manage', 'Kelola infrastruktur', 'Mengelola server dan operasi layanan'),
('settings.manage', 'Kelola pengaturan', 'Mengubah pengaturan sistem'),
('audit.read', 'Lihat audit log', 'Membaca catatan aksi administratif');

INSERT INTO role_permissions (role_code, permission_code)
SELECT 'admin', code FROM permissions;

INSERT INTO role_permissions (role_code, permission_code) VALUES
('cs', 'users.read_all'),
('cs', 'services.read_all'),
('cs', 'invoices.read_all'),
('cs', 'tickets.manage_all'),
('client', 'tickets.manage_own'),
('client', 'services.manage_own'),
('client', 'invoices.read_own');

-- Host Server Utama (Rocky Linux 9 - acuan awal RAM 8GB, SSD 512GB)
INSERT INTO servers (id, name, ip_address, os_type, web_server, agent_endpoint, agent_secret_encrypted, max_vps_slots, max_hosting_slots, vps_ram_reserve_mb, vps_storage_reserve_gb, is_active)
VALUES (1, 'Host-Rocky-01', '127.0.0.1', 'rocky_linux', 'nginx', 'http://127.0.0.1:8081', 'ENCRYPTED_AGENT_TOKEN', 1, 1, 2048, 50, TRUE);

-- Satu paket VPS Ubuntu dibuat on-demand setelah pembayaran valid.
INSERT INTO products (server_id, type, name, cpu_cores, ram_mb, disk_gb, bandwidth_gb, max_databases, max_domains, shell_access, price_monthly, is_active)
VALUES
(1, 'vps', 'VPS Ubuntu 24.04 LTS', 2, 1536, 40, 500, 0, 0, FALSE, 120000.00, TRUE),
(1, 'shared_hosting', 'Shared Hosting Pro', 2, 2048, 40, 500, 3, 2, FALSE, 15000.00, TRUE);
