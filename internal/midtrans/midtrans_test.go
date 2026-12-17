package midtrans

import (
	"crypto/sha512"
	"encoding/hex"
	"testing"
)

func TestVerifySignature(t *testing.T) {
	c := &Client{ServerKey: "SB-Mid-server-LAIN", SignatureKey: "SIG-SECRET-TEST"}
	sum := sha512.Sum512([]byte("INV-202612-0001-ab12" + "200" + "50000.00" + "SIG-SECRET-TEST"))
	good := hex.EncodeToString(sum[:])

	if !c.VerifySignature("INV-202612-0001-ab12", "200", "50000.00", good) {
		t.Fatal("signature benar ditolak")
	}
	if c.VerifySignature("INV-202612-0001-ab12", "200", "50000", good) {
		t.Fatal("gross_amount beda format seharusnya ditolak")
	}
	if c.VerifySignature("INV-202612-0001-ab12", "200", "1.00", good) {
		t.Fatal("nominal diubah seharusnya ditolak")
	}
	if (&Client{ServerKey: "SIG-SECRET-TEST"}).VerifySignature("INV-202612-0001-ab12", "200", "50000.00", good) {
		t.Fatal("tanpa signature key harus selalu ditolak (server key tidak dipakai lagi)")
	}
}

func TestDecide(t *testing.T) {
	cases := []struct {
		tx, fraud string
		want      Outcome
	}{
		{"settlement", "", OutcomeSuccess},
		{"settlement", "accept", OutcomeSuccess},
		{"capture", "accept", OutcomeSuccess},
		{"capture", "deny", OutcomeFailed},
		{"capture", "challenge", OutcomePending},
		{"pending", "", OutcomePending},
		{"deny", "", OutcomeFailed},
		{"cancel", "", OutcomeFailed},
		{"failure", "", OutcomeFailed},
		{"expire", "", OutcomeExpired},
		{"refund", "", OutcomeRefunded},
		{"aneh", "", OutcomeIgnore},
	}
	for _, c := range cases {
		if got := Decide(c.tx, c.fraud); got != c.want {
			t.Errorf("Decide(%q,%q) = %v, want %v", c.tx, c.fraud, got, c.want)
		}
	}
}
