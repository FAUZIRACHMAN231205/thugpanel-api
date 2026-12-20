// Package capacity menguji apakah host masih memiliki headroom yang disepakati
// untuk satu paket VPS. Tidak ada snapshot atau pengukuran yang valid berarti
// kapasitas tidak diketahui dan VPS harus ditolak sementara.
package capacity

import (
	"math"
	"time"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
)

const MaxMeasurementAge = 30 * time.Second

const (
	ReasonAvailable    = "available"
	ReasonNoSlot       = "no_slot"
	ReasonUnknown      = "capacity_unknown"
	ReasonInsufficient = "capacity_insufficient"
)

// Supports memerlukan ruang paket ditambah cadangan host. MemAvailable sudah
// memperhitungkan penggunaan RAM saat ini; storage_free berasal dari pool
// Incus yang benar-benar dipakai untuk membuat root disk VPS.
func Supports(snapshot *agent.CapacitySnapshot, now time.Time, ramMB, diskGB, reserveRAMMB, reserveDiskGB uint64) (bool, string) {
	if snapshot == nil || snapshot.MeasuredAt.IsZero() || now.Before(snapshot.MeasuredAt) ||
		now.Sub(snapshot.MeasuredAt) > MaxMeasurementAge || snapshot.RAMAvailableBytes == 0 || snapshot.StorageFreeBytes == 0 {
		return false, ReasonUnknown
	}
	if snapshot.RAMTotalBytes < snapshot.RAMAvailableBytes || snapshot.StorageTotalBytes < snapshot.StorageFreeBytes {
		return false, ReasonUnknown
	}
	maxRAMMB := uint64(math.MaxUint64 >> 20)
	maxDiskGB := uint64(math.MaxUint64 >> 30)
	if reserveRAMMB > maxRAMMB || ramMB > maxRAMMB-reserveRAMMB ||
		reserveDiskGB > maxDiskGB || diskGB > maxDiskGB-reserveDiskGB {
		return false, ReasonUnknown
	}
	needRAM := (ramMB + reserveRAMMB) << 20
	needDisk := (diskGB + reserveDiskGB) << 30
	if snapshot.RAMAvailableBytes < needRAM || snapshot.StorageFreeBytes < needDisk {
		return false, ReasonInsufficient
	}
	return true, ReasonAvailable
}
