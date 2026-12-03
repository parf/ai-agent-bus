package main

import (
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// adminRig is the web rig's fake systemctl and runtime, with the admin MCP's
// unit written beside the web code and a stand-in server that answers /mcp.
type adminRig struct {
	*webRig
	unitPath string
}

func newAdminRig(t *testing.T) *adminRig {
	t.Helper()
	r := &adminRig{webRig: newWebRig(t)}
	dir := filepath.Dir(r.web)
	r.unitPath = filepath.Join(dir, adminMCPUnitName)
	set := func(p *string, v string) { old := *p; *p = v; t.Cleanup(func() { *p = old }) }
	set(&adminMCPUnitPath, r.unitPath)
	set(&adminMCPAppliedPath, filepath.Join(dir, "admin-mcp.applied"))
	old := adminMCPWait
	adminMCPWait = time.Second
	t.Cleanup(func() { adminMCPWait = old })
	if err := os.Mkdir(filepath.Join(dir, "mcp"), 0o755); err != nil {
		t.Fatal(err)
	}
	return r
}

// mcpServer answers /mcp the way the admin MCP answers a request with no
// token, or, when it is not that, with status.
func mcpServer(t *testing.T, status int) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/mcp" || req.Method != http.MethodPost || req.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(s.Close)
	return strings.TrimPrefix(s.URL, "http://")
}

