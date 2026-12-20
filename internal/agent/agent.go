// Package agent: protokol dan klien untuk daemon cmd/agent di server host.
//
// API tidak pernah menjalankan perintah sistem sendiri. Ia mengirim Request
// bertanda tangan HMAC ke agent; agent hanya mengeksekusi aksi whitelist.
package agent

import (
	"context"
	"strings"
)

type Client interface {
	Exec(ctx context.Context, req Request) (Result, error)
}

// Provider memberi Client untuk server host tertentu (tiap server punya
// agent_endpoint dan secret sendiri di tabel servers).
type Provider interface {
	ForServer(ctx context.Context, serverID uint) (Client, error)
}

// Mock: agent tiruan yang langsung sukses, untuk pengembangan lokal
// (AGENT_MODE=mock). Tetap memvalidasi request seperti agent asli.
type Mock struct{}

func (Mock) Exec(_ context.Context, req Request) (Result, error) {
	if err := req.Validate(); err != nil {
		return Result{}, err
	}
	var cmd string
	switch req.Action {
	case ActionStartVPS, ActionStopVPS, ActionRestartVPS:
		cmd = "incus " + strings.TrimSuffix(req.Action, "_vps") + " " + req.VMName
	case ActionCreateVPS:
		cmd = "incus init " + OSImages[req.OSImage] + " " + req.VMName
	case ActionCreateHosting:
		cmd = "useradd -m " + req.Username + " && php-fpm-pool " + req.Username + " " + req.PHPVersion + " && vhost " + req.Domain
	case ActionAddVhost:
		cmd = "vhost-add " + req.Username + " " + req.Domain + " php" + req.PHPVersion
	case ActionSetPHPVersion:
		cmd = "php-fpm-pool-switch " + req.Username + " " + req.PHPVersion
	case ActionRemoveVhost:
		cmd = "vhost-remove " + req.Username + " " + req.Domain
	case ActionSuspend, ActionUnsuspend, ActionTerminate:
		target := req.VMName
		if target == "" {
			target = req.Username + " " + req.Domain
		}
		cmd = req.Action + " " + target
	}
	return Result{Command: cmd, Output: "[mock] ok"}, nil
}

type MockProvider struct{}

func (MockProvider) ForServer(context.Context, uint) (Client, error) { return Mock{}, nil }
