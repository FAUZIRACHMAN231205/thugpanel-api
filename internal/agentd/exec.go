// Package agentd: isi daemon cmd/agent yang berjalan (sebagai root) di
// server host Rocky Linux + Incus.
//
// Prinsip keamanan:
//   - Hanya aksi whitelist (agent.Request.Validate) yang dieksekusi.
//   - Perintah dijalankan lewat exec (argv), BUKAN lewat shell, jadi
//     parameter tidak bisa menyisipkan perintah lain.
//   - Password dikirim lewat stdin, tidak pernah muncul di argv/log.
package agentd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
)

// Runner menjalankan satu program. stdin boleh kosong.
type Runner interface {
	Run(ctx context.Context, stdin string, name string, args ...string) (string, error)
}

// ExecRunner: menjalankan program sungguhan (tanpa shell).
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, stdin, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

// DryRunner: hanya mencatat perintah (AGENT_DRY_RUN=true), untuk uji coba
// di laptop tanpa Incus.
type DryRunner struct{}

func (DryRunner) Run(_ context.Context, _ string, name string, args ...string) (string, error) {
	log.Printf("[dry-run] %s %s", name, strings.Join(args, " "))
	return "[dry-run]\n", nil
}

type Executor struct {
	Run          Runner
	Incus        string     // path program incus, default "incus"
	NginxConfDir string     // default /etc/nginx/conf.d
	HomeBase     string     // default /home
	VPSSubnet    *net.IPNet // IP VPS wajib di subnet ini (nil = semua IP privat)
	SSHPortMin   int        // 0 = tanpa batas tambahan
	SSHPortMax   int
	SELinux      bool // jalankan chcon untuk public_html (Rocky Linux)
	DryRun       bool // jangan tulis file

	// Untuk tes; nil = os.WriteFile / os.Remove / os.Rename / os.Stat / time.Sleep.
	WriteFile  func(path string, data []byte, perm os.FileMode) error
	RemoveFile func(path string) error
	RenameFile func(from, to string) error
	Exists     func(path string) bool
	Sleep      func(time.Duration)

	mu sync.Mutex // satu aksi dalam satu waktu: cukup untuk 2 VPS + 50 hosting
}

func (e *Executor) incus() string {
	if e.Incus == "" {
		return "incus"
	}
	return e.Incus
}

// step mengumpulkan output tiap perintah untuk Result.
type step struct {
	e   *Executor
	ctx context.Context
	cmd []string
	out strings.Builder
}

func (s *step) run(stdin string, name string, args ...string) error {
	line := name + " " + strings.Join(args, " ")
	s.cmd = append(s.cmd, line)
	out, err := s.e.Run.Run(s.ctx, stdin, name, args...)
	s.out.WriteString("$ " + line + "\n" + out)
	if err != nil {
		return fmt.Errorf("%s: %w", line, err)
	}
	return nil
}

func (s *step) result() agent.Result {
	cmd := strings.Join(s.cmd, " && ")
	if len(cmd) > 255 {
		cmd = cmd[:252] + "..."
	}
	out := s.out.String()
	if len(out) > 16000 {
		out = "...\n" + out[len(out)-16000:]
	}
	return agent.Result{Command: cmd, Output: out}
}

