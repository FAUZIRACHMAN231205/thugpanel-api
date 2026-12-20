package capacity

import (
	"testing"
	"time"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
)

func TestSupportsRequiresFreshRAMAndStorageHeadroom(t *testing.T) {
	now := time.Now().UTC()
	base := &agent.CapacitySnapshot{
		RAMTotalBytes: 8 << 30, RAMAvailableBytes: 4 << 30,
		StoragePool: "default", StorageTotalBytes: 512 << 30, StorageFreeBytes: 100 << 30,
		MeasuredAt: now,
	}
	if ok, reason := Supports(base, now, 1536, 40, 2048, 50); !ok || reason != ReasonAvailable {
		t.Fatalf("expected sufficient capacity, got %v (%s)", ok, reason)
	}
	insufficientRAM := *base
	insufficientRAM.RAMAvailableBytes = 3 << 30 // below 1.5 + 2 GiB
	if ok, reason := Supports(&insufficientRAM, now, 1536, 40, 2048, 50); ok || reason != ReasonInsufficient {
		t.Fatalf("expected RAM rejection, got %v (%s)", ok, reason)
	}
	insufficientDisk := *base
	insufficientDisk.StorageFreeBytes = 89 << 30 // below 40 + 50 GiB
	if ok, reason := Supports(&insufficientDisk, now, 1536, 40, 2048, 50); ok || reason != ReasonInsufficient {
		t.Fatalf("expected disk rejection, got %v (%s)", ok, reason)
	}
	stale := *base
	stale.MeasuredAt = now.Add(-MaxMeasurementAge - time.Second)
	if ok, reason := Supports(&stale, now, 1536, 40, 2048, 50); ok || reason != ReasonUnknown {
		t.Fatalf("expected stale measurement rejection, got %v (%s)", ok, reason)
	}
	if ok, reason := Supports(nil, now, 1536, 40, 2048, 50); ok || reason != ReasonUnknown {
		t.Fatalf("expected missing measurement rejection, got %v (%s)", ok, reason)
	}
}

func TestSupportsBoundaryAndInvalidMeasurements(t *testing.T) {
	now := time.Now().UTC()
	needRAM := uint64(1536+2048) << 20
	needDisk := uint64(40+50) << 30
	base := agent.CapacitySnapshot{
		RAMTotalBytes: needRAM, RAMAvailableBytes: needRAM,
		StoragePool: "vps-pool", StorageTotalBytes: needDisk, StorageFreeBytes: needDisk,
		MeasuredAt: now,
	}
	if ok, reason := Supports(&base, now, 1536, 40, 2048, 50); !ok || reason != ReasonAvailable {
		t.Fatalf("exact package + reserve boundary should pass, got %v (%s)", ok, reason)
	}

	cases := []struct {
		name   string
		mutate func(*agent.CapacitySnapshot)
		want   string
	}{
		{"expired measurement", func(s *agent.CapacitySnapshot) { s.MeasuredAt = now.Add(-MaxMeasurementAge - time.Nanosecond) }, ReasonUnknown},
		{"future measurement", func(s *agent.CapacitySnapshot) { s.MeasuredAt = now.Add(time.Nanosecond) }, ReasonUnknown},
		{"missing timestamp", func(s *agent.CapacitySnapshot) { s.MeasuredAt = time.Time{} }, ReasonUnknown},
		{"zero available RAM", func(s *agent.CapacitySnapshot) { s.RAMAvailableBytes = 0 }, ReasonUnknown},
		{"zero free storage", func(s *agent.CapacitySnapshot) { s.StorageFreeBytes = 0 }, ReasonUnknown},
		{"available exceeds total RAM", func(s *agent.CapacitySnapshot) { s.RAMAvailableBytes++ }, ReasonUnknown},
		{"free exceeds total storage", func(s *agent.CapacitySnapshot) { s.StorageFreeBytes++ }, ReasonUnknown},
		{"just short RAM", func(s *agent.CapacitySnapshot) { s.RAMAvailableBytes-- }, ReasonInsufficient},
		{"just short storage", func(s *agent.CapacitySnapshot) { s.StorageFreeBytes-- }, ReasonInsufficient},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := base
			tc.mutate(&snapshot)
			ok, reason := Supports(&snapshot, now, 1536, 40, 2048, 50)
			if ok || reason != tc.want {
				t.Fatalf("got %v (%s), want unavailable (%s)", ok, reason, tc.want)
			}
		})
	}
}

func TestSupportsRejectsOverflowingRequirements(t *testing.T) {
	now := time.Now().UTC()
	snapshot := &agent.CapacitySnapshot{
		RAMTotalBytes: 8 << 30, RAMAvailableBytes: 4 << 30,
		StorageTotalBytes: 512 << 30, StorageFreeBytes: 100 << 30,
		MeasuredAt: now,
	}
	cases := []struct{ ram, disk, reserveRAM, reserveDisk uint64 }{
		{ram: 1, reserveRAM: ^uint64(0)},
		{ram: ^uint64(0), reserveRAM: 1},
		{disk: 1, reserveDisk: ^uint64(0)},
		{disk: ^uint64(0), reserveDisk: 1},
	}
	for _, tc := range cases {
		if ok, reason := Supports(snapshot, now, tc.ram, tc.disk, tc.reserveRAM, tc.reserveDisk); ok || reason != ReasonUnknown {
			t.Fatalf("overflowing request must fail closed, got %v (%s) for %+v", ok, reason, tc)
		}
	}
}
