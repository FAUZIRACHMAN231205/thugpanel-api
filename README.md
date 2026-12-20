# ThugPanel API

Backend Go untuk ThugPanel (FE-Billing + ThugPanel). Final project Komputasi Awan.

## Struktur

```
cmd/api        HTTP API (satu-satunya yang akses MySQL)
cmd/agent      daemon di server host (Incus/Nginx, HMAC + aksi whitelist)
cmd/agent-secret  buat secret HMAC agent (disimpan terenkripsi di tabel servers)
internal/config    baca .env
internal/database  koneksi MySQL (sqlx, parseTime=true)
internal/httpx     format respons seragam
internal/handler   handler HTTP
internal/agent     protokol + klien agent (HMAC), mock untuk lokal
internal/agentd    isi daemon agent (eksekutor perintah)
internal/provision worker: provisioning -> buat VPS/hosting -> active
deploy/            unit systemd + contoh env agent
db/            schema.sql canonical untuk instalasi baru
```

## Menjalankan (lokal)

1. Butuh Go 1.26+ dan MySQL 8.0+; skema memakai collation `utf8mb4_0900_ai_ci`.
2. Buat database dan impor skema + seed ke target yang sama:

   ```bash
   mysql -u root -p -e "CREATE DATABASE IF NOT EXISTS thugpanel_db CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci"
   mysql -u root -p thugpanel_db < db/schema.sql
   mysql -u root -p thugpanel_db < db/seed.sql
   ```

   `seed.sql` tidak memilih database sendiri; nama database dari perintah MySQL harus sama dengan `DB_NAME`.
3. `copy .env.example .env` (Windows) / `cp .env.example .env`, lalu isi `DB_USER`/`DB_PASSWORD`.
4. Isi `JWT_SECRET` dan `APP_ENCRYPTION_KEY` di `.env`, masing-masing dengan hasil `go run ./cmd/genkey` (jalankan dua kali, nilainya harus beda).
5. Buat akun admin: `go run ./cmd/seed-admin -email admin@thugpanel.test -name Admin`
6. `go run ./cmd/api`

Panduan finalisasi lokal dan persiapan deployment seluruh komponen ada di [DEPLOYMENT_READINESS.md](../DEPLOYMENT_READINESS.md). File tersebut bukan bukti bahwa server Rocky Linux sudah dikonfigurasi.

API default hanya bind ke `127.0.0.1:8080`; atur `APP_HOST` ke alamat privat hanya bila reverse proxy berada pada mesin lain. Jika `MIDTRANS_IS_PRODUCTION=true`, startup mengharuskan cookie aman, agent HTTP, dan pasangan key produksi lengkap.

`ALLOW_LOCAL_ROLE_SWITCH=true` adalah opsi development-only agar frontend lokal memilih role tanpa kredensial. API hanya mau startup dengan opsi ini jika `APP_HOST` adalah IP loopback, dan setiap request role switch tetap harus datang dari peer loopback. Nilai default adalah `false`; jangan aktifkan opsi ini pada deployment.

## Tes

```
curl -i http://localhost:8080/health
```

Sukses (200): `{"success":true,"data":{"database":"ok","status":"ok"},"error":null}`
DB mati (503): `{"success":false,"data":null,"error":{"code":"DB_UNAVAILABLE","message":"Database tidak dapat dihubungi"}}`

## Endpoint

Kontrak request/response yang dipakai kedua frontend ada di [API_CONTRACT.md](API_CONTRACT.md).

