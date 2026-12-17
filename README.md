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
4. `go run ./cmd/api`

## Tes

```
curl -i http://localhost:8080/health
```

Sukses (200): `{"success":true,"data":{"database":"ok","status":"ok"},"error":null}`
DB mati (503): `{"success":false,"data":null,"error":{"code":"DB_UNAVAILABLE","message":"Database tidak dapat dihubungi"}}`

## Endpoint

- `GET /health`: cek API + DB
- `GET /api/products`: katalog produk aktif + `features` + `available_slots`

```
curl -s http://localhost:8080/api/products
```

## Format respons

Semua endpoint: `{"success": bool, "data": ..., "error": {"code": "...", "message": "..."} | null}`
