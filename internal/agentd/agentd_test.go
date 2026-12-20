package agentd

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
)

// fakeRunner mencatat perintah; failOn = awalan perintah yang dibuat gagal.
type fakeRunner struct {
	calls          []string
	stdins         []string
	failOn         string
	storageOutput  string
	activeServices map[string]bool
}

func (f *fakeRunner) Run(_ context.Context, stdin, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	f.stdins = append(f.stdins, stdin)
	if f.failOn != "" && strings.HasPrefix(line, f.failOn) {
		return "boom\n", errors.New("exit status 1")
	}
	if strings.HasPrefix(line, "systemctl is-active --quiet ") {
		service := strings.TrimPrefix(line, "systemctl is-active --quiet ")
		if !f.activeServices[service] {
			return "inactive\n", errors.New("inactive")
		}
	}
	if strings.HasPrefix(line, "incus storage info ") && f.storageOutput != "" {
		return f.storageOutput, nil
	}
	return "ok\n", nil
}

func (f *fakeRunner) has(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func newExec(r Runner) (*Executor, map[string][]byte) {
	files := map[string][]byte{}
	_, subnet, _ := net.ParseCIDR("10.10.10.0/24")
	return &Executor{
		Run: r, VPSSubnet: subnet, SSHPortMin: 2201, SSHPortMax: 2299,
		WriteFile:  func(p string, d []byte, _ os.FileMode) error { files[p] = append([]byte(nil), d...); return nil },
		RemoveFile: func(p string) error { delete(files, p); return nil },
		ReadFile: func(p string) ([]byte, error) {
			value, ok := files[p]
			if !ok {
				return nil, os.ErrNotExist
			}
			return append([]byte(nil), value...), nil
		},
		Exists: func(p string) bool { _, ok := files[p]; return ok },
		Sleep:  func(time.Duration) {},
	}, files
}

const pw = "RahasiaRoot_123456"

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func vpsReq() agent.Request {
	return agent.Request{Action: agent.ActionCreateVPS, VMName: "tp-vps-3", OSImage: "debian-12", CPU: 2,
		RAMMB: 1536, DiskGB: 40, IPv4: "10.10.10.101", SSHPort: 2201, RootPassword: pw}
}

func TestCreateVPS(t *testing.T) {
	fr := &fakeRunner{}
	e, _ := newExec(fr)
	res, err := e.Do(context.Background(), vpsReq())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"incus init images:debian/12 tp-vps-3 -c limits.cpu=2 -c limits.memory=1536MiB -d root,size=40GiB",
		"incus config device override tp-vps-3 eth0 ipv4.address=10.10.10.101",
		"incus config device add tp-vps-3 ssh proxy listen=tcp:0.0.0.0:2201 connect=tcp:127.0.0.1:22",
		"incus start tp-vps-3",
		"incus exec tp-vps-3 -- chpasswd",
	} {
		if !fr.has(want) {
			t.Errorf("perintah tidak dijalankan: %s", want)
		}
	}
	if strings.Contains(strings.Join(fr.calls, "\n"), pw) || strings.Contains(res.Command+res.Output, pw) {
		t.Fatal("password root bocor ke argv/log")
	}
	found := false
	for _, s := range fr.stdins {
		if s == "root:"+pw+"\n" {
			found = true
		}
	}
	if !found {
		t.Error("password harus dikirim lewat stdin chpasswd")
	}
	if len(res.Command) > 255 {
		t.Error("command harus muat di kolom VARCHAR(255)")
	}
}

