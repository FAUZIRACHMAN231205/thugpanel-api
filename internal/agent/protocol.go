package agent

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"sync"
	"time"
)

// Protokol API <-> agent:
//
//	POST /v1/exec  body: Request (JSON)
//	X-Agent-Timestamp: detik Unix
//	X-Agent-Nonce:     string acak sekali pakai
//	X-Agent-Signature: hex(HMAC-SHA256(secret, canonical))
//
// canonical = METHOD \n PATH \n timestamp \n nonce \n hex(sha256(body)).
// Agent menolak timestamp yang selisihnya > MaxSkew dan nonce yang sudah
// pernah dipakai (anti replay).
const (
	ExecPath        = "/v1/exec"
	HeaderTimestamp = "X-Agent-Timestamp"
	HeaderNonce     = "X-Agent-Nonce"
	HeaderSignature = "X-Agent-Signature"
	MaxSkew         = 60 * time.Second
)

// Aksi yang diizinkan agent (subset dari enum provisioning_logs.action).
// Agent TIDAK menerima perintah bebas: hanya aksi ini dengan parameter yang
// lolos validasi ketat di bawah.
const (
	ActionCreateVPS     = "create_vps"
	ActionStartVPS      = "start_vps"
	ActionStopVPS       = "stop_vps"
	ActionRestartVPS    = "restart_vps"
	ActionCreateHosting = "create_hosting"
	ActionAddVhost      = "add_vhost"
	ActionRemoveVhost   = "remove_vhost"
	ActionReadCapacity  = "read_capacity"
	ActionSetPHPVersion = "set_php_version"

	// Siklus layanan Tahap 8. Berlaku untuk VPS (isi VMName) ATAU akun
	// hosting (isi Username + Domain), tidak boleh keduanya.
	ActionSuspend   = "suspend"
	ActionUnsuspend = "unsuspend"
	ActionTerminate = "terminate"
)

// Request: satu perintah ke agent. Field yang dipakai tergantung Action.
type Request struct {
	Action string `json:"action"`

	// VPS
	VMName       string `json:"vm_name,omitempty"`
	OSImage      string `json:"os_image,omitempty"`
	CPU          int    `json:"cpu,omitempty"`
	RAMMB        int    `json:"ram_mb,omitempty"`
	DiskGB       int    `json:"disk_gb,omitempty"`
	IPv4         string `json:"ipv4,omitempty"`
	SSHPort      int    `json:"ssh_port,omitempty"`
	RootPassword string `json:"root_password,omitempty"`

	// Shared hosting
	Username string `json:"username,omitempty"`
	Domain   string `json:"domain,omitempty"`
	// VhostDomains berisi domain kustom hosting yang ikut lifecycle layanan.
	VhostDomains []string `json:"vhost_domains,omitempty"`
	Shell        bool     `json:"shell,omitempty"`
	PHPVersion   string   `json:"php_version,omitempty"`
}

// Result: hasil eksekusi. Command = ringkasan perintah TANPA data rahasia
// (aman disimpan di provisioning_logs).
type Result struct {
	Command  string            `json:"command"`
	Output   string            `json:"output"`
	Capacity *CapacitySnapshot `json:"capacity,omitempty"`
}

// CapacitySnapshot adalah pengukuran host dan pool Incus saat dibaca agent.
// Angka ini hanya dipakai backend/admin; jangan kirim rincian ke katalog publik.
type CapacitySnapshot struct {
	RAMTotalBytes     uint64    `json:"ram_total_bytes"`
	RAMAvailableBytes uint64    `json:"ram_available_bytes"`
	StoragePool       string    `json:"storage_pool"`
	StorageTotalBytes uint64    `json:"storage_total_bytes"`
	StorageFreeBytes  uint64    `json:"storage_free_bytes"`
	MeasuredAt        time.Time `json:"measured_at"`
}

// OSImages: os_image (di DB) -> image Incus. Hanya image di sini yang boleh.
var OSImages = map[string]string{
	"ubuntu-24.04": "images:ubuntu/24.04",
	"debian-12":    "images:debian/12",
}

var (
	vmNameRe   = regexp.MustCompile(`^tp-vps-[0-9]{1,10}$`)
	usernameRe = regexp.MustCompile(`^u[0-9]{4,10}$`)
	domainRe   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	passwordRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
	nonceRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
)

// VMName: nama container Incus untuk sebuah service.
func VMName(serviceID uint64) string { return "tp-vps-" + strconv.FormatUint(serviceID, 10) }

