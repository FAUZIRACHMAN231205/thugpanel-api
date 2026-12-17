# ThugPanel API

Backend Go untuk ThugPanel (FE-Billing + ThugPanel). Final project Komputasi Awan.

## Struktur

```
cmd/api        HTTP API (satu-satunya yang akses MySQL)
cmd/agent      daemon di server host (placeholder, tahap 8)
internal/config    baca .env
internal/database  koneksi MySQL (sqlx, parseTime=true)
internal/httpx     format respons seragam
internal/handler   handler HTTP
db/            schema.sql (dari teman kelompok)
```

## Menjalankan (lokal)

1. Butuh Go 1.25+ dan MySQL (mis. Laragon).
2. Import skema + seed: `mysql -u root -p < db/schema.sql` lalu `mysql -u root -p < db/seed.sql`
3. `copy .env.example .env` (Windows) / `cp .env.example .env`, lalu isi `DB_USER`/`DB_PASSWORD`.
4. Isi `JWT_SECRET` di `.env` dengan hasil `go run ./cmd/genkey`.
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
- `POST /api/services/{id}/power` `{"action":"start|stop|restart"}`: VPS (agent tiruan sampai tahap 8)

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

## Format respons

Semua endpoint: `{"success": bool, "data": ..., "error": {"code": "...", "message": "..."} | null}`
