package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The admin MCP (docs/admin-mcp.md) is installed with the web face: the same
// account, the same walls, the unit shipped beside the web unit. It holds no
// credential; each request carries its caller's bus token.
const adminMCPUnitName = "agent-bus-admin-mcp.service"

// Where its unit and its record of the last start live; a test names its own.
var (
	adminMCPUnitPath    = "/etc/systemd/system/agent-bus-admin-mcp.service"
	adminMCPAppliedPath = "/etc/agent-bus/admin-mcp.applied"
	adminMCPEnv         = regexp.MustCompile(`(?m)^Environment=(AGENT_BUS_ADMIN_MCP_(?:ADDR|TLS_DIR))=(\S+)$`)
	// adminMCPWait is how long it has to answer after a start.
	adminMCPWait = 10 * time.Second
)

// adminMCPSteps is what installAdminMCP does, for --dry-run.
func adminMCPSteps(web string) []string {
	return []string{fmt.Sprintf("write %s from %s and start it, as %s", adminMCPUnitPath, filepath.Join(web, adminMCPUnitName), webAccount)}
}

// faceRuntime is what a face's unit executes: a release's compiled
// agent-bus-ts beside the web directory, or a checkout's system bun.
func faceRuntime(unit []byte, web string) (string, error) {
	runtime := bunPath
	if compiled := filepath.Join(filepath.Dir(web), "agent-bus-ts"); bytes.Contains(unit, []byte("@ROOT@/agent-bus-ts")) {
		runtime = compiled
	}
	if _, err := os.Stat(runtime); err != nil {
		if runtime == bunPath {
			return "", fmt.Errorf("%s is missing; install bun there and run setup again", bunPath)
		}
		return "", fmt.Errorf("the release's compiled face is missing: %w", err)
	}
	return runtime, nil
}

// installAdminMCP installs or refreshes the admin MCP's unit, after the web
// face, whose account it runs as. As for the web face, it is started only when
// something it reads changed or it is not running.
func installAdminMCP(web string) error {
	unit, err := os.ReadFile(filepath.Join(web, adminMCPUnitName))
	if err != nil {
		return fmt.Errorf("the release has no admin MCP unit: %w", err)
	}
	runtime, err := faceRuntime(unit, web)
	if err != nil {
		return err
	}
	paths, err := hostExecPaths(runtime)
	if err != nil {
		return err
	}
	unit = execPaths.ReplaceAll(webUnit(unit, web), []byte(paths))
	if err := os.WriteFile(adminMCPUnitPath+".new", unit, 0o644); err != nil {
		return err
	}
	if err := os.Rename(adminMCPUnitPath+".new", adminMCPUnitPath); err != nil {
		return err
	}
	// It runs ts-main.ts from the directory above the web code, which reaches
	// the MCP sources beside it; a release runs the compiled runtime.
	root := filepath.Dir(web)
	want, err := unitState([]string{adminMCPUnitPath, filepath.Join(root, "ts-main.ts"),
		filepath.Join(root, "internal", "capabilities", "capabilities.json"), filepath.Join(root, "internal", "version", "VERSION")},
		runtime, web, filepath.Join(root, "mcp"))
	if err != nil {
		return err
	}
	applied, _ := os.ReadFile(adminMCPAppliedPath)
	changed := string(applied) != want
	if changed {
		if err := run("systemctl", "daemon-reload"); err != nil {
			return err
		}
	}
	if err := run("systemctl", "enable", adminMCPUnitName); err != nil {
		return err
	}
	if changed || exec.Command("systemctl", "is-active", "--quiet", adminMCPUnitName).Run() != nil {
		if err := run("systemctl", "restart", adminMCPUnitName); err != nil {
			return err
		}
	}
	addr, tlsDir := adminMCPSettings(unit)
	if err := waitAdminMCP(addr, tlsDir, adminMCPWait); err != nil {
		return err
	}
	if changed {
		if err := os.MkdirAll(filepath.Dir(adminMCPAppliedPath), 0o755); err != nil {
			return err
		}
		return os.WriteFile(adminMCPAppliedPath, []byte(want), 0o644)
	}
	return nil
}

