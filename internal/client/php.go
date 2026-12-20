package client

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/provision"
)

var ErrBadPHPVersion = errors.New("versi PHP tidak didukung")
var ErrPHPNotReady = errors.New("runtime PHP belum aktif untuk layanan ini")

var phpVersions = map[string]bool{"8.2": true, "8.3": true, "8.4": true, "8.5": true}

func (c *Service) SetPHPVersion(ctx context.Context, userID, serviceID uint64, version string) (string, error) {
	if !phpVersions[version] {
		return "", ErrBadPHPVersion
	}
	tx, err := c.DB.BeginTxx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var svc struct {
		Status        string `db:"status"`
		Type          string `db:"service_type"`
		Domain        string `db:"domain"`
		Username      string `db:"system_username"`
		Previous      string `db:"php_version"`
		RuntimeStatus string `db:"php_runtime_status"`
		ServerID      uint   `db:"server_id"`
	}
	err = tx.GetContext(ctx, &svc, `SELECT status, service_type, domain, system_username, php_version, server_id
		FROM services WHERE id = ? AND user_id = ? AND status <> 'terminated' FOR UPDATE`, serviceID, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if svc.Type != "shared_hosting" {
		return "", ErrNotHosting
	}
	if svc.Status != "active" {
		return "", ErrNotActive
	}
	var domains []string
	if err := tx.SelectContext(ctx, &domains, `SELECT domain FROM service_domains WHERE service_id = ? AND status = 'active' ORDER BY id`, serviceID); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var res agent.Result
	cl, agentErr := c.Agents.ForServer(ctx, svc.ServerID)
	if agentErr == nil {
		res, agentErr = cl.Exec(ctx, agent.Request{Action: agent.ActionSetPHPVersion, Username: svc.Username,
			Domain: svc.Domain, VhostDomains: domains, PHPVersion: version})
	}
	output := res.Output
	if agentErr != nil {
		output = strings.TrimSpace(output + "\nERROR: " + agentErr.Error())
	}
	logCtx, cancelLog := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelLog()
	if err := provision.InsertLog(logCtx, c.DB, serviceID, agent.ActionSetPHPVersion, res.Command, output, agentErr == nil); err != nil {
		return "", err
	}
	if agentErr != nil {
		if svc.RuntimeStatus != "active" {
			_, _ = tx.ExecContext(ctx, `UPDATE services SET php_runtime_status = 'failed' WHERE id = ? AND user_id = ?`, serviceID, userID)
			_ = tx.Commit()
		}
		return "", fmt.Errorf("%w: %v", ErrAgentFailed, agentErr)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE services SET php_version = ?, php_runtime_status = 'active' WHERE id = ? AND user_id = ?`, version, serviceID, userID); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return version, nil
}