- `GET /health`: cek API + DB
- `GET /api/products`: katalog produk aktif + `features` + `available_slots`
- `POST /api/checkout` `{"name","email","phone","password","product_id","project_name"}`: buat akun client + layanan `pending` + invoice `unpaid` (satu transaksi)
- `POST /api/invoices/{invoice_number}/pay`: buat / pakai ulang pembayaran Snap (token + redirect_url)
- `GET /api/invoices/{invoice_number}/status`: status invoice + layanan (untuk halaman tunggu bayar)
- `POST /api/webhooks/midtrans`: notifikasi Midtrans (log → signature → Status API → update status)
- `POST /api/auth/login` `{"email","password"}`: set cookie `access_token`, `refresh_token` (HttpOnly) + `csrf_token`
- Client authenticated routes: services, invoices, shared-hosting databases, VPS power/root password, and custom-domain TXT verification. Full contract and response shapes are in [API_CONTRACT.md](API_CONTRACT.md).
- `POST /api/auth/refresh`: rotasi refresh token (butuh header `X-CSRF-Token`)
- `POST /api/auth/logout`: cabut sesi (butuh header `X-CSRF-Token`)
- `GET /api/me`: data user yang login (cookie atau `Authorization: Bearer <access_token>`)
- `GET /api/services`, `GET /api/services/{id}`: layanan milik user yang login
- `GET /api/invoices`: invoice milik user yang login
- `GET|POST /api/services/{id}/databases`, `DELETE /api/services/{id}/databases/{dbId}`: database MySQL pelanggan shared hosting (`{"name":"web"}` → `u1001_web`; password ditampilkan sekali)
- `PUT /api/services/{id}/php-version`: pilih runtime PHP 8.2–8.5; versi/status aktif tersedia pada detail layanan.
- `POST /api/services/{id}/power` `{"action":"start|stop|restart"}`: VPS lewat agent
- `GET /api/services/{id}/vps/root-password`: password awal root VPS (hanya pemilik)

### Pembayaran (FE-Billing)

1. Atur `NEXT_PUBLIC_MIDTRANS_CLIENT_KEY` di `FE-Billing/.env.local` (Client Key Sandbox; boleh terlihat di browser).
2. Atur `MIDTRANS_SERVER_KEY` dan `MIDTRANS_SIGNATURE_KEY` di `thugpanel-api/.env` memakai kredensial dari **environment Sandbox**. Jangan menaruh dua key rahasia ini pada frontend atau commit `.env`.
3. Mulai ulang API setelah mengubah `.env`. `POST /api/checkout` membuat invoice, lalu API meminta token transaksi Snap ke Midtrans.
4. FE-Billing memuat `https://app.sandbox.midtrans.com/snap/snap.js` dengan Client Key dan membuka popup menggunakan token dari API.
5. FE-Billing melakukan polling `GET /api/invoices/{invoice_number}/status` tiap 3 detik. Callback popup hanya untuk UX; status `paid` hanya ditetapkan setelah backend memverifikasi webhook dengan signature dan Status API Midtrans.
6. Jika `data.payment` null atau popup tertutup, klik bayar lagi untuk memanggil `POST /api/invoices/{invoice_number}/pay`.

Webhook Midtrans (Dashboard > Settings > Payment > Notification URL):
`https://<alamat-publik>/api/webhooks/midtrans`. Untuk tes lokal pakai tunnel (mis. ngrok).

### Catatan untuk frontend

- Default lokal CORS mengizinkan `http://localhost:3000` (FE-Billing) dan `http://localhost:3001` (ThugPanel). Ganti `CORS_ALLOWED_ORIGINS` dengan daftar origin frontend yang tepat di produksi.
- Panggil API dengan `credentials: "include"` supaya cookie ikut terkirim.
- Untuk POST/PUT/PATCH/DELETE setelah login, kirim header `X-CSRF-Token` berisi `csrf_token`
  (dari body respons login/refresh, atau dibaca dari cookie `csrf_token`).
- Kalau dapat 401 `TOKEN_INVALID`, panggil `/api/auth/refresh` sekali lalu ulangi request.

```
curl -s http://localhost:8080/api/products
```

## Agent, provisioning & domain (tahap 8)

Alur: webhook Midtrans `paid` → service `provisioning` → worker (tiap `PROVISION_INTERVAL_SECONDS`)
memanggil agent → `provisioning_logs` → service `active`. Gagal = dicoba lagi tiap 5 menit, maks. 3 kali
per batch. Setelah batas tercapai, admin dapat meminta retry lewat
`POST /api/admin/services/{id}/provisioning-retry`; marker retry tercatat di `provisioning_logs`, seluruh
log lama tetap dipertahankan, dan worker memulai batch percobaan baru.

