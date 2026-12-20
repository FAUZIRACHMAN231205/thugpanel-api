package product

import (
	"reflect"
	"testing"
	"time"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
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
		p := FromRow(repository.ProductRow{Type: "shared_hosting", MaxSlots: c.max, UsedSlots: c.used}, nil)
		if p.AvailableSlots != c.want || p.IsAvailable != (c.want > 0) {
			t.Errorf("max=%d used=%d: got %d/%v", c.max, c.used, p.AvailableSlots, p.IsAvailable)
		}
	}
}

func TestVPSUnavailableWithoutFreshCapacity(t *testing.T) {
	row := repository.ProductRow{Type: "vps", MaxSlots: 1, RAMMB: 1536, DiskGB: 40, VPSRAMReserveMB: 2048, VPSStorageReserveGB: 50}
	p := FromRow(row, nil)
	if p.IsAvailable || p.AvailableSlots != 0 || p.AvailabilityReason != "capacity_unknown" {
		t.Fatalf("missing capacity must fail closed: %+v", p)
	}
	snapshot := &agent.CapacitySnapshot{RAMTotalBytes: 8 << 30, RAMAvailableBytes: 4 << 30,
		StorageTotalBytes: 512 << 30, StorageFreeBytes: 100 << 30, MeasuredAt: time.Now()}
	p = FromRow(row, snapshot)
	if !p.IsAvailable || p.AvailableSlots != 1 {
		t.Fatalf("fresh sufficient capacity should permit one VPS: %+v", p)
	}
}

func TestVPSAvailabilityReasonsAndSingleSlot(t *testing.T) {
	now := time.Now()
	row := repository.ProductRow{Type: "vps", MaxSlots: 1, RAMMB: 1536, DiskGB: 40, VPSRAMReserveMB: 2048, VPSStorageReserveGB: 50}
	sufficient := &agent.CapacitySnapshot{RAMTotalBytes: 8 << 30, RAMAvailableBytes: 4 << 30,
		StorageTotalBytes: 512 << 30, StorageFreeBytes: 100 << 30, MeasuredAt: now}

	full := row
	full.UsedSlots = 1
	if p := FromRow(full, sufficient); p.IsAvailable || p.AvailableSlots != 0 || p.AvailabilityReason != "no_slot" {
		t.Fatalf("occupied VPS slot must hide package: %+v", p)
	}

	insufficient := *sufficient
	insufficient.StorageFreeBytes = 89 << 30
	if p := FromRow(row, &insufficient); p.IsAvailable || p.AvailableSlots != 0 || p.AvailabilityReason != "capacity_insufficient" {
		t.Fatalf("insufficient pool space must hide package: %+v", p)
	}

	hosting := FromRow(repository.ProductRow{Type: "shared_hosting", MaxSlots: 1, RAMMB: 2048, DiskGB: 40}, nil)
	if !hosting.IsAvailable || hosting.AvailableSlots != 1 {
		t.Fatalf("unknown VPS capacity must not hide an available shared host slot: %+v", hosting)
	}
}
