# Kontrak API untuk frontend

Base URL lokal API: `http://localhost:8080`. Semua path di bawah relatif terhadap base URL. Respons sukses dan gagal dibungkus sebagai:

```json
{"success": true, "data": {}, "error": null}
```

Respons gagal menggunakan `success: false`, `data: null`, dan `error: {"code":"...","message":"...","fields":{...}}`. `fields` hanya ada pada error validasi.

## Katalog dan checkout — `FE-Billing`

### `GET /api/products`

Publik. Mengembalikan array produk aktif. Harga dan ketersediaan harus berasal dari respons ini, bukan nilai tetap di browser.

`data[]` memiliki bentuk:

```json
{
  "id": 1,
  "type": "vps",
  "name": "VPS Ubuntu 24.04 LTS",
  "price_monthly": 120000,
  "specs": {
    "cpu_cores": 2,
    "ram_mb": 1536,
    "disk_gb": 40,
    "bandwidth_gb": 500,
    "max_databases": 0,
    "max_domains": 0,
    "shell_access": false
  },
  "features": ["2 vCPU", "1.5 GB RAM", "40 GB Disk", "500 GB Bandwidth", "Akses root"],
  "available_slots": 1,
  "is_available": false,
  "availability_reason": "capacity_unknown"
}
```

`type` saat ini `vps` atau `shared_hosting`. `shell_access`/`features` harus mencerminkan fitur yang memang ditawarkan; Web Terminal ditunda dari MVP.
Kapasitas dihitung per server dan tipe layanan; seluruh pilihan paket/image VPS berbagi satu slot. Maksimal satu instance VPS berjalan pada server pada satu waktu. VPS tidak dipre-create: API/worker baru membuat instance setelah pembayaran valid dan pemeriksaan kapasitas sebelum provisioning berhasil. Untuk VPS, API meminta pengukuran langsung dari agent. Paket hanya tersedia jika data berumur maksimal 30 detik, slot kosong, RAM dan storage pool Incus mencukupi setelah ditambah cadangan host (2 GiB RAM + 50 GiB storage). Angka kapasitas host tidak dikirim ke publik. `availability_reason` bernilai `no_slot`, `capacity_unknown`, atau `capacity_insufficient` saat paket VPS tidak tersedia.

### `POST /api/checkout`

Publik. Request:

```json
{
  "name": "Nama Pelanggan",
  "email": "pelanggan@example.com",
  "phone": "+6281234567890",
  "password": "minimal-8-karakter",
  "product_id": 1,
  "project_name": "proyek-saya"
}
```

`phone` opsional; kirim string kosong atau hilangkan bila tidak diisi. `project_name` dinormalisasi menjadi subdomain di bawah `BASE_DOMAIN`. Password 8–72 karakter; produk harus aktif dan masih memiliki slot. Checkout VPS memeriksa kapasitas agent sebelum transaksi dan mengunci baris server untuk mencegah slot ganda; pesanan `pending` menahan slot sampai dibayar atau kedaluwarsa. Jika data kapasitas tidak bisa dipastikan, respons `503 CAPACITY_UNAVAILABLE`; jika ruang tak cukup, `409 CAPACITY_INSUFFICIENT`. Worker memeriksa ulang kapasitas setelah pembayaran dan sebelum alokasi IP/port serta pemanggilan `create_vps`. Kegagalan setelah lunas mempertahankan layanan `provisioning`, menulis log gagal, dan menunggu retry admin setelah kapasitas pulih.

Sukses HTTP 201, `data` berisi:

```json
{
  "user_id": 10,
  "service_id": 20,
  "service_type": "vps",
  "domain": "proyek-saya.thugpanel.test",
  "invoice_number": "INV-202612-0001",
  "total_amount": 120000,
  "status": "unpaid",
  "due_date": "2026-12-19T12:00:00Z",
  "payment": {
    "order_id": "INV-202612-0001-...",
    "token": "...",
    "redirect_url": "https://...",
    "expires_at": "2026-12-19T12:00:00Z"
  },
  "payment_error": null
}
```