- `AGENT_MODE=mock` (default): perintah provisioning disimulasikan. VPS sengaja tidak ditawarkan karena mock tidak dapat membuktikan kapasitas host; gunakan agent HTTP untuk uji ketersediaan VPS.
- `AGENT_MODE=http`: API memanggil agent di `servers.agent_endpoint` dengan secret dari `servers.agent_secret_encrypted`.

Aksi yang diterima agent (whitelist, parameter divalidasi regex di API **dan** agent, dieksekusi tanpa shell):

| Aksi | Yang dijalankan |
|---|---|
| `read_capacity` | Baca `MemAvailable` host dan ruang bebas/total storage pool Incus melalui `incus storage info --bytes`. Gagal atau pool tidak dikonfigurasi = VPS tidak tersedia. |
| `create_vps` | Worker memeriksa kapasitas lagi sebelum `incus init --storage <pool>` (limit CPU/RAM/disk paket) → IP statis `eth0` → proxy SSH `:22xx` → start → pasang openssh-server → password root via stdin `chpasswd`. Gagal = container dihapus. |
| `start_vps` / `stop_vps` / `restart_vps` | `incus start/stop/restart` (stop/restart: tunggu 30 detik lalu `--force`) |
| `create_hosting` | `useradd` → `public_html/index.php` dan fallback HTML → pool PHP-FPM akun → unit systemd khusus akun → validasi FPM/Nginx → aktifkan runtime dan reload Nginx. Unit memberi `MemoryMax=512M`, `CPUQuota=25%`, dan `TasksMax=16`. Gagal = vhost, unit, pool, dan akun dibersihkan berurutan. |
| `set_php_version` | Siapkan pool dan unit systemd baru dengan batas resource, validasi FPM, alihkan semua vhost aktif, validasi/reload Nginx, lalu hentikan dan bersihkan runtime lama. Versi lama dideteksi dari konfigurasi Nginx aktual; kegagalan memulihkan route dan runtime lama. |
| `add_vhost` / `remove_vhost` | Tambah atau hapus domain yang TXT-nya sudah diverifikasi pada document root layanan. Penambahan dapat dicoba ulang; kegagalan dicatat dan domain tetap `verified`. Penghapusan memakai status `deleting` sampai agent berhasil. |
| `suspend` / `unsuspend` / `terminate` hosting | Kunci akun dan nonaktifkan seluruh vhost; pulihkan vhost; atau hapus akun, document root dan seluruh vhost (termasuk domain kustom). |

Agent host perlu `INCUS_STORAGE_POOL` di `/etc/thugpanel-agent.env`. Nilainya harus sama dengan pool yang dipakai untuk root disk VPS; agent memakai pool itu saat mengukur kapasitas dan membuat instance.

### Runtime PHP-FPM multi-versi

