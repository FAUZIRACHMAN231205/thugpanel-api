package product

import (
	"reflect"
	"testing"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/repository"
)

func TestFeaturesVPS(t *testing.T) {
	got := Features("vps", Specs{CPUCores: 2, RAMMB: 1536, DiskGB: 40, BandwidthGB: 500, ShellAccess: true})
	want := []string{"2 vCPU", "1.5 GB RAM", "40 GB Disk", "500 GB Bandwidth", "Akses root", "Web Terminal"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestFeaturesHosting(t *testing.T) {
	got := Features("shared_hosting", Specs{CPUCores: 2, RAMMB: 2048, DiskGB: 40, BandwidthGB: 500, MaxDatabases: 3, MaxDomains: 2})
	want := []string{"2 vCPU", "2 GB RAM", "40 GB Disk", "500 GB Bandwidth", "3 Database MySQL", "2 Domain"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAvailableSlots(t *testing.T) {
	cases := []struct{ max, used, want int }{{2, 0, 2}, {2, 2, 0}, {1, 3, 0}}
	for _, c := range cases {
		p := FromRow(repository.ProductRow{Type: "vps", MaxSlots: c.max, UsedSlots: c.used})
		if p.AvailableSlots != c.want || p.IsAvailable != (c.want > 0) {
			t.Errorf("max=%d used=%d: got %d/%v", c.max, c.used, p.AvailableSlots, p.IsAvailable)
		}
	}
}