// Do menjalankan satu Request yang SUDAH divalidasi ulang di sini.
func (e *Executor) Do(ctx context.Context, req agent.Request) (agent.Result, error) {
	if err := req.Validate(); err != nil {
		return agent.Result{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	s := &step{e: e, ctx: ctx}
	var err error
	switch req.Action {
	case agent.ActionStartVPS:
		err = s.run("", e.incus(), "start", req.VMName)
	case agent.ActionStopVPS:
		err = e.stop(s, "stop", req.VMName)
	case agent.ActionRestartVPS:
		err = e.stop(s, "restart", req.VMName)
	case agent.ActionCreateVPS:
		err = e.createVPS(s, req)
	case agent.ActionCreateHosting:
		err = e.createHosting(s, req)
	case agent.ActionSuspend, agent.ActionUnsuspend, agent.ActionTerminate:
		if req.VMName != "" {
			err = e.lifecycleVPS(s, req.Action, req.VMName)
		} else {
			err = e.lifecycleHosting(s, req.Action, req.Username, req.Domain)
		}
	}
	return s.result(), err
}

// stop/restart dengan batas waktu 30 detik, lalu paksa jika VPS tidak merespons.
func (e *Executor) stop(s *step, verb, vm string) error {
	if err := s.run("", e.incus(), verb, vm, "--timeout", "30"); err == nil {
		return nil
	}
	return s.run("", e.incus(), verb, vm, "--force")
}

const sshdDropIn = "mkdir -p /etc/ssh/sshd_config.d && " +
	"printf 'PermitRootLogin yes\\nPasswordAuthentication yes\\n' > /etc/ssh/sshd_config.d/10-thugpanel.conf && " +
	"(systemctl restart ssh || systemctl restart sshd)"

func (e *Executor) createVPS(s *step, r agent.Request) error {
	ip := net.ParseIP(r.IPv4)
	if e.VPSSubnet != nil && !e.VPSSubnet.Contains(ip) {
		return fmt.Errorf("ipv4 %s di luar subnet %s", r.IPv4, e.VPSSubnet)
	}
	if e.SSHPortMin > 0 && (r.SSHPort < e.SSHPortMin || r.SSHPort > e.SSHPortMax) {
		return fmt.Errorf("ssh_port %d di luar rentang %d-%d", r.SSHPort, e.SSHPortMin, e.SSHPortMax)
	}
	in := e.incus()
	vm := r.VMName

	// 1. Buat container (belum jalan) dengan batas sumber daya paket.
	if err := s.run("", in, "init", agent.OSImages[r.OSImage], vm,
		"-c", "limits.cpu="+strconv.Itoa(r.CPU),
		"-c", "limits.memory="+strconv.Itoa(r.RAMMB)+"MiB",
		"-d", "root,size="+strconv.Itoa(r.DiskGB)+"GiB"); err != nil {
		return err // gagal di langkah pertama: tidak ada yang perlu dibersihkan
	}
	err := func() error {
		// 2. IP statis di bridge Incus + port forward SSH dari IP publik host.
		if err := s.run("", in, "config", "device", "override", vm, "eth0", "ipv4.address="+r.IPv4); err != nil {
			return err
		}
		if err := s.run("", in, "config", "device", "add", vm, "ssh", "proxy",
			"listen=tcp:0.0.0.0:"+strconv.Itoa(r.SSHPort), "connect=tcp:127.0.0.1:22"); err != nil {
			return err
		}
		if err := s.run("", in, "start", vm); err != nil {
			return err
		}
		// 3. Tunggu jaringan container siap (apt-get update sukses).
		var lastErr error
		for i := 0; i < 30; i++ {
			if lastErr = s.run("", in, "exec", vm, "--", "apt-get", "update", "-q"); lastErr == nil {
				break
			}
			e.sleep(2 * time.Second)
		}
		if lastErr != nil {
			return lastErr
		}
		// 4. SSH server + password root (lewat stdin, tidak masuk log).
		if err := s.run("", in, "exec", vm, "--", "env", "DEBIAN_FRONTEND=noninteractive",
			"apt-get", "install", "-y", "-q", "openssh-server"); err != nil {
			return err
		}
		if err := s.run("root:"+r.RootPassword+"\n", in, "exec", vm, "--", "chpasswd"); err != nil {
			return err
		}
		return s.run("", in, "exec", vm, "--", "sh", "-c", sshdDropIn)
	}()
	if err != nil {
		// Bersihkan container setengah jadi supaya bisa dicoba ulang.
		_ = s.run("", in, "delete", vm, "--force")
	}
	return err
}

func (e *Executor) sleep(d time.Duration) {
	if e.Sleep != nil {
		e.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (e *Executor) writeFile(path string, data []byte, perm os.FileMode) error {
	if e.DryRun {
		log.Printf("[dry-run] tulis %s (%d byte)", path, len(data))
		return nil
	}
	if e.WriteFile != nil {
		return e.WriteFile(path, data, perm)
	}
	// O_EXCL: jangan pernah menimpa file yang sudah ada.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (e *Executor) removeFile(path string) {
	if e.DryRun {
		return
	}
	if e.RemoveFile != nil {
		_ = e.RemoveFile(path)
		return
	}
	_ = os.Remove(path)
}

// NginxVhost: konfigurasi situs statis milik satu akun hosting. Semua nilai
// sudah lolos regex ketat (domain, username), jadi aman disisipkan.
func NginxVhost(domain, root string) string {
	return `# Dibuat oleh thugpanel-agent. Jangan diedit manual.
server {
    listen 80;
    listen [::]:80;
    server_name ` + domain + `;
    root ` + root + `;
    index index.html index.htm;

    access_log /var/log/nginx/` + domain + `.access.log;
    error_log  /var/log/nginx/` + domain + `.error.log;

    location / {
        try_files $uri $uri/ =404;
    }
    location ~ /\. {
        deny all;
    }
}
`
}

const welcomePage = `<!doctype html>
<html lang="id"><head><meta charset="utf-8"><title>Situs baru</title></head>
<body><h1>Hosting aktif</h1><p>Unggah file situs Anda ke folder public_html.</p></body></html>
`

func (e *Executor) createHosting(s *step, r agent.Request) error {
	base := e.HomeBase
	if base == "" {
		base = "/home"
	}
	confDir := e.NginxConfDir
	if confDir == "" {
		confDir = "/etc/nginx/conf.d"
	}
	home := filepath.ToSlash(filepath.Join(base, r.Username))
	web := home + "/public_html"
	conf := filepath.ToSlash(filepath.Join(confDir, r.Domain+".conf"))
	shell := "/sbin/nologin"
	if r.Shell {
		shell = "/bin/bash"
	}

	if err := s.run("", "useradd", "-m", "-d", home, "-s", shell, r.Username); err != nil {
		return err // user sudah ada / gagal: jangan hapus apa pun
	}
	confWritten := false
	err := func() error {
		// 711: Nginx boleh "lewat" ke public_html tapi tidak bisa melihat isi home.
		if err := s.run("", "chmod", "711", home); err != nil {
			return err
		}
		if err := s.run("", "install", "-d", "-o", r.Username, "-g", r.Username, "-m", "755", web); err != nil {
			return err
		}
		if err := e.writeFile(web+"/index.html", []byte(welcomePage), 0o644); err != nil {
			return err
		}
		if err := s.run("", "chown", r.Username+":"+r.Username, web+"/index.html"); err != nil {
			return err
		}
		if e.SELinux {
			if err := s.run("", "chcon", "-R", "-t", "httpd_sys_content_t", web); err != nil {
				return err
			}
		}
		if err := e.writeFile(conf, []byte(NginxVhost(r.Domain, web)), 0o644); err != nil {
			return fmt.Errorf("tulis %s: %w", conf, err)
		}
		confWritten = true
		s.out.WriteString("# tulis " + conf + "\n")
		if err := s.run("", "nginx", "-t"); err != nil {
			return err
		}
		return s.run("", "systemctl", "reload", "nginx")
	}()
	if err != nil {
		if confWritten {
			e.removeFile(conf)
		}
		_ = s.run("", "userdel", "-r", r.Username)
	}
	return err
}

// ---- Siklus tagihan (tahap 9): suspend / unsuspend / terminate ----
//
// Semua aksi dibuat idempoten: aman diulang kalau percobaan sebelumnya
// berhenti di tengah jalan (worker akan mencoba lagi).

func (e *Executor) lifecycleVPS(s *step, action, vm string) error {
	in := e.incus()
	switch action {
	case agent.ActionSuspend:
		return e.stop(s, "stop", vm)
	case agent.ActionUnsuspend:
		return s.run("", in, "start", vm)
	default: // terminate: hapus container beserta disk-nya
		return s.run("", in, "delete", vm, "--force")
	}
}

func (e *Executor) confPaths(domain string) (active, suspended string) {
	confDir := e.NginxConfDir
	if confDir == "" {
		confDir = "/etc/nginx/conf.d"
	}
	active = filepath.ToSlash(filepath.Join(confDir, domain+".conf"))
	// Nginx hanya memuat *.conf, jadi akhiran lain = situs mati.
	return active, active + ".suspended"
}

func (e *Executor) lifecycleHosting(s *step, action, user, domain string) error {
	active, suspended := e.confPaths(domain)
	switch action {
	case agent.ActionSuspend:
		// Kunci password dan jadikan akun kedaluwarsa (menolak login SSH/key).
		if err := s.run("", "usermod", "-L", "-e", "1", user); err != nil {
			return err
		}
		if err := e.renameFile(s, active, suspended); err != nil {
			return err
		}
	case agent.ActionUnsuspend:
		if err := s.run("", "usermod", "-U", "-e", "", user); err != nil {
			return err
		}
		if err := e.renameFile(s, suspended, active); err != nil {
			return err
		}
	default: // terminate
		e.removeFile(active)
		e.removeFile(suspended)
		s.out.WriteString("# hapus " + active + "\n")
		if err := s.reloadNginx(); err != nil {
			return err
		}
		// -f: tetap hapus walau user masih punya proses; -r: hapus home.
		// Kalau user sudah tidak ada (percobaan ulang), userdel gagal: cek dulu.
		if _, err := e.Run.Run(s.ctx, "", "id", "-u", user); err != nil {
			s.out.WriteString("# user " + user + " sudah tidak ada\n")
			return nil
		}
		return s.run("", "userdel", "-r", "-f", user)
	}
	return s.reloadNginx()
}

func (s *step) reloadNginx() error {
	if err := s.run("", "nginx", "-t"); err != nil {
		return err
	}
	return s.run("", "systemctl", "reload", "nginx")
}

// renameFile memindahkan vhost. Kalau sumber tidak ada tetapi tujuan sudah
// ada, berarti aksi ini sudah pernah berhasil: dianggap sukses.
func (e *Executor) renameFile(s *step, from, to string) error {
	s.out.WriteString("# pindah " + from + " -> " + to + "\n")
	if e.DryRun {
		return nil
	}
	rename := os.Rename
	if e.RenameFile != nil {
		rename = e.RenameFile
	}
	err := rename(from, to)
	if err != nil && errors.Is(err, os.ErrNotExist) {
		if e.exists(to) {
			return nil
		}
	}
	return err
}

func (e *Executor) exists(path string) bool {
	if e.Exists != nil {
		return e.Exists(path)
	}
	_, err := os.Stat(path)
	return err == nil
}