Shared hosting membutuhkan PHP Software Collections dari repositori Remi agar PHP 8.2–8.5 dapat terpasang berdampingan. Ikuti [Configuration Wizard resmi Remi](https://rpms.remirepo.net/wizard/) untuk Rocky Linux, lalu pasang paket `php82-php-fpm`, `php83-php-fpm`, `php84-php-fpm`, dan `php85-php-fpm` beserta `phpXX-php-mysqlnd`, `phpXX-php-mbstring`, `phpXX-php-xml`, dan `phpXX-php-opcache` dari `remi-safe`. Agent mengharapkan biner `/opt/remi/phpXX/root/usr/sbin/php-fpm`, konfigurasi `/etc/opt/remi/phpXX/php-fpm.conf`, direktori pool `/etc/opt/remi/phpXX/php-fpm.d`, service `phpXX-php-fpm`, serta socket di `/var/opt/remi/phpXX/run/php-fpm`. Referensi Remi menjelaskan paket SCL berdampingan, service per versi, dan pola socket [PHP-FPM multi-versi](https://blog.remirepo.net/post/2022/02/17/My-PHP-Workstation).

Agent menjalankan master PHP-FPM tersendiri untuk setiap username Linux; pool child berjalan sebagai pemilik akun. Unit systemd membatasi tiap akun dengan cgroup (`MemoryMax=512M`, `CPUQuota=25%`, `TasksMax=16`), sedangkan FPM membatasi `pm.max_children`, memori/upload, ekstensi eksekusi ke `.php`, dan `open_basedir`. Pada SELinux, unit/socket diberi label yang sesuai dan home pelanggan berlabel writable hanya pada area situs. Jalankan migrasi `006_shared_hosting_php.sql`, build/install API dan agent terbaru, lalu uji create, pergantian versi, request PHP, isolasi antar akun, SELinux, suspend dan terminate pada host sandbox sebelum mengaktifkan fitur untuk pelanggan. Source lokal dan mock tidak membuktikan paket FPM atau policy SELinux pada host sudah benar.

### Kapasitas VPS on-demand (tahap 9)

Katalog seed menyediakan satu paket VPS Ubuntu 24.04 seharga Rp120.000/bulan. Setiap server hanya memiliki satu slot instance VPS on-demand; tidak ada instance yang dipre-create. VPS baru dibuat setelah webhook pembayaran valid dan pemeriksaan kapasitas berhasil. Server menyediakan cadangan **2048 MB RAM + 50 GiB storage** sebelum paket ditawarkan; paket juga harus muat di atas cadangan itu. Agent mengukur `MemAvailable` Linux dan pool yang ditetapkan lewat `incus storage info --bytes`; hasil harus baru (maksimal 30 detik). Katalog dan checkout menolak VPS jika slot penuh, ruang tidak cukup, agent tidak terhubung, storage pool belum ditentukan, atau data ukur tidak valid. Katalog publik hanya menerima boolean/slot, sedangkan endpoint admin menampilkan angka aktual dan timestamp.

Checkout mengunci baris server dan menyimpan layanan `pending` bersama invoice dalam transaksi yang sama. Ini menjadi reservasi satu slot sampai pembayaran sukses atau invoice kedaluwarsa. VPS fisik belum dibuat saat checkout. Setelah webhook pembayaran valid, worker mengukur kapasitas sekali lagi sebelum alokasi IP/port dan `create_vps`; bila kapasitas berubah atau agent gagal, service tetap `provisioning`, kegagalan tercatat, dan retry admin tersedia setelah host siap.

Migrasi database lama: `mysql -u <user> -p <database> < db/migrations/005_vps_capacity.sql`. Pada host, temukan pool dengan `sudo incus storage list`, isi nama yang tepat sebagai `INCUS_STORAGE_POOL` di `/etc/thugpanel-agent.env`, lalu build/install ulang agent dan restart `thugpanel-agent`. Setelah migrasi, restart API agar kontrak query dan checkout kapasitas baru dimuat. Jangan mengaktifkan katalog VPS sebelum Incus, pool, secret, agent HTTP terbaru, dan bridge jaringan VPS siap.

Keamanan request: header `X-Agent-Timestamp`, `X-Agent-Nonce`, `X-Agent-Signature` =
HMAC-SHA256 atas method, path, timestamp, nonce, dan hash body. Selisih waktu > 60 detik atau nonce
dipakai ulang = ditolak.

### Pasang agent di server host (Rocky Linux 9)

Prasyarat sekali saja: Incus terpasang dengan bridge `incusbr0` di subnet `10.10.10.0/24`
(`incus network set incusbr0 ipv4.address 10.10.10.1/24`), Nginx aktif, dan untuk SELinux:
`setsebool -P httpd_enable_homedirs 1`. Buka port SSH VPS di firewall:
`firewall-cmd --permanent --add-port=2201-2299/tcp && firewall-cmd --reload`.

```
# di laptop / server API
GOOS=linux GOARCH=amd64 go build -o thugpanel-agent ./cmd/agent
go run ./cmd/agent-secret -server 1 -endpoint http://127.0.0.1:8081   # catat AGENT_SECRET

# di server host
install -m 755 thugpanel-agent /usr/local/bin/
install -m 600 deploy/agent.env.example /etc/thugpanel-agent.env       # isi AGENT_SECRET
cp deploy/thugpanel-agent.service /etc/systemd/system/
systemctl daemon-reload && systemctl enable --now thugpanel-agent
```

Lalu di `.env` API: `AGENT_MODE=http`. Untuk simulasi sukses alur di pengembangan, gunakan `AGENT_MODE=mock` (tidak membuat resource nyata). `AGENT_DRY_RUN=true` pada agent sungguhan hanya mencatat perintah dan melaporkan aksi gagal/tidak diterapkan, sehingga API tidak menandai service aktif.
Kalau API dan agent beda mesin, jangan buka port agent ke internet: batasi dengan firewall
ke IP server API saja (atau lewat VPN/WireGuard).

Domain kustom: setelah TXT valid, API meminta aksi `add_vhost`; status menjadi `active` hanya setelah agent berhasil dan hasilnya tercatat. Penghapusan memanggil `remove_vhost` sebelum baris domain dihapus. Worker siklus layanan menyertakan seluruh vhost aktif saat suspend/unsuspend/terminate. Instalasi lokal `AGENT_MODE=mock` hanya mensimulasikan hasil tersebut dan tidak mengubah Nginx.

`POST /api/admin/services/{id}/provisioning-retry` hanya menerima layanan berstatus `provisioning` dengan invoice lunas dan percobaan pembuatan terakhir gagal. Admin mengantrekan satu retry pada satu waktu; marker audit menyimpan ID admin di output log. Worker memberi retry tersebut batch otomatis baru (maksimal 3 percobaan). Setelah tiga kegagalan berikutnya, admin dapat meminta retry baru. Terapkan migrasi `db/migrations/004_manual_provisioning_retry.sql` pada database lama sebelum memperbarui API.

### Checklist verifikasi Tahap 8

Jalankan hanya terhadap database dan server agent sandbox serta akun/layanan uji yang boleh dihapus. Simpan hasil HTTP, status record layanan/domain, dan `provisioning_logs` untuk setiap skenario. Jangan memakai layanan klien atau domain produksi sebagai fixture.

| Skenario | Cara memicu di sandbox | Bukti yang diharapkan |
|---|---|---|
| Provisioning sukses | Bayar order uji melalui webhook Sandbox dengan agent HTTP uji yang siap | Log sukses `create_vps`/`create_hosting`; layanan `active`; alokasi VPS/hosting tercatat |
| Provisioning gagal dan retry | Arahkan server uji sementara ke agent HTTP yang sengaja tidak tersedia/gagal; tunggu interval retry yang dikonfigurasi | Log gagal bertambah tiap percobaan; layanan tetap `provisioning`; tidak aktif sebelum agent sukses; percobaan berhenti setelah batas maksimal |
| Tambah vhost | Tambah domain sandbox milik penguji, pasang TXT challenge, lalu verifikasi dengan agent HTTP sandbox | Log `add_vhost`; domain `active` hanya setelah agent sukses; konfigurasi vhost berada di document root layanan uji |
| Retry tambah vhost | Buat aksi agent gagal, perbaiki agent, lalu kirim ulang verifikasi domain yang sama | Domain tetap `verified` setelah kegagalan, log gagal/sukses tersedia, kemudian domain menjadi `active` |
| Hapus vhost dan retry | Hapus domain uji; jika agent gagal, kirim ulang penghapusan setelah agent pulih | Domain `deleting` selama belum sukses; dihapus dari database setelah log `remove_vhost` sukses; aksi agent aman diulang |
| Suspend/unsuspend/terminate | Jalankan siklus hanya pada layanan uji dan ikuti pemulihan gagal sebelum lanjut | Log per aksi; vhost dinonaktifkan/dipulihkan/dihapus; status layanan cocok dengan hasil agent; slot baru bebas setelah `terminated` |

`AGENT_MODE=mock` dapat membantu memeriksa transisi aplikasi, tetapi bukan bukti resource host dibuat atau dihapus. `AGENT_DRY_RUN=true` sengaja mengembalikan kegagalan agar API tidak menandai aksi yang belum diterapkan sebagai sukses; gunakan untuk memeriksa log/perintah saja. Bukti agent nyata memerlukan `AGENT_MODE=http` ke host sandbox yang terisolasi, tanpa secret di dokumentasi atau repo. Catat versi commit, mode agent, interval/retry, nomor layanan uji, waktu, hasil API, status DB, dan baris log. Setelah skenario lokal Tahap 9 lulus, lanjutkan finalisasi lokal dan kesiapan deploy pada Tahap 10; validasi agent/Incus di host Rocky Linux dilakukan pada Tahap 11.

**Hasil uji runtime lokal 19 Desember 2026:** provisioning shared hosting berhasil melalui agent HTTP setelah Nginx tersedia. Retry manual admin memulai batch provisioning baru dan log agent berakhir sukses. Add/remove vhost berhasil, status domain berubah sesuai hasil agent, konfigurasi Nginx dihapus kembali; fixture dimulai dari status `verified`, jadi pemeriksaan TXT/DNS publik belum termasuk. Worker billing berhasil menjalankan `active → suspended → active` setelah invoice uji dilunasi. Uji terminate melalui worker dan agent menghapus akun serta direktori hosting uji, menetapkan layanan `terminated`, membatalkan invoice overdue uji, dan mengembalikan slot shared hosting ke `0` terpakai. Layanan sandbox #22 kini terminated dan tidak boleh dipakai ulang untuk uji provisioning; buat layanan fixture baru untuk pengujian berikutnya.

Catatan: source PHP-FPM per akun tersedia dengan pilihan 8.2–8.5, tetapi fitur belum dinyatakan siap produksi sampai migrasi diterapkan dan acceptance host sandbox Rocky Linux lulus. Aksi agent per akun membatasi resource lewat cgroup unit systemd. SSL otomatis belum tersedia.

## Tagihan bulanan (tahap 8)

Worker `internal/billing` berjalan tiap `BILLING_INTERVAL_SECONDS` (default 60):

| Kapan | Yang terjadi |
|---|---|
| `RENEW_DAYS_BEFORE` (7) hari sebelum `next_due_date` | Invoice perpanjangan `unpaid` dibuat (harga produk saat itu, jatuh tempo akhir hari `next_due_date`) |
| Lewat jatuh tempo | Invoice -> `overdue` (masih bisa dibayar lewat `POST /api/invoices/{nomor}/pay`) |
| `SUSPEND_AFTER_DAYS` (3) hari setelah jatuh tempo | Agent `suspend`: VPS di-stop, akun hosting dikunci + vhost dinonaktifkan; service -> `suspended` |
| Dibayar (webhook) | `next_due_date` maju 1 bulan dari jatuh tempo invoice; service yang `suspended` dibuka lagi (`unsuspend`) oleh worker |
| `TERMINATE_AFTER_DAYS` (14) hari setelah suspend | Agent `terminate`: container / user + seluruh vhost dihapus; database pelanggan di-drop jika `HOSTING_DB_DSN` tersedia; IP & port VPS dilepas, invoice -> `cancelled`; service -> `terminated` (slot kembali) |

Aksi agent dicatat di `provisioning_logs`; kalau agent gagal atau penghapusan database belum terkonfigurasi, termination tidak ditandai selesai dan dicoba lagi setelah 5 menit
(`GET /api/admin/logs?failed=1`). Invoice pembelian pertama tidak ikut aturan ini:
yang tidak dibayar tetap dibatalkan oleh loop kedaluwarsa (tahap 5).

## Format respons

Semua endpoint: `{"success": bool, "data": ..., "error": {"code": "...", "message": "..."} | null}`