Pesanan tetap tersimpan jika pembuatan pembayaran gagal; saat itu `payment` null dan `payment_error` berisi pesan. Frontend dapat meminta ulang pembayaran melalui endpoint pay di bawah.

Kode error bisnis utama: `VALIDATION_ERROR` (HTTP 422, rincian per field di `error.fields`), `PRODUCT_NOT_FOUND` (404), `OUT_OF_STOCK` (409), `EMAIL_TAKEN` (409), `DOMAIN_TAKEN` (409).

### `POST /api/invoices/{invoice_number}/pay`

Publik. Membuat atau menggunakan ulang pembayaran Snap untuk invoice yang masih dapat dibayar. `data` berbentuk objek pembayaran (`order_id`, `token`, `redirect_url`, `expires_at`). Invoice tidak ditemukan menghasilkan `INVOICE_NOT_FOUND`; invoice yang tidak dapat dibayar menghasilkan `INVOICE_NOT_PAYABLE`.

### `GET /api/invoices/{invoice_number}/status`

Publik, untuk polling halaman pembayaran. `data` berisi `invoice_number`, `status`, `total_amount`, `due_date`, `paid_at`, dan `service_status`. Status invoice: `unpaid`, `paid`, `overdue`, `cancelled`. Status layanan mencakup `pending`, `provisioning`, `active`, `suspended`, `terminated`. Jangan menyimpulkan `paid` dari callback popup; status hanya dianggap sah setelah webhook backend memproses notifikasi valid.

## Login dan panel — `ThugPanel`

### `POST /api/auth/login`

Request `{"email":"...","password":"..."}`. Sukses mengatur cookie `access_token`, `refresh_token`, `csrf_token`; `data` berisi `user` (`id`, `name`, `email`, `phone`, `role`, `status`), `csrf_token`, dan `access_expires_in` dalam detik. Role dari API menentukan akses UI.

### Autentikasi request

Kirim `credentials: "include"` saat memakai cookie. Access token juga dapat dikirim sebagai `Authorization: Bearer <token>`. Jika access token kedaluwarsa, panggil `POST /api/auth/refresh` satu kali lalu ulangi request. Mutasi browser yang mengirim cookie auth wajib menyertakan `X-CSRF-Token` dengan nilai token CSRF saat ini. Logout menggunakan `POST /api/auth/logout`.

### Endpoint panel

Semua endpoint berikut memerlukan login; data klien dibatasi berdasarkan user dari token:

- `GET /api/me`
- `GET /api/services`, `GET /api/services/{id}`
- `GET /api/invoices`
- `GET|POST /api/services/{id}/databases`, `DELETE /api/services/{id}/databases/{dbId}`
- `GET|POST /api/services/{id}/domains`, `POST /api/services/{id}/domains/{domainId}/verify`, `DELETE /api/services/{id}/domains/{domainId}`
- `POST /api/services/{id}/power` dengan body `{"action":"start|stop|restart"}`
- `GET /api/services/{id}/vps/root-password`

Endpoint admin berada di `/api/admin/*`, memerlukan role `admin`, dan meliputi overview, users, servers, products, invoices, serta logs. `GET /api/admin/servers` menyertakan kebijakan cadangan dan hasil pengukuran live (`capacity_status`, RAM host, nama pool, total/free storage, dan `measured_at`); data ini khusus admin. `POST /api/admin/services/{id}/terminate` meminta terminasi layanan aktif/ditangguhkan dan mengembalikan `202` dengan status `terminating`; worker menjalankan cleanup agent, retry kegagalan, lalu menandai `terminated` setelah sukses. Status `terminating` tetap memakai slot. `POST /api/admin/services/{id}/provisioning-retry` mengantrekan retry layanan berstatus `provisioning` yang invoice-nya lunas dan pembuatan terakhirnya gagal; marker audit ditambahkan tanpa menghapus log lama. Satu retry memulai batch baru dengan batas otomatis tiga percobaan. Sumber route dan aturan otorisasi adalah `thugpanel-api/cmd/api/main.go`.

## Koneksi domain pelanggan untuk shared hosting

