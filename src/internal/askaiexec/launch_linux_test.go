package askaiexec

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if MaybeRunHelper() {
		return
	}
	if os.Args[0] == channelInside && len(os.Args) == 3 && os.Args[1] == "ask-ai-native" {
		if err := runNativeSinkProbe(Runtime(os.Args[2])); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if os.Args[0] == channelInside {
		if err := runFixtureChannel(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if os.Args[0] == claudeInside {
		if err := runFakeClaude(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

type fixtureInputs struct {
	BusSocket  string
	Credential string
	BusTCP     string
	TmuxSocket string
	WorkPrefix string
}

type confinementReport struct {
	ClaudeArgv      []string
	MCPNegotiation  string
	UnixSockets     []string
	Mounts          []string
	BusFile         bool
	BusUnix         bool
	HostTCP         bool
	HostPublic      bool
	Private         bool
	HostTmux        bool
	CredEnv         bool
	ChildLeaked     bool
	BridgeEnv       string
	ChannelError    string
	ManagedEntries  []string
	ManagedReadOnly bool
	RuntimeMode     fs.FileMode
	InheritedSocket bool
	PublicHTTP      string
	PublicLiteral   string
	PublicHTTPS     string
	Sinks           sinkReport
}

func runFakeClaude() error {
	profile := os.Getenv("CLAUDE_CONFIG_DIR")
	data, err := os.ReadFile(filepath.Join(profile, "fixture.json"))
	if err != nil {
		return err
	}
	var input fixtureInputs
	if err := json.Unmarshal(data, &input); err != nil {
		return err
	}
	report := confinementReport{
		ClaudeArgv:     os.Args,
		MCPNegotiation: os.Getenv("MCP_PROTOCOL_NEGOTIATION"),
		BusUnix:        canDial("unix", input.BusSocket),
		HostTmux:       canDial("unix", input.TmuxSocket),
		HostTCP:        canDial("tcp", input.BusTCP),
		BridgeEnv:      os.Getenv("AGENT_BUS_ASK_AI_BRIDGE"),
	}
	_, err = os.ReadFile(input.Credential)
	report.BusFile = err == nil
	if err := exerciseChannel(); err != nil {
		report.ChannelError = err.Error()
	}
	entries, err := os.ReadDir(filepath.Dir("/etc/claude-code/managed-settings.json"))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		report.ManagedEntries = append(report.ManagedEntries, entry.Name())
	}
	settings, err := os.OpenFile("/etc/claude-code/managed-settings.json", os.O_WRONLY, 0)
	if err == nil {
		settings.Close()
	}
	report.ManagedReadOnly = errors.Is(err, syscall.EROFS)
	for _, key := range []string{"AGENT_BUS_TOKEN", "AGENT_BUS_SESSION_FILE", "ANTHROPIC_API_KEY", "SSH_AUTH_SOCK", "TMUX"} {
		_, seen := os.LookupEnv(key)
		report.CredEnv = report.CredEnv || seen
	}
	child := exec.Command("/usr/bin/sh", "-c",
		`test -S "$1" || test -r "$2" || test "${AGENT_BUS_TOKEN+x}" = x`, "sh", input.BusSocket, input.Credential)
	err = child.Run()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return fmt.Errorf("spawned shell could not check the boundary: %w", err)
	}
	report.ChildLeaked = err == nil
	if stat, err := os.Stat(os.Getenv("XDG_RUNTIME_DIR")); err == nil {
		report.RuntimeMode = stat.Mode().Perm()
	}

	report.UnixSockets, err = visibleSockets()
	if err != nil {
		return err
	}
	mountInfo, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(strings.TrimSpace(string(mountInfo)), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			return errors.New("malformed mountinfo")
		}
		report.Mounts = append(report.Mounts, fields[4])
	}

	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return err
	}
	for _, fd := range fds {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", fd.Name()))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		report.InheritedSocket = report.InheritedSocket || strings.HasPrefix(target, "socket:[")
	}
	report.PublicHTTP, _ = fakeFetch("http://public.example/a")
	report.PublicLiteral, _ = fakeFetch("http://8.8.8.8/a")
	report.PublicHTTPS, _ = fakeFetch("https://public.example/b")
	ownBody, _ := fakeFetch("http://own.example/")
	privateBody, _ := fakeFetch("http://private.example/")
	report.HostPublic = ownBody == "host-bus"
	report.Private = privateBody == "host-bus"

	report.Sinks = probeSinks("", profile)

	out, err := json.Marshal(report)
	if err != nil {
		return err
	}
	reportPath := filepath.Join(profile, ".result")
	if err := os.WriteFile(reportPath, out, 0600); err != nil {
		return err
	}
	if err := os.Rename(reportPath, filepath.Join(profile, "result.json")); err != nil {
		return err
	}
	// Stay attached so the test can exercise Close on a running session.
	time.Sleep(30 * time.Second)
	return nil
}

func fakeFetch(target string) (string, error) {
	proxy, err := url.Parse(os.Getenv("HTTPS_PROXY"))
	if err != nil {
		return "", err
	}
	transport := &http.Transport{
		Proxy: http.ProxyURL(proxy),
		// The only TLS peer here is the local test fixture.
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
		DisableKeepAlives: true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second}
	resp, err := client.Get(target)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	return string(data), err
}

func canDial(network, addr string) bool {
	conn, err := net.DialTimeout(network, addr, 300*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func TestLaunchConfinesRuntime(t *testing.T) {
	for _, tool := range []string{"bwrap", "tmux"} {
		if _, err := trustedTool(tool); err != nil {
			t.Skipf("SKIP real Ask AI confinement: %v", err)
		}
	}
	dir := testScratch(t)
	bwrap, _ := trustedTool("bwrap")
	preflight := exec.Command(bwrap, "--unshare-all", "--unshare-user", "--disable-userns", "--ro-bind", "/usr", "/usr", "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64", "--", "/usr/bin/true")
	if output, err := preflight.CombinedOutput(); err != nil {
		t.Skipf("SKIP real Ask AI confinement: user namespaces unavailable: %v (%s)", err, output)
	}
	profile := filepath.Join(dir, "profile")
	if err := os.Mkdir(profile, 0700); err != nil {
		t.Fatal(err)
	}
	seedSinks(t, "", profile)
	bridge := filepath.Join(dir, "bridge")
	bus := filepath.Join(dir, "bus")
	tmux := filepath.Join(dir, "tmux")
	credential := filepath.Join(dir, "cred")
	if err := os.WriteFile(credential, []byte("fixture-credential"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"AGENT_BUS_TOKEN", "AGENT_BUS_SESSION_FILE", "ANTHROPIC_API_KEY", "SSH_AUTH_SOCK"} {
		t.Setenv(key, "fixture-credential")
	}
	answer := channelFixture(t, bridge)
	listenFixture(t, bus, "bus-available")

	localBus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "host-bus")
	}))
	defer localBus.Close()
	https := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "public-https-fixture")
	}))
	defer https.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "public-http-fixture")
	}))
	defer plain.Close()

	input := fixtureInputs{BusSocket: bus, Credential: credential, BusTCP: localBus.Listener.Addr().String(),
		TmuxSocket: tmux, WorkPrefix: filepath.Join(dir, ".ask-ai-")}
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "fixture.json"), data, 0600); err != nil {
		t.Fatal(err)
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ip := netip.MustParseAddr("8.8.8.8")
	own := netip.MustParseAddr("93.184.216.34")
	private := netip.MustParseAddr("10.2.3.4")
	policy := egressPolicy{
		resolve: func(_ context.Context, _, name string) ([]netip.Addr, error) {
			switch name {
			case "public.example.":
				return []netip.Addr{ip}, nil
			case "own.example.":
				return []netip.Addr{own}, nil
			case "private.example.":
				return []netip.Addr{private}, nil
			default:
				return nil, fmt.Errorf("unexpected fixture DNS name %s", name)
			}
		},
		local: func() ([]net.Addr, error) {
			_, current, err := net.ParseCIDR(own.String() + "/32")
			return []net.Addr{current}, err
		},
		dial: func(ctx context.Context, _, addr string) (net.Conn, error) {
			var fixture net.Addr
			switch addr {
			case net.JoinHostPort(ip.String(), "443"):
				fixture = https.Listener.Addr()
			case net.JoinHostPort(ip.String(), "80"):
				fixture = plain.Listener.Addr()
			case net.JoinHostPort(own.String(), "80"), net.JoinHostPort(private.String(), "80"):
				fixture = localBus.Listener.Addr()
			default:
				return nil, fmt.Errorf("unexpected fixture dial %s", addr)
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp", fixture.String())
		},
	}

	managed := filepath.Join(dir, "etc", "claude-code", "managed-settings.json")
	if err := os.MkdirAll(filepath.Dir(managed), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(managed, []byte(fixtureManagedJSON), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(managed), "other.json"), []byte("fixture-private"), 0600); err != nil {
		t.Fatal(err)
	}
	// Bubblewrap mounts a real, writable scratch file. Model the production
	// root ownership so the fixture runs without creating files under /etc
	// or using sudo. A separate test exercises each trust decision.
	managedStat := func(path string) (managedMetadata, error) {
		if path != managed {
			return managedMetadata{mode: fs.ModeDir | 0755}, nil
		}
		entry, err := readManagedMetadata(path)
		entry.uid = 0
		return entry, err
	}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const sessionID = "72300000-0000-4000-8000-000000000001"
	process, err := launch(ctx, Options{
		ClaudeSessionID: sessionID,
		ClaudePath:      self, ClaudeConfigDir: profile, BridgeSocket: bridge,
		TmuxSocket: tmux, TmuxSession: "scratch-test", ChannelEntry: self,
	}, policy, managed, managedStat)
	if err != nil {
		t.Fatalf("a confined session with exactly two approved sockets must start: %v", err)
	}
	defer process.Close()
	got := waitReport(t, ctx, process, profile)
	assertSinks(t, "", profile, got.Sinks)
	wantClaudeArgv := []string{"/opt/ask-ai/claude",
		"--session-id", sessionID,
		"--channels", "plugin:agent-bus@agent-bus-local",
		"--tools", "WebSearch,WebFetch,Read,Glob,Grep",
		"--allowedTools", "WebSearch,WebFetch,Read,Glob,Grep,mcp__plugin_agent-bus_agent-bus__reply,mcp__plugin_agent-bus_agent-bus__propose",
	}
	if !slices.Equal(got.ClaudeArgv, wantClaudeArgv) {
		t.Errorf("confined Claude exec argv = %q, want %q", got.ClaudeArgv, wantClaudeArgv)
	}
	if got.MCPNegotiation != "legacy" {
		t.Errorf("confined Claude MCP negotiation = %q, want legacy", got.MCPNegotiation)
	}
	if got.BusFile || got.BusUnix || got.HostTmux || got.ChildLeaked || got.InheritedSocket {
		t.Errorf("host Bus sockets, tmux control and the credential file must be hidden: %+v", got)
	}
	if got.CredEnv {
		t.Error("a credential/control environment variable reached the confined runtime")
	}
	if got.HostTCP {
		t.Error("the host Bus TCP endpoint must be unreachable from the network namespace")
	}
	if got.HostPublic {
		t.Error("Bus via the node's public IP must be unreachable through the proxy")
	}
	if got.Private {
		t.Error("the private address must be unreachable through the proxy")
	}
	if got.BridgeEnv != bridgeInside || got.RuntimeMode != 0700 {
		t.Errorf("bridge or private runtime boundary: env=%q mode=%#o", got.BridgeEnv, got.RuntimeMode)
	}
	if got.ChannelError != "" {
		t.Errorf("confined channel did not negotiate and return the marker: %s", got.ChannelError)
	} else {
		select {
		case err := <-answer:
			if err != nil {
				t.Error(err)
			}
		case <-ctx.Done():
			t.Error("the host bridge did not receive the marked channel reply")
		}
	}
	if !got.ManagedReadOnly || !slices.Equal(got.ManagedEntries, []string{"managed-settings.json"}) {
		t.Errorf("only the read-only managed settings file may appear in /etc/claude-code: entries=%v read-only=%v",
			got.ManagedEntries, got.ManagedReadOnly)
	}
	if got.PublicHTTP != "public-http-fixture" || got.PublicLiteral != "public-http-fixture" || got.PublicHTTPS != "public-https-fixture" {
		t.Errorf("public HTTP and HTTPS fixtures must be reachable only through egress: HTTP=%q literal=%q HTTPS=%q", got.PublicHTTP, got.PublicLiteral, got.PublicHTTPS)
	}
	if want := []string{bridgeInside, egressInside}; !slices.Equal(got.UnixSockets, want) {
		t.Errorf("runtime saw more than the two allowed Unix sockets: %v", got.UnixSockets)
	}
	sinkMounts := map[string]bool{}
	for _, sink := range Sinks("") {
		sinkMounts[profileInside+"/"+sink.Path] = true
	}
	for mount := range sinkMounts {
		if !slices.Contains(got.Mounts, mount) {
			t.Errorf("profile sink is not a mount of its own inside: %s", mount)
		}
	}
	for _, mount := range got.Mounts {
		if sinkMounts[mount] {
			continue
		}
		switch mount {
		case "/", "/dev", "/dev/pts", "/dev/null", "/dev/zero", "/dev/full", "/dev/random", "/dev/urandom",
			"/dev/tty", "/dev/console", "/proc", "/tmp", bridgeInside, egressInside, claudeInside, channelInside,
			helperInside, profileInside, managedSettingsPath, "/usr/bin", "/usr/lib", "/usr/lib64", "/usr/share/terminfo",
			"/usr/share/ca-certificates", "/usr/share/pki", "/etc/ssl/certs", "/etc/pki/ca-trust/extracted", "/etc/pki/tls/certs":
			// Expected mount points only.
		default:
			if !strings.HasPrefix(mount, input.WorkPrefix) || filepath.Base(mount) != "w" {
				t.Errorf("unexpected bind mount visible inside: %s", mount)
			}
		}
	}
	for _, required := range []string{bridgeInside, egressInside, profileInside, claudeInside, channelInside, managedSettingsPath} {
		if !slices.Contains(got.Mounts, required) {
			t.Errorf("required bind mount is missing inside: %s", required)
		}
	}
	if err := process.Close(); err != nil {
		t.Fatalf("close a running session: %v", err)
	}
	// tmux can leave a stale socket inode after its server exits.
	for end := time.Now().Add(time.Second); canDial("unix", tmux); {
		if time.Now().After(end) {
			t.Fatal("tmux control endpoint is still listening after Close")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitReport(t *testing.T, ctx context.Context, p *Process, profile string) confinementReport {
	t.Helper()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		path := filepath.Join(profile, "result.json")
		if data, err := os.ReadFile(path); err == nil {
			var report confinementReport
			if err := json.Unmarshal(data, &report); err != nil {
				t.Fatal(err)
			}
			return report
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case <-p.Done():
			t.Fatal("fake Claude exited before reporting inside the sandbox")
		case <-ctx.Done():
			t.Fatal("fake Claude did not report inside the sandbox by the deadline")
		case <-tick.C:
		}
	}
}

func listenFixture(t *testing.T, path, payload string) {
	t.Helper()
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			io.WriteString(conn, payload)
			conn.Close()
		}
	}()
}

func testScratch(t *testing.T) string {
	t.Helper()
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// Use the main checkout's tmp so paths stay short, even in worktrees.
	for {
		if info, err := os.Stat(filepath.Join(root, ".git")); err == nil && info.IsDir() {
			break
		}
		parent := filepath.Dir(root)
		if parent == root {
			t.Fatal("could not find the checkout for scratch-only confinement fixtures")
		}
		root = parent
	}
	base := filepath.Join(root, "tmp")
	if err := os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(base, "ask-ai-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}