func (r *adminRig) template(addr, comment string) {
	r.t.Helper()
	text := "# " + comment + "\n[Service]\nUser=agent-bus-web\nExecStart=/usr/bin/bun run @ROOT@/ts-main.ts admin-mcp\nWorkingDirectory=@WEB_DIR@\nEnvironment=AGENT_BUS_ADMIN_MCP_ADDR=" + addr + "\nExecPaths=/usr/bin/bun\n"
	if err := os.WriteFile(filepath.Join(r.web, adminMCPUnitName), []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// install is one setup run's admin MCP step, and answers how many restarts it made.
func (r *adminRig) install() (int, error) {
	r.t.Helper()
	if err := os.WriteFile(r.log, nil, 0o600); err != nil {
		r.t.Fatal(err)
	}
	err := installAdminMCP(r.web)
	got, _ := os.ReadFile(r.log)
	return strings.Count(string(got), "restart\n"), err
}

// Setup writes the admin MCP's unit with the code paths filled, starts it once,
// and again only when something it runs changed or it is not running; it is up
// when it refuses a request that carries no token.
func TestSetupInstallsTheAdminMCPBesideTheWebFace(t *testing.T) {
	r := newAdminRig(t)
	addr := mcpServer(t, http.StatusUnauthorized)
	r.template(addr, "first")
	if n, err := r.install(); err != nil || n != 1 {
		t.Fatalf("a first install: %d restarts, %v; want exactly 1", n, err)
	}
	unit, err := os.ReadFile(r.unitPath)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(r.web)
	for _, want := range []string{"ExecStart=/usr/bin/bun run " + root + "/ts-main.ts admin-mcp", "WorkingDirectory=" + r.web, "ExecPaths=/bin/sh "} {
		if !strings.Contains(string(unit), want) {
			t.Errorf("the written unit lacks %q:\n%s", want, unit)
		}
	}
	total := 0
	for i := 0; i < 4; i++ {
		n, err := r.install()
		if err != nil {
			t.Fatal(err)
		}
		total += n
	}
	if total != 0 {
		t.Fatalf("identical runs restarted a healthy admin MCP %d times, want 0", total)
	}
	// Its code changed: one start.
	if err := os.WriteFile(filepath.Join(root, "mcp", "admin-mcp.ts"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := r.install(); err != nil || n != 1 {
		t.Fatalf("a code change: %d restarts, %v; want exactly 1", n, err)
	}
	// Stopped: started though nothing changed.
	if err := os.WriteFile(r.state, []byte("inactive\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := r.install(); err != nil || n != 1 {
		t.Fatalf("a stopped admin MCP: %d restarts, %v; want exactly 1", n, err)
	}
}

// An answer to a request with no token is not the admin MCP: setup reports it.
func TestSetupRefusesAnAdminMCPThatAnswersWithoutAToken(t *testing.T) {
	r := newAdminRig(t)
	r.template(mcpServer(t, http.StatusOK), "open")
	if _, err := r.install(); err == nil || !strings.Contains(err.Error(), "did not refuse a request with no token") {
		t.Fatalf("an admin MCP answering without a token was taken as up: %v", err)
	}
	if _, err := os.Stat(adminMCPAppliedPath); !os.IsNotExist(err) {
		t.Fatalf("a failed start was recorded as applied: %v", err)
	}
}

// systemd's effective environment for the unit, as `systemctl show` gives it.
func (r *adminRig) effective(env string) {
	r.t.Helper()
	show := filepath.Join(r.t.TempDir(), "show")
	if err := os.WriteFile(show, []byte(env+"\n"), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.t.Setenv("SYSTEMCTL_TEST_SHOW", show)
}

// An operator's drop-in moves the admin MCP: setup asks it where systemd runs
// it, not where the unit it wrote says.
func TestSetupAsksTheAdminMCPWhereADropInMovedIt(t *testing.T) {
	r := newAdminRig(t)
	r.template("127.0.0.1:1", "base address, nothing listens")
	r.effective("AGENT_BUS_ADMIN_MCP_ADDR=" + mcpServer(t, http.StatusUnauthorized) + " AGENT_BUS_ADDR=/run/agent-bus/bus.sock")
	if _, err := r.install(); err != nil {
		t.Fatalf("the admin MCP moved by a drop-in was not found: %v", err)
	}
}

// Over TLS, on every address, it answers only to its certificate's names: setup
// asks by one, on loopback, and still sends no token.
func TestSetupAsksTheAdminMCPOverTLSByItsCertificateName(t *testing.T) {
	r := newAdminRig(t)
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, port, _ := strings.Cut(req.Host, ":")
		if req.URL.Path != "/mcp" || req.Header.Get("Authorization") != "" || req.Host != "example.com:"+port {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	s.StartTLS()
	t.Cleanup(s.Close)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	_, port, _ := strings.Cut(strings.TrimPrefix(s.URL, "https://"), ":")
	r.template("127.0.0.1:6782", "tls")
	r.effective("AGENT_BUS_ADMIN_MCP_ADDR=0.0.0.0:" + port + " AGENT_BUS_ADMIN_MCP_TLS_DIR=" + dir)
	if _, err := r.install(); err != nil {
		t.Fatalf("the admin MCP over TLS was not found: %v", err)
	}
}

// Setup asks only this host: a configured address it does not own is refused
// before anything is dialed, and so is a name in place of an address.
func TestSetupDoesNotAskAnAdminMCPAddressThatIsNotThisHosts(t *testing.T) {
	r := newAdminRig(t)
	old := hostAddrs
	dialed := false
	hostAddrs = func() ([]net.Addr, error) {
		return []net.Addr{&net.IPNet{IP: net.ParseIP("192.0.2.7"), Mask: net.CIDRMask(24, 32)}}, nil
	}
	t.Cleanup(func() { hostAddrs = old })
	r.template("127.0.0.1:6782", "remote")
	for addr, want := range map[string]string{
		"192.0.2.1:6782": "is not an address of this host",
		"node.test:6782": "only at an address, not the name",
	} {
		r.effective("AGENT_BUS_ADMIN_MCP_ADDR=" + addr)
		start := time.Now()
		if _, err := r.install(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", addr, err, want)
		}
		if time.Since(start) > adminMCPWait/2 {
			dialed = true
		}
	}
	if dialed {
		t.Error("setup waited on an address it should have refused at once")
	}
	if dial, err := adminMCPDial("192.0.2.7:6782"); err != nil || dial != "192.0.2.7:6782" {
		t.Errorf("an address of this host: %q, %v", dial, err)
	}
}

// A redirect is an answer, not a place to go: setup follows none, not even
// to another path on the same server, where a refusal would pass as up.
func TestSetupFollowsNoRedirectFromTheAdminMCP(t *testing.T) {
	r := newAdminRig(t)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/mcp" {
			http.Redirect(w, req, "/elsewhere", http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(s.Close)
	r.template(strings.TrimPrefix(s.URL, "http://"), "redirecting")
	if _, err := r.install(); err == nil {
		t.Fatal("setup followed a redirect to another path's refusal")
	}
}

// releaseCheck runs release.sh's own check_admin_mcp with systemd's settings
// stubbed, this host holding 192.0.2.7, and a curl spy that answers 401; it
// answers what curl was asked.
func releaseCheck(t *testing.T, settings string) []string {
	t.Helper()
	script, err := os.ReadFile("../../release.sh")
	if err != nil {
		t.Fatal(err)
	}
	fn := func(name string) string {
		s := string(script)
		i := strings.Index(s, "\n"+name+"() {")
		j := strings.Index(s[i+1:], "\n}\n")
		if i < 0 || j < 0 {
			t.Fatalf("release.sh has no %s", name)
		}
		return s[i+1 : i+1+j+3]
	}
	spy := filepath.Join(t.TempDir(), "curl.log")
	stubs := `systemctl(){ printf '%s\n' "$SETTINGS"; }
ip(){ printf '2: eth0    inet 192.0.2.7/24 brd 192.0.2.255 scope global eth0\n'; }
curl(){ printf '%s\n' "$*" >> "$SPY"; printf 401; }
seq(){ printf '1\n'; }
sleep(){ :; }
`
	cmd := exec.Command("bash", "-c", stubs+fn("loopback_literal")+fn("check_admin_mcp")+"check_admin_mcp")
	cmd.Env = append(os.Environ(), "SETTINGS="+settings, "SPY="+spy)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	calls, _ := os.ReadFile(spy)
	return strings.Fields(strings.TrimSpace(string(calls)))
}

// A release switch asks only this host, on a numeric port: a name that looks
// like loopback, a bad octet or port, or another host's address is not asked.
func TestReleaseSwitchAsksTheAdminMCPOnlyOnThisHost(t *testing.T) {
	for _, addr := range []string{"127.example.test:6782", "127.0.0.256:6782", "127.000.000.008:6782", "127.0.0.01:6782", "127.0.0.1:99999", "127.0.0.1:0", "127.0.0.1:x", "192.0.2.1:6782", "node.test:6782"} {
		if calls := releaseCheck(t, "AGENT_BUS_ADMIN_MCP_ADDR="+addr); len(calls) != 0 {
			t.Errorf("%s was asked: %v", addr, calls)
		}
	}
	for addr, want := range map[string]string{
		"127.0.0.1:6782": "http://127.0.0.1:6782/mcp",
		"0.0.0.0:6782":   "http://127.0.0.1:6782/mcp",
		"192.0.2.7:6782": "http://192.0.2.7:6782/mcp",
		"[::1]:6782":     "http://[::1]:6782/mcp",
	} {
		calls := releaseCheck(t, "AGENT_BUS_ADMIN_MCP_ADDR="+addr)
		if len(calls) == 0 || calls[0] != "-q" || !slices.Contains(calls, "--noproxy") || calls[len(calls)-1] != want {
			t.Errorf("%s: curl %v, want -q … --noproxy … %s", addr, calls, want)
		}
	}
}
