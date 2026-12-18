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
db/            schema.sql (dari teman kelompok)
```

## Menjalankan (lokal)

1. Butuh Go 1.25+ dan MySQL (mis. Laragon).
2. Import skema + seed: `mysql -u root -p < db/schema.sql` lalu `mysql -u root -p < db/seed.sql`
3. `copy .env.example .env` (Windows) / `cp .env.example .env`, lalu isi `DB_USER`/`DB_PASSWORD`.
4. Isi `JWT_SECRET` dan `APP_ENCRYPTION_KEY` di `.env`, masing-masing dengan hasil `go run ./cmd/genkey` (jalankan dua kali, nilainya harus beda).
5. Buat akun admin: `go run ./cmd/seed-admin -email admin@thugpanel.test -name Admin`
6. `go run ./cmd/api`

## Tes

```
curl -i http://localhost:8080/health
```

Sukses (200): `{"success":true,"data":{"database":"ok","status":"ok"},"error":null}`
DB mati (503): `{"success":false,"data":null,"error":{"code":"DB_UNAVAILABLE","message":"Database tidak dapat dihubungi"}}`

## Endpoint

- `GET /health`: cek API + DB
- `GET /api/products`: katalog produk aktif + `features` + `available_slots`
- `POST /api/checkout` `{"name","email","phone","password","product_id","project_name"}`: buat akun client + layanan `pending` + invoice `unpaid` (satu transaksi)
- `POST /api/invoices/{invoice_number}/pay`: buat / pakai ulang pembayaran Snap (token + redirect_url)
- `GET /api/invoices/{invoice_number}/status`: status invoice + layanan (untuk halaman tunggu bayar)
- `POST /api/webhooks/midtrans`: notifikasi Midtrans (log → signature → Status API → update status)
- `POST /api/auth/login` `{"email","password"}`: set cookie `access_token`, `refresh_token` (HttpOnly) + `csrf_token`
- `POST /api/auth/refresh`: rotasi refresh token (butuh header `X-CSRF-Token`)
- `POST /api/auth/logout`: cabut sesi (butuh header `X-CSRF-Token`)
- `GET /api/me`: data user yang login (cookie atau `Authorization: Bearer <access_token>`)
- `GET /api/services`, `GET /api/services/{id}`: layanan milik user yang login
- `GET /api/invoices`: invoice milik user yang login
- `GET|POST /api/services/{id}/databases`, `DELETE /api/services/{id}/databases/{dbId}`: database MySQL pelanggan shared hosting (`{"name":"web"}` → `u1001_web`; password ditampilkan sekali)
- `POST /api/services/{id}/power` `{"action":"start|stop|restart"}`: VPS lewat agent
- `GET /api/services/{id}/vps/root-password`: password awal root VPS (hanya pemilik)

### Pembayaran (FE-Billing)

1. `POST /api/checkout` → ambil `data.payment.token`.
2. Muat `https://app.sandbox.midtrans.com/snap/snap.js` dengan `data-client-key` = Client Key Midtrans,
   lalu `window.snap.pay(token)`.
3. Polling `GET /api/invoices/{invoice_number}/status` tiap 3-5 detik sampai `status` = `paid`.
   Status bayar HANYA berubah lewat webhook, bukan dari callback popup.
4. Kalau `data.payment` null atau popup tertutup: `POST /api/invoices/{invoice_number}/pay`.

Webhook Midtrans (Dashboard > Settings > Payment > Notification URL):
`https://<alamat-publik>/api/webhooks/midtrans`. Untuk tes lokal pakai tunnel (mis. ngrok).

### Catatan untuk frontend

- Panggil API dengan `credentials: "include"` supaya cookie ikut terkirim.
- Untuk POST/PUT/PATCH/DELETE setelah login, kirim header `X-CSRF-Token` berisi `csrf_token`
  (dari body respons login/refresh, atau dibaca dari cookie `csrf_token`).
- Kalau dapat 401 `TOKEN_INVALID`, panggil `/api/auth/refresh` sekali lalu ulangi request.

```
curl -s http://localhost:8080/api/products
```

## Agent & provisioning (tahap 8)

Alur: webhook Midtrans `paid` → service `provisioning` → worker (tiap `PROVISION_INTERVAL_SECONDS`)
memanggil agent → `provisioning_logs` → service `active`. Gagal = dicoba lagi tiap 5 menit, maks. 3 kali;
setelah itu cek `GET /api/admin/logs?failed=1`.

- `AGENT_MODE=mock` (default): tidak ada perintah sungguhan, layanan langsung aktif. Cocok untuk lokal.
- `AGENT_MODE=http`: API memanggil agent di `servers.agent_endpoint` dengan secret dari `servers.agent_secret_encrypted`.

Aksi yang diterima agent (whitelist, parameter divalidasi regex di API **dan** agent, dieksekusi tanpa shell):

| Aksi | Yang dijalankan |
|---|---|
| `create_vps` | `incus init` (limit CPU/RAM/disk paket) → IP statis `eth0` → proxy SSH `:22xx` → start → pasang openssh-server → password root via stdin `chpasswd`. Gagal = container dihapus. |
| `start_vps` / `stop_vps` / `restart_vps` | `incus start/stop/restart` (stop/restart: tunggu 30 detik lalu `--force`) |
| `create_hosting` | `useradd` → `public_html` → vhost Nginx `/etc/nginx/conf.d/<domain>.conf` → `nginx -t` → reload. Gagal = user & vhost dihapus. |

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

Lalu di `.env` API: `AGENT_MODE=http`. Uji coba tanpa Incus: `AGENT_DRY_RUN=true` (perintah hanya dicatat).
Kalau API dan agent beda mesin, jangan buka port agent ke internet: batasi dengan firewall
ke IP server API saja (atau lewat VPN/WireGuard).

Catatan: hosting baru melayani file statis (HTTP). PHP-FPM per user dan SSL belum.

## Tagihan bulanan (tahap 9)

Worker `internal/billing` berjalan tiap `BILLING_INTERVAL_SECONDS` (default 60):

| Kapan | Yang terjadi |
|---|---|
| `RENEW_DAYS_BEFORE` (7) hari sebelum `next_due_date` | Invoice perpanjangan `unpaid` dibuat (harga produk saat itu, jatuh tempo akhir hari `next_due_date`) |
| Lewat jatuh tempo | Invoice -> `overdue` (masih bisa dibayar lewat `POST /api/invoices/{nomor}/pay`) |
| `SUSPEND_AFTER_DAYS` (3) hari setelah jatuh tempo | Agent `suspend`: VPS di-stop, akun hosting dikunci + vhost dinonaktifkan; service -> `suspended` |
| Dibayar (webhook) | `next_due_date` maju 1 bulan dari jatuh tempo invoice; service yang `suspended` dibuka lagi (`unsuspend`) oleh worker |
| `TERMINATE_AFTER_DAYS` (14) hari setelah suspend | Agent `terminate`: container / user + vhost dihapus, database pelanggan di-drop, IP & port VPS dilepas, invoice -> `cancelled`; service -> `terminated` (slot kembali) |

Aksi agent dicatat di `provisioning_logs`; kalau gagal dicoba lagi setelah 5 menit
(`GET /api/admin/logs?failed=1`). Invoice pembelian pertama tidak ikut aturan ini:
yang tidak dibayar tetap dibatalkan oleh loop kedaluwarsa (tahap 5).

## Format respons

Semua endpoint: `{"success": bool, "data": ..., "error": {"code": "...", "message": "..."} | null}`
