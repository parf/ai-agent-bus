package main

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	adminMCPAddr        = regexp.MustCompile(`(?m)^Environment=AGENT_BUS_ADMIN_MCP_ADDR=(\S+)$`)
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
	addr := "127.0.0.1:6782"
	if m := adminMCPAddr.FindSubmatch(unit); m != nil {
		addr = string(m[1])
	}
	if err := waitAdminMCP(addr, adminMCPWait); err != nil {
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

// waitAdminMCP asks the admin MCP with no token, and takes its refusal, 401,
// as the answer that it is up: setup holds no token to send, and needs none.
// Plain HTTP first, as setup installs it on loopback; then TLS, where an
// operator gave it a certificate, without checking it, since nothing is sent.
func waitAdminMCP(addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	plain := &http.Client{Timeout: time.Second}
	secure := &http.Client{Timeout: time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	for time.Now().Before(deadline) {
		for scheme, client := range map[string]*http.Client{"http": plain, "https": secure} {
			r, err := client.Post(scheme+"://"+addr+"/mcp", "application/json", nil)
			if err != nil {
				continue
			}
			r.Body.Close()
			if r.StatusCode == http.StatusUnauthorized {
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	out, _ := exec.Command("systemctl", "status", "--no-pager", adminMCPUnitName).CombinedOutput()
	return errors.New("agent-bus-admin-mcp did not refuse a request with no token at " + addr + "/mcp:\n" + string(out))
}
