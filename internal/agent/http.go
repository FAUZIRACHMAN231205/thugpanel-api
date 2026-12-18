package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/secretbox"
)

// HTTPClient: klien agent sungguhan (HTTP + HMAC).
type HTTPClient struct {
	Endpoint string // mis. http://10.0.0.5:8081
	Secret   []byte
	HTTP     *http.Client // nil = http.DefaultClient; batas waktu lewat ctx
}

// ExecError: agent menjawab gagal. Result tetap diisi (jika ada) supaya
// command & output bisa dicatat di provisioning_logs.
type ExecError struct {
	Status  int
	Code    string
	Message string
	Result  Result
}

func (e *ExecError) Error() string {
	return fmt.Sprintf("agent %d %s: %s", e.Status, e.Code, e.Message)
}

type envelope struct {
	Success bool    `json:"success"`
	Data    *Result `json:"data"`
	Error   *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *HTTPClient) Exec(ctx context.Context, req Request) (Result, error) {
	if err := req.Validate(); err != nil {
		return Result{}, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return Result{}, err
	}
	nb := make([]byte, 18)
	if _, err := rand.Read(nb); err != nil {
		return Result{}, err
	}
	nonce := base64.RawURLEncoding.EncodeToString(nb)
	ts := strconv.FormatInt(time.Now().Unix(), 10)

	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.Endpoint, "/")+ExecPath, bytes.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set(HeaderTimestamp, ts)
	hr.Header.Set(HeaderNonce, nonce)
	hr.Header.Set(HeaderSignature, Sign(c.Secret, http.MethodPost, ExecPath, ts, nonce, body))

	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(hr)
	if err != nil {
		return Result{}, fmt.Errorf("agent tidak dapat dihubungi: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Result{}, err
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Result{}, fmt.Errorf("respons agent tidak valid (HTTP %d)", resp.StatusCode)
	}
	var res Result
	if env.Data != nil {
		res = *env.Data
	}
	if resp.StatusCode != http.StatusOK || !env.Success {
		e := &ExecError{Status: resp.StatusCode, Result: res, Code: "UNKNOWN", Message: "gagal"}
		if env.Error != nil {
			e.Code, e.Message = env.Error.Code, env.Error.Message
		}
		return res, e
	}
	return res, nil
}

// DBProvider membaca agent_endpoint + agent_secret_encrypted dari tabel servers.
type DBProvider struct {
	DB   *sqlx.DB
	Box  *secretbox.Box
	HTTP *http.Client
}

var ErrAgentNotConfigured = errors.New("agent server belum dikonfigurasi")

func (p *DBProvider) ForServer(ctx context.Context, serverID uint) (Client, error) {
	var row struct {
		Endpoint string `db:"agent_endpoint"`
		Secret   string `db:"agent_secret_encrypted"`
		Active   bool   `db:"is_active"`
	}
	err := p.DB.GetContext(ctx, &row,
		`SELECT agent_endpoint, agent_secret_encrypted, is_active FROM servers WHERE id = ?`, serverID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: server %d tidak ada", ErrAgentNotConfigured, serverID)
	}
	if err != nil {
		return nil, err
	}
	if !row.Active {
		return nil, fmt.Errorf("%w: server %d nonaktif", ErrAgentNotConfigured, serverID)
	}
	u, err := url.Parse(row.Endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%w: agent_endpoint server %d tidak valid", ErrAgentNotConfigured, serverID)
	}
	secret, err := p.Box.Decrypt(row.Secret)
	if err != nil {
		return nil, fmt.Errorf("%w: secret server %d belum diatur (jalankan go run ./cmd/agent-secret -server %d)",
			ErrAgentNotConfigured, serverID, serverID)
	}
	return &HTTPClient{Endpoint: row.Endpoint, Secret: []byte(secret), HTTP: p.HTTP}, nil
}