Pelanggan membeli/registrasi domain secara mandiri; harga Shared Hosting Pro Rp15.000/bulan tidak termasuk biaya domain. Paket menyediakan kuota sampai 2 domain kustom. Subdomain platform dari `project_name` tetap menjadi alamat layanan awal.

Domain kustom dikelola melalui endpoint terautentikasi di atas; semua query dibatasi ke pemilik layanan dari token. `POST /api/services/{id}/domains` menerima `{"domain":"example.com"}` dan mengembalikan `id`, status `pending_verification`, `txt_name` (`_thugpanel-verify.example.com`), `txt_value`, dan `expires_at`. Token TXT hanya ditampilkan saat domain ditambahkan; database hanya menyimpan hash token. Pasang TXT tersebut di pengelola DNS domain, lalu panggil endpoint `/verify`. API memeriksa TXT, lalu agent memasang vhost ke document root layanan. Respons berstatus `active` hanya jika agent berhasil; kegagalan agent meninggalkan status `verified` yang dapat dicoba ulang. Jika TXT belum tersebar, API mengembalikan `DOMAIN_NOT_VERIFIED`. Kode berlaku 24 jam. Penghapusan domain aktif mengubah status ke `deleting`, menghapus vhost lewat agent, lalu menghapus row; jika agent gagal, status `deleting` dapat dicoba ulang.

Fitur hanya menerima shared hosting aktif dan menerapkan kuota dari `products.max_domains`. API memverifikasi kepemilikan domain melalui TXT, lalu meminta agent memasang virtual host. Status `verified` berarti TXT terbukti dan vhost menunggu agent; status `active` hanya diberikan setelah pemasangan vhost berhasil. Penghapusan mengubah status ke `deleting` sampai agent berhasil menghapus vhost, baru kemudian baris domain dihapus. Kegagalan add/remove dicatat pada `provisioning_logs` dan dapat dicoba ulang.

## Runtime PHP shared hosting

- `PUT /api/services/{id}/php-version` body `{"version":"8.2"|"8.3"|"8.4"|"8.5"}` — hanya pemilik layanan shared hosting aktif. Agent menyiapkan pool dan unit systemd PHP-FPM per akun dengan batas cgroup, memvalidasi konfigurasi, mengalihkan vhost utama dan domain aktif ke socket versi baru, lalu API menyimpan versi setelah agent berhasil. Versi lama dideteksi dari konfigurasi Nginx aktual.
- `GET /api/services/{id}` mengembalikan `php_version` dan `php_runtime_status` untuk shared hosting. Status `active` menandakan konfigurasi agent berhasil diterapkan; host tetap harus lolos acceptance sandbox sebelum fitur dipasarkan.
- Log pergantian versi tercatat di `provisioning_logs` sebagai `set_php_version`. Versi dibatasi pada 8.2–8.5. Jika versi belum terpasang di host, aksi gagal dan versi tersimpan tidak berubah. Verifikasi domain custom mensyaratkan runtime PHP aktif agar agent tidak memasang vhost yang tidak punya socket siap.

## Asal data dan batas kemampuan

- Katalog seed untuk MVP didefinisikan di `thugpanel-api/db/seed.sql`; API tetap sumber kebenaran saat runtime.
- Shared Hosting Pro berharga Rp15.000/bulan, menyediakan 3 database dan kuota 2 domain kustom. Registrasi domain dibeli pelanggan sendiri; sistem tetap membuat subdomain layanan dari `project_name` di bawah `BASE_DOMAIN`.
- Nomor telepon bersifat opsional di validator API.
- API webhook yang diimplementasikan saat ini adalah Midtrans: `POST /api/webhooks/midtrans`.
- PHP-FPM per akun kini mempunyai implementasi source/API awal; belum boleh ditawarkan sampai migrasi dan acceptance test host sandbox lulus. SSL otomatis, file manager, DNS, email, backup, analytics, Xendit, dan DOKU belum tersedia.
- `AGENT_MODE=mock` menyimulasikan hasil provisioning, bukan membuat resource host sungguhan.