// adminMCPSettings is where the admin MCP listens and its TLS directory, as
// systemd runs it: the unit with any drop-in an operator added. The unit setup
// wrote is the answer only where systemd cannot say.
func adminMCPSettings(unit []byte) (addr, tlsDir string) {
	addr = "127.0.0.1:6782"
	set := func(key, value string) {
		switch key {
		case "AGENT_BUS_ADMIN_MCP_ADDR":
			addr = value
		case "AGENT_BUS_ADMIN_MCP_TLS_DIR":
			tlsDir = value
		}
	}
	for _, m := range adminMCPEnv.FindAllSubmatch(unit, -1) {
		set(string(m[1]), string(m[2]))
	}
	out, err := exec.Command("systemctl", "show", "-p", "Environment", "--value", adminMCPUnitName).Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		return addr, tlsDir
	}
	addr, tlsDir = "127.0.0.1:6782", ""
	for _, field := range strings.Fields(string(out)) {
		key, value, _ := strings.Cut(strings.Trim(field, `"`), "=")
		set(key, value)
	}
	return addr, tlsDir
}

// hostAddrs is this host's own addresses; a test names its own.
var hostAddrs = net.InterfaceAddrs

// adminMCPDial is the address setup asks the admin MCP at: loopback where it
// listens on every address or on localhost, and otherwise its address only if
// that is one of this host's own. Setup asks nothing on another host.
func adminMCPDial(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("AGENT_BUS_ADMIN_MCP_ADDR=%s: %w", addr, err)
	}
	switch host {
	case "", "0.0.0.0", "localhost":
		return net.JoinHostPort("127.0.0.1", port), nil
	case "::":
		return net.JoinHostPort("::1", port), nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return "", fmt.Errorf("AGENT_BUS_ADMIN_MCP_ADDR=%s: setup checks the admin MCP only at an address, not the name %q", addr, host)
	}
	if !ip.IsLoopback() {
		own, err := hostAddrs()
		if err != nil {
			return "", err
		}
		if !slices.ContainsFunc(own, func(a net.Addr) bool { n, ok := a.(*net.IPNet); return ok && n.IP.Equal(ip) }) {
			return "", fmt.Errorf("AGENT_BUS_ADMIN_MCP_ADDR=%s is not an address of this host; setup does not ask it", addr)
		}
	}
	return net.JoinHostPort(ip.String(), port), nil
}

// probeName is a name for the Host header and TLS server name: a DNS name or
// an address, nothing a URL would read as more.
var probeName = regexp.MustCompile(`^[A-Za-z0-9.-]+$|^[0-9A-Fa-f:.]+$`)

// adminMCPProbe is how setup asks the admin MCP: over plain HTTP on loopback;
// over TLS by a name its certificate covers, since it answers no other, always
// dialed at adminMCPDial's address. Nothing is sent that needs the certificate
// checked; no proxy is used and no redirect followed.
func adminMCPProbe(addr, tlsDir string) (string, *http.Client, error) {
	dial, err := adminMCPDial(addr)
	if err != nil {
		return "", nil, err
	}
	_, port, _ := net.SplitHostPort(dial)
	transport := &http.Transport{
		Proxy:           nil,
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, dial)
		},
	}
	client := &http.Client{Timeout: time.Second, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if tlsDir == "" {
		return "http://" + dial + "/mcp", client, nil
	}
	data, err := os.ReadFile(filepath.Join(tlsDir, "cert.pem"))
	if err != nil {
		return "", nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return "", nil, fmt.Errorf("%s holds no certificate", filepath.Join(tlsDir, "cert.pem"))
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", nil, err
	}
	var name string
	switch {
	case len(cert.DNSNames) > 0:
		name = strings.Replace(cert.DNSNames[0], "*", "setup-probe", 1)
	case len(cert.IPAddresses) > 0:
		name = cert.IPAddresses[0].String()
	default:
		return "", nil, errors.New("the admin MCP's certificate names no host or address")
	}
	if !probeName.MatchString(name) {
		return "", nil, fmt.Errorf("the admin MCP's certificate name %q is not a host name", name)
	}
	return "https://" + net.JoinHostPort(name, port) + "/mcp", client, nil
}

// waitAdminMCP asks the admin MCP with no token, and takes its refusal, 401,
// as the answer that it is up: setup holds no token to send, and needs none.
func waitAdminMCP(addr, tlsDir string, timeout time.Duration) error {
	url, client, err := adminMCPProbe(addr, tlsDir)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if r, err := client.Post(url, "application/json", nil); err == nil {
			r.Body.Close()
			if r.StatusCode == http.StatusUnauthorized {
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	out, _ := exec.Command("systemctl", "status", "--no-pager", adminMCPUnitName).CombinedOutput()
	return errors.New("agent-bus-admin-mcp did not refuse a request with no token at " + url + ":\n" + string(out))
}
