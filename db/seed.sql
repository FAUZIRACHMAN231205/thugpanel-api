-- Seed servers + products dari teman kelompok.
USE server_db;

-- Host Server Utama (Rocky Linux 9 - RAM 8GB, SSD 512GB)
INSERT INTO servers (id, name, ip_address, os_type, web_server, agent_endpoint, agent_secret_encrypted, max_vps_slots, max_hosting_slots, is_active)
VALUES (1, 'Host-Rocky-01', '127.0.0.1', 'rocky_linux', 'nginx', 'http://127.0.0.1:8081', 'ENCRYPTED_AGENT_TOKEN', 2, 1, TRUE);

-- 3 Katalog Paket (2 VPS + 1 Shared Hosting)
INSERT INTO products (server_id, type, name, cpu_cores, ram_mb, disk_gb, bandwidth_gb, max_databases, max_domains, shell_access, price_monthly, is_active)
VALUES
(1, 'vps', 'VPS Ubuntu 24.04 LTS', 2, 1536, 40, 500, 0, 0, TRUE, 50000.00, TRUE),
(1, 'vps', 'VPS Debian 12 Bookworm', 2, 1536, 40, 500, 0, 0, TRUE, 45000.00, TRUE),
(1, 'shared_hosting', 'Shared Hosting Pro', 2, 2048, 40, 500, 3, 2, TRUE, 25000.00, TRUE);
