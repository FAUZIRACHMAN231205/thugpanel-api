// Package product mengubah baris DB produk menjadi bentuk respons API.
package product

import (
	"fmt"
	"strconv"
	"time"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/capacity"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/repository"
)

type Specs struct {
	CPUCores     uint8 `json:"cpu_cores"`
	RAMMB        uint  `json:"ram_mb"`
	DiskGB       uint  `json:"disk_gb"`
	BandwidthGB  uint  `json:"bandwidth_gb"`
	MaxDatabases uint8 `json:"max_databases"`
	MaxDomains   uint8 `json:"max_domains"`
	ShellAccess  bool  `json:"shell_access"`
}

type Product struct {
	ID                 uint     `json:"id"`
	Type               string   `json:"type"` // "vps" | "shared_hosting"
	Name               string   `json:"name"`
	PriceMonthly       float64  `json:"price_monthly"`
	Specs              Specs    `json:"specs"`
	Features           []string `json:"features"`
	AvailableSlots     int      `json:"available_slots"`
	IsAvailable        bool     `json:"is_available"`
	AvailabilityReason string   `json:"availability_reason,omitempty"`
}

// FromRow membangun Product dari baris DB dan kapasitas yang baru dibaca agent.
func FromRow(r repository.ProductRow, snapshot *agent.CapacitySnapshot) Product {
	available := r.MaxSlots - r.UsedSlots
	if available < 0 {
		available = 0 // bisa terjadi kalau admin menurunkan kuota setelah ada layanan
	}
	specs := Specs{
		CPUCores:     r.CPUCores,
		RAMMB:        r.RAMMB,
		DiskGB:       r.DiskGB,
		BandwidthGB:  r.BandwidthGB,
		MaxDatabases: r.MaxDatabases,
		MaxDomains:   r.MaxDomains,
		ShellAccess:  r.ShellAccess,
	}
	out := Product{
		ID:                 r.ID,
		Type:               r.Type,
		Name:               r.Name,
		PriceMonthly:       r.PriceMonthly,
		Specs:              specs,
		Features:           Features(r.Type, specs),
		AvailableSlots:     available,
		IsAvailable:        available > 0,
		AvailabilityReason: capacity.ReasonAvailable,
	}
	if available == 0 {
		out.AvailabilityReason = capacity.ReasonNoSlot
	}
	if r.Type == "vps" {
		if available == 0 {
			out.AvailabilityReason = capacity.ReasonNoSlot
		} else {
			ok, reason := capacity.Supports(snapshot, time.Now(), uint64(r.RAMMB), uint64(r.DiskGB),
				uint64(r.VPSRAMReserveMB), uint64(r.VPSStorageReserveGB))
			if !ok {
				out.AvailableSlots = 0
				out.IsAvailable = false
				out.AvailabilityReason = reason
			}
		}
	}
	return out
}

// Features membuat daftar fitur siap tampil dari kolom spesifikasi.
// Tidak ada tabel features; semua diturunkan dari kolom products.
func Features(productType string, s Specs) []string {
	f := []string{
		fmt.Sprintf("%d vCPU", s.CPUCores),
		formatRAM(s.RAMMB) + " RAM",
		fmt.Sprintf("%d GB Disk", s.DiskGB),
		fmt.Sprintf("%d GB Bandwidth", s.BandwidthGB),
	}
	if productType == "shared_hosting" {
		if s.MaxDatabases > 0 {
			f = append(f, fmt.Sprintf("%d Database MySQL", s.MaxDatabases))
		}
		if s.MaxDomains > 0 {
			f = append(f, fmt.Sprintf("%d Domain", s.MaxDomains))
		}
	}
	if productType == "vps" {
		f = append(f, "Akses root")
	}
	if s.ShellAccess {
		f = append(f, "Web Terminal")
	}
	return f
}

// formatRAM: 1536 -> "1.5 GB", 2048 -> "2 GB", 512 -> "512 MB".
func formatRAM(mb uint) string {
	if mb < 1024 {
		return fmt.Sprintf("%d MB", mb)
	}
	return strconv.FormatFloat(float64(mb)/1024, 'f', -1, 64) + " GB"
}
