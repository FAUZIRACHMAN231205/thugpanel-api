- `schema.sql`: skema `server_db` (14 tabel) dari teman kelompok. Jangan diubah tanpa diskusi.
- `seed.sql`: seed 1 server + 3 produk.

Import (MySQL/MariaDB, mis. Laragon):

    mysql -u root -p < db/schema.sql
    mysql -u root -p < db/seed.sql