func TestReadCapacity(t *testing.T) {
	fr := &fakeRunner{storageOutput: "Space used: 10000000000\nSpace total: 200000000000\n"}
	e, _ := newExec(fr)
	e.StoragePool = "pool-vps"
	e.ReadFile = func(path string) ([]byte, error) {
		if path != "/proc/meminfo" {
			t.Fatalf("unexpected file: %s", path)
		}
		return []byte("MemTotal: 8000000 kB\nMemAvailable: 4096000 kB\n"), nil
	}
	res, err := e.Do(context.Background(), agent.Request{Action: agent.ActionReadCapacity})
	if err != nil {
		t.Fatal(err)
	}
	if res.Capacity == nil {
		t.Fatal("capacity result missing")
	}
	if res.Capacity.RAMTotalBytes != 8000000*1024 || res.Capacity.RAMAvailableBytes != 4096000*1024 {
		t.Fatalf("unexpected RAM report: %+v", res.Capacity)
	}
	if res.Capacity.StoragePool != "pool-vps" || res.Capacity.StorageTotalBytes != 200000000000 || res.Capacity.StorageFreeBytes != 190000000000 {
		t.Fatalf("unexpected storage report: %+v", res.Capacity)
	}
	if !fr.has("incus storage info pool-vps --bytes") {
		t.Fatalf("storage pool not measured: %v", fr.calls)
	}
}

func TestReadCapacityFailsClosedWithoutPool(t *testing.T) {
	fr := &fakeRunner{}
	e, _ := newExec(fr)
	if _, err := e.Do(context.Background(), agent.Request{Action: agent.ActionReadCapacity}); err == nil {
		t.Fatal("capacity must fail if pool is not configured")
	}
	if len(fr.calls) != 0 {
		t.Fatalf("should not call Incus without configured pool: %v", fr.calls)
	}
}

func TestParseStorageInfoSupportsIncusHumanReadableLabels(t *testing.T) {
	used, free, total, err := parseStorageInfo("info:\n  space used: 10.00GiB\n  total space: 100.00GiB\n")
	if err != nil {
		t.Fatal(err)
	}
	if used != 10<<30 || free != 90<<30 || total != 100<<30 {
		t.Fatalf("unexpected parsed storage values: used=%d free=%d total=%d", used, free, total)
	}
}

func TestCreateVPSCleanupAndLimits(t *testing.T) {
	fr := &fakeRunner{failOn: "incus exec tp-vps-3 -- env"}
	e, _ := newExec(fr)
	if _, err := e.Do(context.Background(), vpsReq()); err == nil {
		t.Fatal("seharusnya gagal")
	}
	if !fr.has("incus delete tp-vps-3 --force") {
		t.Error("container setengah jadi harus dihapus")
	}

	fr = &fakeRunner{failOn: "incus init"}
	e, _ = newExec(fr)
	if _, err := e.Do(context.Background(), vpsReq()); err == nil || fr.has("incus delete") {
		t.Error("gagal di init: jangan hapus apa-apa")
	}

	e, _ = newExec(&fakeRunner{})
	r := vpsReq()
	r.IPv4 = "10.20.0.5"
	if _, err := e.Do(context.Background(), r); err == nil {
		t.Error("IP di luar subnet seharusnya ditolak")
	}
	r = vpsReq()
	r.SSHPort = 8080
	if _, err := e.Do(context.Background(), r); err == nil {
		t.Error("port SSH di luar rentang seharusnya ditolak")
	}
}

func TestPowerStopFallback(t *testing.T) {
	fr := &fakeRunner{failOn: "incus stop tp-vps-1 --timeout"}
	e, _ := newExec(fr)
	if _, err := e.Do(context.Background(), agent.Request{Action: agent.ActionStopVPS, VMName: "tp-vps-1"}); err != nil {
		t.Fatal(err)
	}
	if !fr.has("incus stop tp-vps-1 --force") {
		t.Error("stop harus dipaksa jika timeout")
	}
}

