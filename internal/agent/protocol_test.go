package agent

import (
	"strconv"
	"testing"
	"time"
)

func validVPS() Request {
	return Request{Action: ActionCreateVPS, VMName: "tp-vps-7", OSImage: "ubuntu-24.04", CPU: 2, RAMMB: 1536,
		DiskGB: 40, IPv4: "10.10.10.101", SSHPort: 2201, RootPassword: "AbcdEfgh_1234567"}
}

func TestValidate(t *testing.T) {
	ok := []Request{
		validVPS(),
		{Action: ActionStartVPS, VMName: "tp-vps-1"},
		{Action: ActionCreateHosting, Username: "u1003", Domain: "toko-budi.thugpanel.test", Shell: true, PHPVersion: "8.2"},
		{Action: ActionAddVhost, Username: "u1003", Domain: "shop.example.test", PHPVersion: "8.5"},
		{Action: ActionSetPHPVersion, Username: "u1003", Domain: "toko-budi.thugpanel.test", VhostDomains: []string{"shop.example.test"}, PHPVersion: "8.5"},
	}
	for _, r := range ok {
		if err := r.Validate(); err != nil {
			t.Errorf("%s seharusnya valid: %v", r.Action, err)
		}
	}
	mut := func(f func(*Request)) Request { r := validVPS(); f(&r); return r }
	bad := []Request{
		{Action: "rm_rf"},
		{Action: ActionStopVPS, VMName: "tp-vps-1; reboot"},
		{Action: ActionStopVPS, VMName: "other-vm"},
		mut(func(r *Request) { r.OSImage = "alpine" }),
		mut(func(r *Request) { r.IPv4 = "8.8.8.8" }),
		mut(func(r *Request) { r.IPv4 = "10.0.0.1/24" }),
		mut(func(r *Request) { r.SSHPort = 22 }),
		mut(func(r *Request) { r.RootPassword = "pendek" }),
		mut(func(r *Request) { r.RootPassword = "abc'def\"ghi;jklmnop" }),
		mut(func(r *Request) { r.CPU = 0 }),
		{Action: ActionCreateHosting, Username: "root", Domain: "a.test"},
		{Action: ActionCreateHosting, Username: "u1003", Domain: "a.test;\nserver{"},
		{Action: ActionCreateHosting, Username: "u1003", Domain: "../etc/passwd"},
		{Action: ActionCreateHosting, Username: "u1003", Domain: "localhost"},
		{Action: ActionSetPHPVersion, Username: "u1003", Domain: "a.test", PHPVersion: "9.0"},
	}
	for i, r := range bad {
		if err := r.Validate(); err == nil {
			t.Errorf("kasus %d (%s) seharusnya ditolak", i, r.Action)
		}
	}
}

func TestVerifier(t *testing.T) {
	secret := []byte("rahasia-agent-yang-panjangnya-32-karakter")
	now := time.Unix(1_800_000_000, 0)
	v := &Verifier{Secret: secret, Now: func() time.Time { return now }}
	body := []byte(`{"action":"start_vps","vm_name":"tp-vps-1"}`)
	ts := strconv.FormatInt(now.Unix(), 10)
	nonce := "nonce-acak-0123456789"
	sig := Sign(secret, "POST", ExecPath, ts, nonce, body)

	if err := v.Verify("POST", ExecPath, ts, nonce, sig, body); err != nil {
		t.Fatalf("request sah ditolak: %v", err)
	}
	if err := v.Verify("POST", ExecPath, ts, nonce, sig, body); err == nil {
		t.Error("replay (nonce sama) seharusnya ditolak")
	}

	n2 := "nonce-acak-lain-98765"
	sig2 := Sign(secret, "POST", ExecPath, ts, n2, body)
	if err := v.Verify("POST", ExecPath, ts, n2, sig2, []byte(`{"action":"stop_vps","vm_name":"tp-vps-1"}`)); err == nil {
		t.Error("body diubah seharusnya ditolak")
	}
	if err := v.Verify("POST", ExecPath, ts, n2, Sign([]byte("secret-lain-yang-juga-panjang-sekali!!"), "POST", ExecPath, ts, n2, body), body); err == nil {
		t.Error("secret salah seharusnya ditolak")
	}
	old := strconv.FormatInt(now.Add(-2*time.Minute).Unix(), 10)
	if err := v.Verify("POST", ExecPath, old, n2, Sign(secret, "POST", ExecPath, old, n2, body), body); err == nil {
		t.Error("timestamp lama seharusnya ditolak")
	}
	if err := v.Verify("POST", ExecPath, ts, n2, sig2, body); err != nil {
		t.Errorf("nonce yang belum pernah sukses seharusnya masih boleh: %v", err)
	}
}