// Validate memeriksa Request sesuai aksinya. Dipanggil di DUA sisi: API
// (sebelum kirim) dan agent (sebelum eksekusi).
func (r Request) Validate() error {
	bad := func(f string) error { return fmt.Errorf("parameter %s tidak valid", f) }
	switch r.Action {
	case ActionStartVPS, ActionStopVPS, ActionRestartVPS:
		if !vmNameRe.MatchString(r.VMName) {
			return bad("vm_name")
		}
	case ActionCreateVPS:
		if !vmNameRe.MatchString(r.VMName) {
			return bad("vm_name")
		}
		if _, ok := OSImages[r.OSImage]; !ok {
			return bad("os_image")
		}
		if r.CPU < 1 || r.CPU > 16 {
			return bad("cpu")
		}
		if r.RAMMB < 256 || r.RAMMB > 65536 {
			return bad("ram_mb")
		}
		if r.DiskGB < 1 || r.DiskGB > 1000 {
			return bad("disk_gb")
		}
		ip := net.ParseIP(r.IPv4)
		if ip == nil || ip.To4() == nil || !ip.IsPrivate() || ip.String() != r.IPv4 {
			return bad("ipv4")
		}
		if r.SSHPort < 1024 || r.SSHPort > 65535 {
			return bad("ssh_port")
		}
		if !passwordRe.MatchString(r.RootPassword) {
			return bad("root_password")
		}
	case ActionAddVhost, ActionRemoveVhost:
		if !usernameRe.MatchString(r.Username) {
			return bad("username")
		}
		if len(r.Domain) > 253 || !domainRe.MatchString(r.Domain) {
			return bad("domain")
		}
		if r.Action == ActionAddVhost && !validPHPVersion(r.PHPVersion) {
			return bad("php_version")
		}
	case ActionSetPHPVersion:
		if !usernameRe.MatchString(r.Username) || len(r.Domain) > 253 || !domainRe.MatchString(r.Domain) || !validPHPVersion(r.PHPVersion) {
			return bad("php_version")
		}
		seen := map[string]bool{r.Domain: true}
		if len(r.VhostDomains) > 2 {
			return bad("vhost_domains")
		}
		for _, domain := range r.VhostDomains {
			if len(domain) > 253 || !domainRe.MatchString(domain) || seen[domain] {
				return bad("vhost_domains")
			}
			seen[domain] = true
		}
	case ActionSuspend, ActionUnsuspend, ActionTerminate:
		switch {
		case r.VMName != "" && r.Username == "" && r.Domain == "":
			if !vmNameRe.MatchString(r.VMName) || len(r.VhostDomains) != 0 {
				return bad("vm_name")
			}
		case r.VMName == "" && r.Username != "":
			if !usernameRe.MatchString(r.Username) {
				return bad("username")
			}
			if len(r.Domain) > 253 || !domainRe.MatchString(r.Domain) {
				return bad("domain")
			}
			seen := map[string]bool{r.Domain: true}
			if len(r.VhostDomains) > 2 {
				return bad("vhost_domains")
			}
			for _, domain := range r.VhostDomains {
				if len(domain) > 253 || !domainRe.MatchString(domain) || seen[domain] {
					return bad("vhost_domains")
				}
				seen[domain] = true
			}
		default:
			return fmt.Errorf("aksi %s butuh vm_name (VPS) atau username+domain (hosting)", r.Action)
		}
	case ActionCreateHosting:
		if !usernameRe.MatchString(r.Username) || len(r.VhostDomains) != 0 || !validPHPVersion(r.PHPVersion) {
			return bad("username")
		}
		if len(r.Domain) > 253 || !domainRe.MatchString(r.Domain) {
			return bad("domain")
		}
	case ActionReadCapacity:
		if r.VMName != "" || r.Username != "" || r.Domain != "" || r.VhostDomains != nil || r.RootPassword != "" {
			return bad("capacity_request")
		}
	default:
		return fmt.Errorf("aksi %q tidak diizinkan", r.Action)
	}
	return nil
}

func validPHPVersion(version string) bool {
	switch version {
	case "8.2", "8.3", "8.4", "8.5":
		return true
	default:
		return false
	}
}

// ---- HMAC ----

func canonical(method, path, ts, nonce string, body []byte) []byte {
	sum := sha256.Sum256(body)
	return []byte(method + "\n" + path + "\n" + ts + "\n" + nonce + "\n" + hex.EncodeToString(sum[:]))
}

// Sign menghasilkan nilai header X-Agent-Signature.
func Sign(secret []byte, method, path, ts, nonce string, body []byte) string {
	m := hmac.New(sha256.New, secret)
	m.Write(canonical(method, path, ts, nonce, body))
	return hex.EncodeToString(m.Sum(nil))
}

var ErrUnauthorized = errors.New("tanda tangan request agent tidak valid")

// Verifier memeriksa tanda tangan + timestamp + nonce (dipakai agent).
type Verifier struct {
	Secret []byte
	Now    func() time.Time // nil = time.Now

	mu   sync.Mutex
	seen map[string]time.Time
}

func (v *Verifier) Verify(method, path, ts, nonce, sig string, body []byte) error {
	now := time.Now()
	if v.Now != nil {
		now = v.Now()
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || !nonceRe.MatchString(nonce) {
		return ErrUnauthorized
	}
	if d := now.Sub(time.Unix(sec, 0)); d > MaxSkew || d < -MaxSkew {
		return ErrUnauthorized
	}
	want := Sign(v.Secret, method, path, ts, nonce, body)
	if !hmac.Equal([]byte(want), []byte(sig)) {
		return ErrUnauthorized
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	if v.seen == nil {
		v.seen = map[string]time.Time{}
	}
	// Buang nonce lama: setelah 2x MaxSkew, timestamp-nya sendiri sudah ditolak.
	for n, t := range v.seen {
		if now.Sub(t) > 2*MaxSkew {
			delete(v.seen, n)
		}
	}
	if _, dup := v.seen[nonce]; dup {
		return ErrUnauthorized
	}
	v.seen[nonce] = now
	return nil
}
