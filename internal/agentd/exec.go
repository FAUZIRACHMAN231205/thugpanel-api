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
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	StoragePool  string     // pool yang sama dengan pool VPS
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
	ReadFile   func(path string) ([]byte, error)
	Sleep      func(time.Duration)

	mu sync.Mutex // serialisasi operasi host; VPS dibuat on-demand sesuai slot yang tersedia
}

func (e *Executor) incus() string {
	if e.Incus == "" {
		return "incus"
	}
	return e.Incus
}

// step mengumpulkan output tiap perintah untuk Result.
type step struct {
	e        *Executor
	ctx      context.Context
	cmd      []string
	out      strings.Builder
	capacity *agent.CapacitySnapshot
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

func (s *step) runOutput(name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	s.cmd = append(s.cmd, line)
	out, err := s.e.Run.Run(s.ctx, "", name, args...)
	s.out.WriteString("$ " + line + "\n" + out)
	if err != nil {
		return out, fmt.Errorf("%s: %w", line, err)
	}
	return out, nil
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
	return agent.Result{Command: cmd, Output: out, Capacity: s.capacity}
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
	case agent.ActionReadCapacity:
		err = e.readCapacity(s)
	case agent.ActionCreateHosting:
		err = e.createHosting(s, req)
	case agent.ActionAddVhost:
		err = e.addVhost(s, req.Username, req.Domain, req.PHPVersion)
	case agent.ActionSetPHPVersion:
		err = e.setPHPVersion(s, req)
	case agent.ActionRemoveVhost:
		err = e.removeVhost(s, req.Username, req.Domain)
	case agent.ActionSuspend, agent.ActionUnsuspend, agent.ActionTerminate:
		if req.VMName != "" {
			err = e.lifecycleVPS(s, req.Action, req.VMName)
		} else {
			err = e.lifecycleHosting(s, req.Action, req.Username, req.Domain, req.VhostDomains)
		}
	}
	if e.DryRun && err == nil {
		err = errors.New("dry-run hanya mencatat perintah; aksi tidak diterapkan")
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
	initArgs := []string{"init", agent.OSImages[r.OSImage], vm}
	if e.StoragePool != "" {
		initArgs = append(initArgs, "--storage", e.StoragePool)
	}
	initArgs = append(initArgs,
		"-c", "limits.cpu="+strconv.Itoa(r.CPU),
		"-c", "limits.memory="+strconv.Itoa(r.RAMMB)+"MiB",
		"-d", "root,size="+strconv.Itoa(r.DiskGB)+"GiB")
	if err := s.run("", in, initArgs...); err != nil {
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

var storagePoolRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// readCapacity melaporkan MemAvailable Linux dan free/total storage dari pool
// Incus yang sama dengan pool pembuatan VPS. Jika pool atau Incus tidak bisa
// diperiksa, aksi gagal dan API harus menganggap VPS tidak tersedia.
func (e *Executor) readCapacity(s *step) error {
	if !storagePoolRe.MatchString(e.StoragePool) {
		return errors.New("INCUS_STORAGE_POOL belum dikonfigurasi atau tidak valid")
	}
	mem, err := e.readMemInfo()
	if err != nil {
		return err
	}
	storageOutput, err := s.runOutput(e.incus(), "storage", "info", e.StoragePool, "--bytes")
	if err != nil {
		return err
	}
	used, free, total, err := parseStorageInfo(storageOutput)
	if err != nil {
		return err
	}
	if free > total || used > total || total == 0 {
		return errors.New("incus storage pool melaporkan kapasitas tidak valid")
	}
	s.capacity = &agent.CapacitySnapshot{
		RAMTotalBytes: mem.total, RAMAvailableBytes: mem.available,
		StoragePool: e.StoragePool, StorageTotalBytes: total,
		StorageFreeBytes: free, MeasuredAt: time.Now().UTC(),
	}
	return nil
}

func (e *Executor) readMemInfo() (struct{ total, available uint64 }, error) {
	read := e.ReadFile
	if read == nil {
		read = os.ReadFile
	}
	data, err := read("/proc/meminfo")
	if err != nil {
		return struct{ total, available uint64 }{}, fmt.Errorf("baca /proc/meminfo: %w", err)
	}
	var totalKB, availableKB uint64
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		parts := strings.Fields(scanner.Text())
		if len(parts) < 2 {
			continue
		}
		value, parseErr := strconv.ParseUint(parts[1], 10, 64)
		if parseErr != nil {
			continue
		}
		switch strings.TrimSuffix(parts[0], ":") {
		case "MemTotal":
			totalKB = value
		case "MemAvailable":
			availableKB = value
		}
	}
	if err := scanner.Err(); err != nil {
		return struct{ total, available uint64 }{}, err
	}
	if totalKB == 0 || availableKB == 0 || availableKB > totalKB {
		return struct{ total, available uint64 }{}, errors.New("MemTotal/MemAvailable tidak tersedia atau tidak valid")
	}
	return struct{ total, available uint64 }{totalKB * 1024, availableKB * 1024}, nil
}

// parseStorageInfo membaca keluaran incus storage info --bytes. Dukung label
// space free/available (utama) dan fallback total-used untuk versi berbeda.
func parseStorageInfo(output string) (used, free, total uint64, err error) {
	values := map[string]uint64{}
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if key != "space used" && key != "space free" && key != "space available" && key != "space total" && key != "total space" {
			continue
		}
		fields := strings.Fields(strings.TrimSpace(value))
		if len(fields) == 0 {
			continue
		}
		n, parseErr := parseByteValue(fields)
		if parseErr != nil {
			return 0, 0, 0, fmt.Errorf("nilai %s bukan kapasitas storage yang valid", key)
		}
		values[key] = n
	}
	if err := scanner.Err(); err != nil {
		return 0, 0, 0, err
	}
	used, hasUsed := values["space used"]
	total, hasTotal := values["space total"]
	if !hasTotal {
		total, hasTotal = values["total space"]
	}
	free, hasFree := values["space free"]
	if !hasFree {
		free, hasFree = values["space available"]
	}
	if (!hasUsed && !hasFree) || (!hasFree && !hasTotal) {
		return 0, 0, 0, errors.New("format incus storage info tidak dikenali")
	}
	if !hasUsed && hasTotal && hasFree && total >= free {
		used = total - free
	}
	if !hasTotal {
		if ^uint64(0)-used < free {
			return 0, 0, 0, errors.New("kapasitas storage overflow")
		}
		total = used + free
	}
	if !hasFree && total >= used {
		free = total - used
	}
	return used, free, total, nil
}

func parseByteValue(fields []string) (uint64, error) {
	valueText := fields[0]
	unit := ""
	for _, suffix := range []string{"bytes", "byte", "kib", "mib", "gib", "tib", "kb", "mb", "gb", "tb", "b"} {
		if strings.HasSuffix(strings.ToLower(valueText), suffix) {
			unit = strings.ToLower(valueText[len(valueText)-len(suffix):])
			valueText = valueText[:len(valueText)-len(suffix)]
			break
		}
	}
	value, err := strconv.ParseFloat(valueText, 64)
	if err != nil || value < 0 || math.IsInf(value, 0) || math.IsNaN(value) {
		return 0, errors.New("invalid number")
	}
	factor := float64(1)
	if len(fields) > 1 {
		unit = strings.ToLower(strings.TrimSuffix(fields[1], ","))
	}
	if unit != "" {
		switch unit {
		case "b", "byte", "bytes":
		case "kb":
			factor = 1_000
		case "mb":
			factor = 1_000_000
		case "gb":
			factor = 1_000_000_000
		case "tb":
			factor = 1_000_000_000_000
		case "kib":
			factor = 1 << 10
		case "mib":
			factor = 1 << 20
		case "gib":
			factor = 1 << 30
		case "tib":
			factor = 1 << 40
		default:
			return 0, fmt.Errorf("unknown byte unit %q", unit)
		}
	}
	bytes := value * factor
	if bytes > float64(^uint64(0)) {
		return 0, errors.New("storage size overflow")
	}
	return uint64(math.Round(bytes)), nil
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
	_ = e.removeFileErr(path)
}

func (e *Executor) removeFileErr(path string) error {
	if e.DryRun {
		return nil
	}
	if e.RemoveFile != nil {
		if err := e.RemoveFile(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (e *Executor) readFile(path string) ([]byte, error) {
	if e.ReadFile != nil {
		return e.ReadFile(path)
	}
	return os.ReadFile(path)
}

func (e *Executor) replaceFile(path string, data []byte, perm os.FileMode) error {
	if e.DryRun {
		log.Printf("[dry-run] ganti %s (%d byte)", path, len(data))
		return nil
	}
	if e.WriteFile != nil {
		return e.WriteFile(path, data, perm)
	}
	tmp := path + ".tmp-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := e.writeFile(tmp, data, perm); err != nil {
		return err
	}
	rename := os.Rename
	if e.RenameFile != nil {
		rename = e.RenameFile
	}
	if err := rename(tmp, path); err != nil {
		_ = e.removeFileErr(tmp)
		return err
	}
	return nil
}

func (e *Executor) fileExists(path string) bool {
	if e.Exists != nil {
		return e.Exists(path)
	}
	_, err := os.Stat(path)
	return err == nil
}

// NginxVhost: konfigurasi situs statis milik satu akun hosting. Semua nilai
// sudah lolos regex ketat (domain, username), jadi aman disisipkan.
func phpPaths(version, username, root string) (string, string, string) {
	compact := strings.ReplaceAll(version, ".", "")
	base := "/opt/remi/php" + compact + "/root"
	conf := "/etc/thugpanel/php-fpm/" + compact + "/" + username + ".pool.conf"
	socket := "/run/thugpanel-php" + compact + "-" + username + "/" + username + ".sock"
	pool := "[thugpanel-" + username + "]\n" +
		"user = " + username + "\n" +
		"group = " + username + "\n" +
		"listen = " + socket + "\n" +
		"listen.owner = nginx\nlisten.group = nginx\nlisten.mode = 0660\n" +
		"pm = ondemand\npm.max_children = 4\npm.process_idle_timeout = 10s\npm.max_requests = 500\n" +
		"clear_env = yes\nsecurity.limit_extensions = .php\n" +
		"php_admin_value[open_basedir] = " + root + ":" + base + "/lib/php:/usr/share/php\n" +
		"php_admin_value[upload_tmp_dir] = " + root + "/tmp\n" +
		"php_admin_value[session.save_path] = " + root + "/tmp\n" +
		"php_admin_value[memory_limit] = 128M\nphp_admin_value[max_execution_time] = 30\n" +
		"php_admin_value[upload_max_filesize] = 16M\nphp_admin_value[post_max_size] = 16M\n" +
		"php_admin_flag[log_errors] = on\nphp_admin_value[error_log] = " + root + "/logs/php-error.log\n"
	return conf, socket, pool
}

func phpRuntimePaths(version, username, root string) (mainConf, unitFile, unitName string) {
	compact := strings.ReplaceAll(version, ".", "")
	mainConf = "/etc/thugpanel/php-fpm/" + compact + "/" + username + ".conf"
	unitName = "thugpanel-php" + compact + "-" + username
	unitFile = "/etc/systemd/system/" + unitName + ".service"
	return
}

func phpMainConfig(version, username, root string) string {
	compact := strings.ReplaceAll(version, ".", "")
	mainConf, _, _ := phpRuntimePaths(version, username, root)
	poolConf, _, _ := phpPaths(version, username, root)
	return "[global]\ndaemonize = no\nerror_log = " + filepath.ToSlash(filepath.Join(root, "logs/php-fpm.log")) + "\ninclude = " + poolConf + "\n; master config: " + mainConf + " php" + compact + "\n"
}

func phpUnitFile(version, username, root string, selinux bool) string {
	compact := strings.ReplaceAll(version, ".", "")
	mainConf, _, unitName := phpRuntimePaths(version, username, root)
	preStart := ""
	if selinux {
		// RuntimeDirectory sudah dibuat systemd sebelum ExecStartPre. Label
		// direktori di sini agar socket yang dibuat PHP-FPM mewarisi konteks
		// httpd_var_run_t; ExecStartPost terlalu dini karena socket belum tentu
		// tersedia saat hook itu dijalankan.
		preStart = "ExecStartPre=/usr/bin/chcon -t httpd_var_run_t /run/" + unitName + "\n"
	}
	return "[Unit]\nDescription=ThugPanel PHP " + version + " pool for " + username + "\nAfter=network.target\n\n" +
		"[Service]\nType=simple\nExecStart=/opt/remi/php" + compact + "/root/usr/sbin/php-fpm --nodaemonize --fpm-config " + mainConf + "\n" +
		preStart +
		"Restart=on-failure\nRestartSec=2s\nRuntimeDirectory=" + unitName + "\nRuntimeDirectoryMode=0755\n" +
		"MemoryMax=512M\nCPUQuota=25%\nTasksMax=16\nNoNewPrivileges=yes\nPrivateTmp=yes\nProtectSystem=full\nProtectHome=read-only\nReadWritePaths=" + root + " /run/" + unitName + "\n\n" +
		"[Install]\nWantedBy=multi-user.target\n"
}

func NginxVhost(domain, root, username, phpVersion string) string {
	_, socket, _ := phpPaths(phpVersion, username, root)
	return `# Dibuat oleh thugpanel-agent. Jangan diedit manual.
server {
    listen 80;
    listen [::]:80;
    server_name ` + domain + `;
    root ` + root + `;
    index index.php index.html index.htm;

    access_log /var/log/nginx/` + domain + `.access.log;
    error_log  /var/log/nginx/` + domain + `.error.log;

    location / {
        try_files $uri $uri/ /index.php?$query_string;
    }
    location ~ \.php$ {
        try_files $uri =404;
        include fastcgi_params;
        fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;
        fastcgi_pass unix:` + socket + `;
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

const welcomePHP = `<?php
header('Content-Type: text/html; charset=utf-8');
?><!doctype html><html lang="id"><head><meta charset="utf-8"><title>Situs baru</title></head>
<body><h1>Hosting PHP aktif</h1><p>Runtime PHP-FPM terisolasi sudah terhubung.</p></body></html>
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
	poolConf, _, poolData := phpPaths(r.PHPVersion, r.Username, home)
	mainConf, unitFile, unitName := phpRuntimePaths(r.PHPVersion, r.Username, home)
	poolWritten := false
	mainWritten, unitWritten := false, false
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
		if err := e.writeFile(web+"/index.php", []byte(welcomePHP), 0o644); err != nil {
			return err
		}
		if err := s.run("", "chown", r.Username+":"+r.Username, web+"/index.php"); err != nil {
			return err
		}
		if err := e.writeFile(web+"/index.html", []byte(welcomePage), 0o644); err != nil {
			return err
		}
		if err := s.run("", "chown", r.Username+":"+r.Username, web+"/index.html"); err != nil {
			return err
		}
		if e.SELinux {
			if err := s.run("", "chcon", "-R", "-t", "httpd_sys_rw_content_t", web); err != nil {
				return err
			}
		}
		if err := s.run("", "install", "-d", "-o", r.Username, "-g", r.Username, "-m", "700", home+"/tmp", home+"/logs"); err != nil {
			return err
		}
		if err := s.run("", "install", "-d", "-o", "root", "-g", "root", "-m", "755", filepath.Dir(poolConf)); err != nil {
			return err
		}
		if err := s.run("", "install", "-d", "-o", "root", "-g", "root", "-m", "755", filepath.Dir(mainConf)); err != nil {
			return err
		}
		if err := e.writeFile(poolConf, []byte(poolData), 0o640); err != nil {
			return fmt.Errorf("tulis pool PHP-FPM: %w", err)
		}
		poolWritten = true
		if err := e.writeFile(mainConf, []byte(phpMainConfig(r.PHPVersion, r.Username, home)), 0o640); err != nil {
			return err
		}
		mainWritten = true
		if err := e.writeFile(unitFile, []byte(phpUnitFile(r.PHPVersion, r.Username, home, e.SELinux)), 0o644); err != nil {
			return err
		}
		unitWritten = true
		if err := e.validatePHPConfig(s, r.PHPVersion, mainConf); err != nil {
			return err
		}
		if e.SELinux {
			if err := s.run("", "restorecon", "-F", unitFile); err != nil {
				return err
			}
		}
		if err := s.run("", "systemctl", "daemon-reload"); err != nil {
			return err
		}
		if err := s.run("", "systemctl", "enable", "--now", unitName+".service"); err != nil {
			return err
		}
		if err := e.writeFile(conf, []byte(NginxVhost(r.Domain, web, r.Username, r.PHPVersion)), 0o644); err != nil {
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
		if unitWritten {
			_ = s.run("", "systemctl", "disable", "--now", unitName+".service")
			e.removeFile(unitFile)
		}
		if mainWritten {
			e.removeFile(mainConf)
		}
		if poolWritten {
			e.removeFile(poolConf)
			_ = s.run("", "systemctl", "daemon-reload")
		}
		_ = s.run("", "userdel", "-r", r.Username)
	}
	return err
}

func (e *Executor) validatePHPConfig(s *step, version, config string) error {
	compact := strings.ReplaceAll(version, ".", "")
	return s.run("", "/opt/remi/php"+compact+"/root/usr/sbin/php-fpm", "-t", "-y", config)
}

func (e *Executor) setPHPVersion(s *step, r agent.Request) error {
	base, confDir := e.HomeBase, e.NginxConfDir
	if base == "" {
		base = "/home"
	}
	if confDir == "" {
		confDir = "/etc/nginx/conf.d"
	}
	home := filepath.ToSlash(filepath.Join(base, r.Username))
	poolConf, _, poolData := phpPaths(r.PHPVersion, r.Username, home)
	mainConf, unitFile, unitName := phpRuntimePaths(r.PHPVersion, r.Username, home)
	poolBefore, poolErr := e.readFile(poolConf)
	mainBefore, mainErr := e.readFile(mainConf)
	unitBefore, unitErr := e.readFile(unitFile)
	newVersionInstalled := poolErr == nil && mainErr == nil && unitErr == nil
	newUnitActive := s.run("", "systemctl", "is-active", "--quiet", unitName+".service") == nil
	if err := s.run("", "install", "-d", "-o", "root", "-g", "root", "-m", "755", filepath.Dir(poolConf)); err != nil {
		return err
	}
	rollbackTarget := func() {
		if newVersionInstalled {
			_ = e.replaceFile(poolConf, poolBefore, 0o640)
			_ = e.replaceFile(mainConf, mainBefore, 0o640)
			_ = e.replaceFile(unitFile, unitBefore, 0o644)
		} else {
			_ = e.removeFileErr(poolConf)
			_ = e.removeFileErr(mainConf)
			_ = e.removeFileErr(unitFile)
		}
		_ = s.run("", "systemctl", "daemon-reload")
		if newUnitActive {
			_ = s.run("", "systemctl", "restart", unitName+".service")
		} else {
			_ = s.run("", "systemctl", "disable", "--now", unitName+".service")
		}
	}
	if err := e.replaceFile(poolConf, []byte(poolData), 0o640); err != nil {
		rollbackTarget()
		return err
	}
	if err := e.replaceFile(mainConf, []byte(phpMainConfig(r.PHPVersion, r.Username, home)), 0o640); err != nil {
		rollbackTarget()
		return err
	}
	if err := e.replaceFile(unitFile, []byte(phpUnitFile(r.PHPVersion, r.Username, home, e.SELinux)), 0o644); err != nil {
		rollbackTarget()
		return err
	}
	if e.SELinux {
		if err := s.run("", "restorecon", "-F", unitFile); err != nil {
			rollbackTarget()
			return err
		}
	}
	if err := e.validatePHPConfig(s, r.PHPVersion, mainConf); err != nil {
		rollbackTarget()
		return err
	}
	if err := s.run("", "systemctl", "daemon-reload"); err != nil {
		rollbackTarget()
		return err
	}
	if err := s.run("", "systemctl", "enable", "--now", unitName+".service"); err != nil {
		rollbackTarget()
		return err
	}
	domains := append([]string{r.Domain}, r.VhostDomains...)
	previous := make(map[string][]byte, len(domains))
	existed := make(map[string]bool, len(domains))
	rollbackVhosts := func() {
		for path, data := range previous {
			if existed[path] {
				_ = e.replaceFile(path, data, 0o644)
			} else {
				_ = e.removeFileErr(path)
			}
		}
		if s.run("", "nginx", "-t") == nil {
			_ = s.run("", "systemctl", "reload", "nginx")
		}
		if !newVersionInstalled {
			_ = s.run("", "systemctl", "disable", "--now", unitName+".service")
			_ = e.removeFileErr(poolConf)
			_ = e.removeFileErr(mainConf)
			_ = e.removeFileErr(unitFile)
		} else {
			_ = e.replaceFile(poolConf, poolBefore, 0o640)
			_ = e.replaceFile(mainConf, mainBefore, 0o640)
			_ = e.replaceFile(unitFile, unitBefore, 0o644)
			_ = s.run("", "systemctl", "daemon-reload")
			if newUnitActive {
				_ = s.run("", "systemctl", "restart", unitName+".service")
			} else {
				_ = s.run("", "systemctl", "disable", "--now", unitName+".service")
			}
		}
	}
	actualOldVersions := map[string]bool{}
	oldRuntimeFiles := map[string][]byte{}
	for _, domain := range domains {
		path := filepath.ToSlash(filepath.Join(confDir, domain+".conf"))
		previous[path], _ = e.readFile(path)
		existed[path] = previous[path] != nil
		if !existed[path] {
			rollbackVhosts()
			return fmt.Errorf("vhost %s tidak ditemukan; runtime lama tidak dapat diverifikasi", domain)
		}
		oldVersion, ok := phpVersionFromVhost(previous[path])
		if !ok {
			rollbackVhosts()
			return fmt.Errorf("vhost %s tidak memakai socket PHP yang dikenal", domain)
		}
		actualOldVersions[oldVersion] = true
		oldPool, _, _ := phpPaths(oldVersion, r.Username, home)
		oldMain, oldUnitFile, _ := phpRuntimePaths(oldVersion, r.Username, home)
		for _, oldPath := range []string{oldPool, oldMain, oldUnitFile} {
			if _, saved := oldRuntimeFiles[oldPath]; !saved {
				oldRuntimeFiles[oldPath], _ = e.readFile(oldPath)
			}
		}
		web := filepath.ToSlash(filepath.Join(home, "public_html"))
		if err := e.replaceFile(path, []byte(NginxVhost(domain, web, r.Username, r.PHPVersion)), 0o644); err != nil {
			rollbackVhosts()
			return err
		}
	}
	if err := s.run("", "nginx", "-t"); err != nil {
		rollbackVhosts()
		return err
	}
	if err := s.run("", "systemctl", "reload", "nginx"); err != nil {
		rollbackVhosts()
		return err
	}
	for oldVersion := range actualOldVersions {
		if oldVersion == r.PHPVersion {
			continue
		}
		oldPool, _, _ := phpPaths(oldVersion, r.Username, home)
		oldMain, oldUnitFile, oldUnit := phpRuntimePaths(oldVersion, r.Username, home)
		if err := s.run("", "systemctl", "disable", "--now", oldUnit+".service"); err != nil {
			rollbackVhosts()
			return fmt.Errorf("hentikan runtime PHP lama %s: %w", oldVersion, err)
		}
		cleanupErr := e.removeFileErr(oldPool)
		if cleanupErr == nil {
			cleanupErr = e.removeFileErr(oldMain)
		}
		if cleanupErr == nil {
			cleanupErr = e.removeFileErr(oldUnitFile)
		}
		if cleanupErr != nil {
			for path, data := range oldRuntimeFiles {
				if data != nil {
					_ = e.replaceFile(path, data, 0o640)
				}
			}
			_ = s.run("", "systemctl", "daemon-reload")
			for restoreVersion := range actualOldVersions {
				_, _, restoreUnit := phpRuntimePaths(restoreVersion, r.Username, home)
				_ = s.run("", "systemctl", "enable", "--now", restoreUnit+".service")
			}
			rollbackVhosts()
			return fmt.Errorf("bersihkan runtime PHP lama %s: %w", oldVersion, cleanupErr)
		}
	}
	_ = s.run("", "systemctl", "daemon-reload")
	return nil
}

var phpSocketRe = regexp.MustCompile(`/run/thugpanel-php(82|83|84|85)-[^/]+/[^/]+\.sock`)

func phpVersionFromVhost(config []byte) (string, bool) {
	match := phpSocketRe.FindSubmatch(config)
	if len(match) != 2 {
		return "", false
	}
	return string(match[1][:1]) + "." + string(match[1][1:]), true
}

// addVhost memasang domain tambahan pada document root akun yang sudah ada.
// Aksi ini idempoten agar worker/API dapat mengulang setelah timeout jaringan.
func (e *Executor) addVhost(s *step, user, domain, phpVersion string) error {
	base, confDir := e.HomeBase, e.NginxConfDir
	if base == "" {
		base = "/home"
	}
	if confDir == "" {
		confDir = "/etc/nginx/conf.d"
	}
	root := filepath.ToSlash(filepath.Join(base, user, "public_html"))
	conf := filepath.ToSlash(filepath.Join(confDir, domain+".conf"))
	_, _, unitName := phpRuntimePaths(phpVersion, user, root)
	if err := s.run("", "systemctl", "is-active", "--quiet", unitName+".service"); err != nil {
		return fmt.Errorf("runtime PHP %s belum aktif untuk %s: %w", phpVersion, user, err)
	}
	if e.DryRun {
		if err := s.run("", "nginx", "-t"); err != nil {
			return err
		}
		return s.run("", "systemctl", "reload", "nginx")
	}
	data := []byte(NginxVhost(domain, root, user, phpVersion))
	if e.WriteFile != nil {
		if err := e.WriteFile(conf, data, 0o644); err != nil {
			return err
		}
	} else if err := os.WriteFile(conf, data, 0o644); err != nil {
		return err
	}
	s.out.WriteString("# tulis/selaraskan " + conf + "\n")
	if err := s.run("", "nginx", "-t"); err != nil {
		e.removeFile(conf)
		return err
	}
	if err := s.run("", "systemctl", "reload", "nginx"); err != nil {
		e.removeFile(conf)
		return err
	}
	return nil
}

// removeVhost idempoten: domain yang sudah tidak memiliki konfigurasi dianggap selesai.
func (e *Executor) removeVhost(s *step, user, domain string) error {
	_ = user // user tetap divalidasi protokol; file vhost memakai domain sebagai key.
	active, suspended := e.confPaths(domain)
	if err := e.removeFileErr(active); err != nil {
		return err
	}
	if err := e.removeFileErr(suspended); err != nil {
		return err
	}
	s.out.WriteString("# hapus vhost " + domain + "\n")
	return s.reloadNginx()
}

// ---- Siklus layanan (tahap 8): suspend / unsuspend / terminate ----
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

func (e *Executor) lifecycleHosting(s *step, action, user, domain string, customDomains []string) error {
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
		for _, custom := range customDomains {
			a, b := e.confPaths(custom)
			if err := e.renameFile(s, a, b); err != nil {
				return err
			}
		}
	case agent.ActionUnsuspend:
		// Akun hosting tidak memiliki password dan shell-nya nologin. Hapus
		// kedaluwarsa suspend tanpa membuka hash password yang memang terkunci.
		if err := s.run("", "usermod", "-e", "", user); err != nil {
			return err
		}
		if err := e.renameFile(s, suspended, active); err != nil {
			return err
		}
		for _, custom := range customDomains {
			a, b := e.confPaths(custom)
			if err := e.renameFile(s, b, a); err != nil {
				return err
			}
		}
	default: // terminate
		if err := e.removeFileErr(active); err != nil {
			return err
		}
		if err := e.removeFileErr(suspended); err != nil {
			return err
		}
		s.out.WriteString("# hapus " + active + "\n")
		for _, custom := range customDomains {
			a, b := e.confPaths(custom)
			if err := e.removeFileErr(a); err != nil {
				return err
			}
			if err := e.removeFileErr(b); err != nil {
				return err
			}
			s.out.WriteString("# hapus vhost " + custom + "\n")
		}
		if err := s.reloadNginx(); err != nil {
			return err
		}
		for _, version := range []string{"8.2", "8.3", "8.4", "8.5"} {
			poolConf, _, _ := phpPaths(version, user, "")
			mainConf, unitFile, unitName := phpRuntimePaths(version, user, "")
			if err := s.run("", "systemctl", "disable", "--now", unitName+".service"); err != nil && e.fileExists(unitFile) {
				return err
			}
			for _, path := range []string{poolConf, mainConf, unitFile} {
				if err := e.removeFileErr(path); err != nil {
					return err
				}
			}
		}
		if err := s.run("", "systemctl", "daemon-reload"); err != nil {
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
