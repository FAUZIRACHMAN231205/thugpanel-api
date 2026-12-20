- `schema.sql`: skema terkini berisi 21 tabel aplikasi, termasuk katalog role/permission, domain kustom, status layanan gagal, tiket dukungan, retry provisioning, dan kapasitas VPS.
- `seed.sql`: mengisi 3 role + permission dasar, 1 server, dan 2 produk: satu VPS Ubuntu 24.04 (Rp120.000/bulan) dan Shared Hosting Pro.

## Role, izin, dan tiket dukungan

Role sistem adalah `admin`, `cs`, dan `client` (label antarmuka: Admin, CS, Pelanggan). `users.role` tetap berupa kode role agar query API saat ini tetap kompatibel, dengan foreign key ke `roles.code`. Seed mengisi `permissions` dan `role_permissions`:

- `admin`: seluruh permission administratif.
- `cs`: dapat membaca profil dasar pelanggan, ringkasan layanan/domain, dan status invoice semua pelanggan; dapat membaca, membalas, memberi catatan internal, mengubah status, serta menutup tiket semua pelanggan. CS tidak diberi permission pembayaran, katalog, infrastruktur, pengaturan, atau audit.
- `client`: permission bertanda `own`; API wajib membatasi query dengan pemilik yang cocok dari sesi, bukan mempercayai ID yang dikirim klien.

Tabel tiket adalah `tickets`, `ticket_messages`, dan `ticket_attachments`. Tidak ada assignment per pelanggan/CS. `ticket_messages.is_internal` harus hanya dapat dibuat/dibaca staf; balasan internal tidak boleh dikirim ke pelanggan. File lampiran disimpan di object/storage terpisah dan `storage_key` menyimpan referensinya, bukan isi file.

Tabel permission merupakan sumber katalog dan pemetaan izin, tetapi aplikasi API yang berjalan saat ini masih memakai pemeriksaan role statis (`admin`/`client`). Karena itu, penambahan role CS pada database belum mengaktifkan akses CS di API. Middleware, endpoint tiket, serta pembatasan data sensitif harus diperbarui sebelum akun CS digunakan. Skema ini ditujukan untuk instalasi baru pada database kosong; jangan impor schema ini ke database yang berisi data tanpa rencana migrasi terpisah.

Kebijakan VPS: setiap server hanya menyediakan satu instance aktif pada satu waktu. Instance tidak dibuat sebelumnya; provisioning berjalan setelah pembayaran valid dan pemeriksaan kapasitas lulus. Bila instance diterminasi dan cleanup sukses, slot tersedia untuk pesanan berikutnya.

## Domain kustom shared hosting

Atas persetujuan project, skema kini menambahkan tabel `service_domains` untuk menyimpan hingga dua domain kustom per layanan, status verifikasi, dan hash token DNS. Domain platform tetap disimpan di `services.domain`.

- Instalasi baru: impor `schema.sql`, lalu `seed.sql` seperti biasa.
- Database lama tanpa tabel `service_domains`: jalankan `migrations/001_service_domains.sql` satu kali.
- Database lama yang ENUM `provisioning_logs.action` belum memiliki `add_vhost` dan `remove_vhost`: jalankan `migrations/002_vhost_actions.sql` satu kali.
- Database lama yang belum memiliki status terminasi tertunda: jalankan `migrations/003_service_terminating.sql` satu kali.
- Database lama yang belum memiliki aksi audit `retry_provisioning`: jalankan `migrations/004_manual_provisioning_retry.sql` satu kali setelah migrasi `002_vhost_actions.sql`.
- Database lama untuk Tahap 9: jalankan `migrations/005_vps_capacity.sql` satu kali. Migrasi ini menetapkan satu slot VPS dan cadangan 2048 MB RAM + 50 GiB storage per server.
- Database lama untuk runtime PHP shared hosting: jalankan `migrations/006_shared_hosting_php.sql` satu kali. Instalasi baru memakai kolom PHP dari `schema.sql`.

Jangan jalankan migrasi `001_service_domains.sql` pada database yang sudah memiliki tabel `service_domains`. Migrasi `002_vhost_actions.sql` memperluas ENUM `provisioning_logs.action` untuk mencatat pemasangan dan penghapusan vhost. Instalasi baru memakai definisi tabel dan enum langsung dari `schema.sql`.

Migrasi `003_service_terminating.sql` menambahkan status `terminating` pada layanan. Jangan jalankan jika ENUM `services.status` sudah memiliki status tersebut (misalnya database instalasi baru dari `schema.sql`).

Migrasi `004_manual_provisioning_retry.sql` menambahkan aksi audit untuk retry provisioning admin. Log kegagalan sebelumnya tidak dihapus; worker memulai hitung ulang batas percobaan otomatis dari marker retry tersebut.

Migrasi `005_vps_capacity.sql` membatasi setiap server menjadi satu slot VPS dan menambahkan kebijakan cadangan RAM/storage. Kapasitas aktual tidak disimpan lama di database: katalog dan admin membaca langsung pengukuran bertimestamp dari agent, sehingga agent/pool tidak tersedia akan menutup penjualan VPS.

Migrasi `006_shared_hosting_php.sql` menambahkan versi PHP (8.2–8.5) dan status runtime per layanan. Instalasi baru mendapat kolom dari `schema.sql`. Database lama harus menerapkan migrasi sebelum menjalankan API versi ini.

Database tidak menyimpan migration ledger otomatis. Untuk upgrade, periksa struktur aktual sebelum menjalankan SQL, terapkan hanya migrasi yang belum ada dalam urutan di atas, dan catat versi/hasilnya di change log deployment. Jangan menjalankan ulang migrasi `001`–`006`.

Instalasi baru: buat database sesuai `DB_NAME` di `.env`, lalu impor skema dan seed ke database yang sama. Skema production saat ini ditargetkan untuk MySQL 8.0+:

    mysql -u root -p -e "CREATE DATABASE IF NOT EXISTS thugpanel_db CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci"
    mysql -u root -p thugpanel_db < db/schema.sql
    mysql -u root -p thugpanel_db < db/seed.sql

Ganti `thugpanel_db` dengan nilai `DB_NAME` yang digunakan API. `schema.sql` dan `seed.sql` tidak menjalankan `USE` atau membuat database; argumen database pada kedua perintah `mysql` menentukan target.