func TestCreateHosting(t *testing.T) {
	fr := &fakeRunner{activeServices: map[string]bool{"thugpanel-php82-u1004.service": true}}
	e, files := newExec(fr)
	e.SELinux = true
	req := agent.Request{Action: agent.ActionCreateHosting, Username: "u1004", Domain: "toko.thugpanel.test", PHPVersion: "8.2"}
	if _, err := e.Do(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"useradd -m -d /home/u1004 -s /sbin/nologin u1004",
		"chmod 711 /home/u1004",
		"chcon -R -t httpd_sys_rw_content_t /home/u1004/public_html",
		"/opt/remi/php82/root/usr/sbin/php-fpm -t -y /etc/thugpanel/php-fpm/82/u1004.conf",
		"systemctl enable --now thugpanel-php82-u1004.service",
		"nginx -t",
		"systemctl reload nginx",
	} {
		if !fr.has(want) {
			t.Errorf("perintah tidak dijalankan: %s", want)
		}
	}
	conf := files["/etc/nginx/conf.d/toko.thugpanel.test.conf"]
	if !strings.Contains(string(conf), "server_name toko.thugpanel.test;") || !strings.Contains(string(conf), "root /home/u1004/public_html;") || !strings.Contains(string(conf), "fastcgi_pass unix:/run/thugpanel-php82-u1004/u1004.sock;") || !strings.Contains(string(conf), "try_files $uri $uri/ /index.php?$query_string;") {
		t.Errorf("vhost salah:\n%s", conf)
	}
	if _, exists := files["/home/u1004/public_html/index.php"]; !exists {
		t.Fatal("halaman awal PHP tidak dibuat")
	}
	if _, exists := files["/home/u1004/public_html/index.html"]; !exists {
		t.Fatal("fallback HTML harus tetap tersedia")
	}

	fr = &fakeRunner{failOn: "nginx -t"}
	e, files = newExec(fr)
	if _, err := e.Do(context.Background(), req); err == nil {
		t.Fatal("seharusnya gagal")
	}
	if _, ok := files["/etc/nginx/conf.d/toko.thugpanel.test.conf"]; ok {
		t.Error("vhost rusak harus dihapus")
	}
	if !fr.has("userdel -r u1004") {
		t.Error("user harus dihapus saat gagal")
	}
}

func TestSetPHPVersionUpdatesRuntimeRouting(t *testing.T) {
	fr := &fakeRunner{activeServices: map[string]bool{"thugpanel-php82-u1004.service": true}}
	e, files := newExec(fr)
	files["/etc/nginx/conf.d/toko.thugpanel.test.conf"] = []byte(NginxVhost("toko.thugpanel.test", "/home/u1004/public_html", "u1004", "8.2"))
	files["/etc/thugpanel/php-fpm/82/u1004.pool.conf"] = []byte("old pool")
	files["/etc/thugpanel/php-fpm/82/u1004.conf"] = []byte("old main")
	files["/etc/systemd/system/thugpanel-php82-u1004.service"] = []byte("old unit")
	_, err := e.Do(context.Background(), agent.Request{Action: agent.ActionSetPHPVersion, Username: "u1004", Domain: "toko.thugpanel.test", PHPVersion: "8.5"})
	if err != nil {
		t.Fatal(err)
	}
	conf := files["/etc/nginx/conf.d/toko.thugpanel.test.conf"]
	if !strings.Contains(string(conf), "/run/thugpanel-php85-u1004/u1004.sock") {
		t.Fatalf("vhost tidak diarahkan ke PHP 8.5: %s", conf)
	}
	if _, ok := files["/etc/thugpanel/php-fpm/82/u1004.pool.conf"]; ok {
		t.Fatal("pool PHP lama belum dibersihkan")
	}
	if !fr.has("systemctl enable --now thugpanel-php85-u1004.service") || !fr.has("systemctl disable --now thugpanel-php82-u1004.service") {
		t.Fatal("unit target harus diaktifkan dan runtime lama dihentikan")
	}
	unit := string(files["/etc/systemd/system/thugpanel-php85-u1004.service"])
	for _, bound := range []string{"MemoryMax=512M", "CPUQuota=25%", "TasksMax=16", "ProtectHome=read-only", "NoNewPrivileges=yes"} {
		if !strings.Contains(unit, bound) {
			t.Errorf("unit PHP tidak memiliki batas isolasi %q", bound)
		}
	}
}

