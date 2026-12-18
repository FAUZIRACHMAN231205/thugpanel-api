package secretbox

import "testing"

func TestRoundTrip(t *testing.T) {
	b, err := New("kunci-rahasia-yang-panjangnya-lebih-dari-32")
	if err != nil {
		t.Fatal(err)
	}
	enc, err := b.Encrypt("p4ssw0rd")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b.Decrypt(enc); err != nil || got != "p4ssw0rd" {
		t.Fatalf("Decrypt = %q, %v", got, err)
	}
	enc2, _ := b.Encrypt("p4ssw0rd")
	if enc == enc2 {
		t.Error("nonce harus acak: ciphertext sama untuk input sama")
	}

	other, _ := New("kunci-lain-yang-juga-panjangnya-lebih-dari-32")
	if _, err := other.Decrypt(enc); err == nil {
		t.Error("kunci salah seharusnya gagal")
	}
	for _, bad := range []string{"", "ENCRYPTED_AGENT_TOKEN", "v1:!!!", "v1:AAAA"} {
		if _, err := b.Decrypt(bad); err == nil {
			t.Errorf("Decrypt(%q) seharusnya gagal", bad)
		}
	}
	if _, err := New("pendek"); err == nil {
		t.Error("kunci pendek seharusnya ditolak")
	}
}
