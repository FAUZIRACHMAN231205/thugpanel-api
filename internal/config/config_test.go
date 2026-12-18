package config

import "testing"

func TestParseIPRange(t *testing.T) {
	ips, err := ParseIPRange("10.10.10.101-10.10.10.103")
	if err != nil || len(ips) != 3 || ips[0] != "10.10.10.101" || ips[2] != "10.10.10.103" {
		t.Fatalf("got %v, %v", ips, err)
	}
	for _, bad := range []string{"", "10.10.10.1", "8.8.8.1-8.8.8.5", "10.10.10.9-10.10.10.1", "10.10.10.1-10.10.11.5", "10.10.10.0-10.10.10.5"} {
		if _, err := ParseIPRange(bad); err == nil {
			t.Errorf("%q seharusnya ditolak", bad)
		}
	}
}

func TestParsePortRange(t *testing.T) {
	if lo, hi, err := ParsePortRange("2201-2299"); err != nil || lo != 2201 || hi != 2299 {
		t.Fatalf("got %d %d %v", lo, hi, err)
	}
	for _, bad := range []string{"22-80", "3000-2000", "abc", "2201"} {
		if _, _, err := ParsePortRange(bad); err == nil {
			t.Errorf("%q seharusnya ditolak", bad)
		}
	}
}