func TestSetPHPVersionNginxFailureRestoresOldRouteAndLeavesNoNewRuntime(t *testing.T) {
	fr := &fakeRunner{failOn: "nginx -t", activeServices: map[string]bool{"thugpanel-php82-u1004.service": true}}
	e, files := newExec(fr)
	old := []byte(NginxVhost("toko.thugpanel.test", "/home/u1004/public_html", "u1004", "8.2"))
	files["/etc/nginx/conf.d/toko.thugpanel.test.conf"] = old
	files["/etc/thugpanel/php-fpm/82/u1004.pool.conf"] = []byte("old pool")
	files["/etc/thugpanel/php-fpm/82/u1004.conf"] = []byte("old main")
	files["/etc/systemd/system/thugpanel-php82-u1004.service"] = []byte("old unit")
	_, err := e.Do(context.Background(), agent.Request{Action: agent.ActionSetPHPVersion, Username: "u1004", Domain: "toko.thugpanel.test", PHPVersion: "8.5"})
	if err == nil {
		t.Fatal("kegagalan nginx seharusnya membatalkan pergantian runtime")
	}
	if string(files["/etc/nginx/conf.d/toko.thugpanel.test.conf"]) != string(old) {
		t.Fatal("route PHP lama tidak dipulihkan")
	}
	for _, path := range []string{"/etc/thugpanel/php-fpm/85/u1004.pool.conf", "/etc/thugpanel/php-fpm/85/u1004.conf", "/etc/systemd/system/thugpanel-php85-u1004.service"} {
		if _, exists := files[path]; exists {
			t.Errorf("artefak runtime baru tertinggal setelah rollback: %s", path)
		}
	}
	if string(files["/etc/thugpanel/php-fpm/82/u1004.pool.conf"]) != "old pool" {
		t.Fatal("konfigurasi PHP lama berubah")
	}
}

// End-to-end: HTTPClient (API) -> Server (agent) dengan HMAC.
func TestServerWithClient(t *testing.T) {
	secret := []byte("rahasia-agent-yang-panjangnya-32-karakter")
	fr := &fakeRunner{}
	e, _ := newExec(fr)
	handler := (&Server{Verifier: &agent.Verifier{Secret: secret}, Exec: e}).Handler()
	clientHTTP := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, r)
		return &http.Response{
			StatusCode: recorder.Code,
			Header:     recorder.Header(),
			Body:       io.NopCloser(strings.NewReader(recorder.Body.String())),
			Request:    r,
		}, nil
	})}

	c := &agent.HTTPClient{Endpoint: "http://agent.test", Secret: secret, HTTP: clientHTTP}
	res, err := c.Exec(context.Background(), agent.Request{Action: agent.ActionRestartVPS, VMName: "tp-vps-2"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Command, "incus restart tp-vps-2") {
		t.Errorf("command = %q", res.Command)
	}

	bad := &agent.HTTPClient{Endpoint: "http://agent.test", Secret: []byte("secret-yang-salah-tapi-panjang-sekali!!"), HTTP: clientHTTP}
	_, err = bad.Exec(context.Background(), agent.Request{Action: agent.ActionStartVPS, VMName: "tp-vps-2"})
	var ee *agent.ExecError
	if !errors.As(err, &ee) || ee.Status != 401 {
		t.Errorf("secret salah: err = %v", err)
	}

	fr.failOn = "incus start"
	res, err = c.Exec(context.Background(), agent.Request{Action: agent.ActionStartVPS, VMName: "tp-vps-2"})
	if !errors.As(err, &ee) || ee.Code != "EXEC_FAILED" || !strings.Contains(res.Output, "boom") {
		t.Errorf("gagal eksekusi: err = %v, res = %+v", err, res)
	}
}

func newLifecycleExec(r Runner) (*Executor, map[string][]byte) {
	files := map[string][]byte{"/etc/nginx/conf.d/toko.thugpanel.test.conf": []byte("vhost")}
	e, _ := newExec(r)
	e.RenameFile = func(from, to string) error {
		if files[from] == nil {
			return os.ErrNotExist
		}
		data := append([]byte(nil), files[from]...)
		delete(files, from)
		files[to] = data
		return nil
	}
	e.RemoveFile = func(p string) error { delete(files, p); return nil }
	e.Exists = func(p string) bool { return files[p] != nil }
	return e, files
}

