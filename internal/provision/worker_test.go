package provision

import "testing"

func TestFirstFree(t *testing.T) {
	pool := []string{"10.10.10.101", "10.10.10.102"}
	ip, port := FirstFree(pool, map[string]bool{"10.10.10.101": true}, 2201, 2203, map[int]bool{2201: true, 2202: true})
	if ip != "10.10.10.102" || port != 2203 {
		t.Fatalf("got %s %d", ip, port)
	}
	ip, port = FirstFree(pool, map[string]bool{"10.10.10.101": true, "10.10.10.102": true}, 2201, 2201, map[int]bool{2201: true})
	if ip != "" || port != 0 {
		t.Fatalf("pool habis: got %s %d", ip, port)
	}
}

func TestOSImageFor(t *testing.T) {
	cases := map[string]string{
		"VPS Debian 12 Bookworm": "debian-12",
		"VPS Ubuntu 24.04 LTS":   "ubuntu-24.04",
		"VPS Hemat":              "ubuntu-24.04",
	}
	for in, want := range cases {
		if got := OSImageFor(in); got != want {
			t.Errorf("OSImageFor(%q) = %q, want %q", in, got, want)
		}
	}
}
