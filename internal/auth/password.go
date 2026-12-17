package auth

import "golang.org/x/crypto/bcrypt"

const bcryptCost = 12

func HashPassword(pw string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcryptCost)
	return string(b), err
}

// dummyHash dipakai saat email tidak ditemukan, supaya waktu respons
// sama dengan email yang ada (mencegah penebakan email lewat timing).
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("dummy-password-untuk-timing"), bcryptCost)

// CheckPassword membandingkan password dengan hash. Jika hash kosong
// (user tidak ada), tetap menjalankan bcrypt lalu mengembalikan false.
func CheckPassword(hash, pw string) bool {
	if hash == "" {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(pw))
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}