func hostingReq(action string) agent.Request {
	return agent.Request{Action: action, Username: "u1003", Domain: "toko.thugpanel.test"}
}

func TestHostingSuspendUnsuspend(t *testing.T) {
	fr := &fakeRunner{}
	e, files := newLifecycleExec(fr)
	conf := "/etc/nginx/conf.d/toko.thugpanel.test.conf"

	if _, err := e.Do(context.Background(), hostingReq(agent.ActionSuspend)); err != nil {
		t.Fatal(err)
	}
	if files[conf] != nil || files[conf+".suspended"] == nil {
		t.Fatalf("vhost tidak dinonaktifkan: %v", files)
	}
	if !fr.has("usermod -L -e 1 u1003") || !fr.has("systemctl reload nginx") {
		t.Errorf("perintah suspend kurang: %v", fr.calls)
	}
	// Diulang (idempoten): tetap sukses.
	if _, err := e.Do(context.Background(), hostingReq(agent.ActionSuspend)); err != nil {
		t.Fatalf("suspend ulang gagal: %v", err)
	}

	if _, err := e.Do(context.Background(), hostingReq(agent.ActionUnsuspend)); err != nil {
		t.Fatal(err)
	}
	if files[conf] == nil || files[conf+".suspended"] != nil {
		t.Fatalf("vhost tidak diaktifkan lagi: %v", files)
	}
	if !fr.has("usermod -e  u1003") {
		t.Errorf("kedaluwarsa suspend tidak dihapus: %v", fr.calls)
	}
}

func TestHostingTerminate(t *testing.T) {
	fr := &fakeRunner{}
	e, files := newLifecycleExec(fr)
	if _, err := e.Do(context.Background(), hostingReq(agent.ActionTerminate)); err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Errorf("vhost masih ada: %v", files)
	}
	if !fr.has("userdel -r -f u1003") {
		t.Errorf("user tidak dihapus: %v", fr.calls)
	}
	// User sudah tidak ada (percobaan ulang): sukses tanpa userdel.
	fr2 := &fakeRunner{failOn: "id -u"}
	e2, _ := newLifecycleExec(fr2)
	if _, err := e2.Do(context.Background(), hostingReq(agent.ActionTerminate)); err != nil {
		t.Fatalf("terminate ulang gagal: %v", err)
	}
	if fr2.has("userdel") {
		t.Error("userdel tidak boleh dijalankan untuk user yang sudah tidak ada")
	}
}

func TestVPSLifecycle(t *testing.T) {
	cases := map[string]string{
		agent.ActionSuspend:   "incus stop tp-vps-3 --timeout 30",
		agent.ActionUnsuspend: "incus start tp-vps-3",
		agent.ActionTerminate: "incus delete tp-vps-3 --force",
	}
	for action, want := range cases {
		fr := &fakeRunner{}
		e, _ := newExec(fr)
		if _, err := e.Do(context.Background(), agent.Request{Action: action, VMName: "tp-vps-3"}); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if !fr.has(want) {
			t.Errorf("%s: perintah %q tidak dijalankan (%v)", action, want, fr.calls)
		}
	}
}

func TestLifecycleValidation(t *testing.T) {
	bad := []agent.Request{
		{Action: agent.ActionSuspend},
		{Action: agent.ActionSuspend, VMName: "tp-vps-3", Username: "u1003", Domain: "a.test"},
		{Action: agent.ActionTerminate, Username: "root", Domain: "a.test"},
		{Action: agent.ActionTerminate, Username: "u1003", Domain: "a.test; rm -rf /"},
		{Action: agent.ActionUnsuspend, VMName: "tp-vps-3 && reboot"},
	}
	for _, r := range bad {
		if err := r.Validate(); err == nil {
			t.Errorf("request %+v seharusnya ditolak", r)
		}
	}
}
