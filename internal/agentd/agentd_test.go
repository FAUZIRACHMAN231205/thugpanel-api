package agentd

import (
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FAUZIRACHMAN231205/thugpanel-api/internal/agent"
)

// fakeRunner mencatat perintah; failOn = awalan perintah yang dibuat gagal.
type fakeRunner struct {
	calls  []string
	stdins []string
	failOn string
}

func (f *fakeRunner) Run(_ context.Context, stdin, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	f.stdins = append(f.stdins, stdin)
	if f.failOn != "" && strings.HasPrefix(line, f.failOn) {
		return "boom\n", errors.New("exit status 1")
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

func newExec(r Runner) (*Executor, map[string]string) {
	files := map[string]string{}
	_, subnet, _ := net.ParseCIDR("10.10.10.0/24")
	return &Executor{
		Run: r, VPSSubnet: subnet, SSHPortMin: 2201, SSHPortMax: 2299,
		WriteFile:  func(p string, d []byte, _ os.FileMode) error { files[p] = string(d); return nil },
		RemoveFile: func(p string) error { delete(files, p); return nil },
		Sleep:      func(time.Duration) {},
	}, files
}

const pw = "RahasiaRoot_123456"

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
	fr := &fakeRunner{}
	e, files := newExec(fr)
	e.SELinux = true
	req := agent.Request{Action: agent.ActionCreateHosting, Username: "u1004", Domain: "toko.thugpanel.test"}
	if _, err := e.Do(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"useradd -m -d /home/u1004 -s /sbin/nologin u1004",
		"chmod 711 /home/u1004",
		"chcon -R -t httpd_sys_content_t /home/u1004/public_html",
		"nginx -t",
		"systemctl reload nginx",
	} {
		if !fr.has(want) {
			t.Errorf("perintah tidak dijalankan: %s", want)
		}
	}
	conf := files["/etc/nginx/conf.d/toko.thugpanel.test.conf"]
	if !strings.Contains(conf, "server_name toko.thugpanel.test;") || !strings.Contains(conf, "root /home/u1004/public_html;") {
		t.Errorf("vhost salah:\n%s", conf)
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

// End-to-end: HTTPClient (API) -> Server (agent) dengan HMAC.
func TestServerWithClient(t *testing.T) {
	secret := []byte("rahasia-agent-yang-panjangnya-32-karakter")
	fr := &fakeRunner{}
	e, _ := newExec(fr)
	srv := httptest.NewServer((&Server{Verifier: &agent.Verifier{Secret: secret}, Exec: e}).Handler())
	defer srv.Close()

	c := &agent.HTTPClient{Endpoint: srv.URL, Secret: secret}
	res, err := c.Exec(context.Background(), agent.Request{Action: agent.ActionRestartVPS, VMName: "tp-vps-2"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Command, "incus restart tp-vps-2") {
		t.Errorf("command = %q", res.Command)
	}

	bad := &agent.HTTPClient{Endpoint: srv.URL, Secret: []byte("secret-yang-salah-tapi-panjang-sekali!!")}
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

func newLifecycleExec(r Runner) (*Executor, map[string]bool) {
	files := map[string]bool{"/etc/nginx/conf.d/toko.thugpanel.test.conf": true}
	e, _ := newExec(r)
	e.RenameFile = func(from, to string) error {
		if !files[from] {
			return os.ErrNotExist
		}
		delete(files, from)
		files[to] = true
		return nil
	}
	e.RemoveFile = func(p string) error { delete(files, p); return nil }
	e.Exists = func(p string) bool { return files[p] }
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
	if files[conf] || !files[conf+".suspended"] {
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
	if !files[conf] || files[conf+".suspended"] {
		t.Fatalf("vhost tidak diaktifkan lagi: %v", files)
	}
	if !fr.has("usermod -U -e  u1003") {
		t.Errorf("akun tidak dibuka: %v", fr.calls)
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
