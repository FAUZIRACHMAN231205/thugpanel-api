// Package agent: klien untuk daemon cmd/agent di server host.
//
// Tahap 6 baru memakai Mock (selalu sukses). Di tahap 8 Mock diganti klien
// HTTP + HMAC ke cmd/agent yang menjalankan perintah Incus/Linux sungguhan.
package agent

import (
	"context"
	"fmt"
)

// Aksi yang diizinkan (whitelist, sama dengan enum provisioning_logs.action).
const (
	ActionStartVPS   = "start_vps"
	ActionStopVPS    = "stop_vps"
	ActionRestartVPS = "restart_vps"
)

type Result struct {
	Command string // ringkasan perintah tanpa data rahasia (untuk provisioning_logs)
	Output  string
}

type Client interface {
	// VPSPower menjalankan start/stop/restart untuk container VPS.
	VPSPower(ctx context.Context, action, vmName string) (Result, error)
}

// Mock: agent tiruan yang langsung sukses, untuk pengembangan lokal.
type Mock struct{}

func (Mock) VPSPower(_ context.Context, action, vmName string) (Result, error) {
	verb := map[string]string{ActionStartVPS: "start", ActionStopVPS: "stop", ActionRestartVPS: "restart"}[action]
	if verb == "" {
		return Result{}, fmt.Errorf("aksi %q tidak diizinkan", action)
	}
	return Result{Command: "incus " + verb + " " + vmName, Output: "[mock] ok"}, nil
}
