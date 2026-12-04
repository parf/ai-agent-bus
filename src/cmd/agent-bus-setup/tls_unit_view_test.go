package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

func TestSetupRefusesTLSHiddenByTheRewrittenUnit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd daemon unit")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	masked := filepath.Join(root, "tmp")
	if err := os.Mkdir(masked, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(masked, "tls")
	carryTLSFixture(t, path)
	unitFile := filepath.Join(root, "agent-busd.service")
	unit := unitFor("/old/agent-busd", "127.0.0.1:6767", "fixture@h", nil, path)
	if err := os.WriteFile(unitFile, []byte(unit), 0o600); err != nil {
		t.Fatal(err)
	}
	probe := exec.Command(os.Args[0], "-test.run=^TestSetupTLSJobFixture$")
	probe.Env = append(os.Environ(), "AB_SETUP_TLS_JOB="+unitFile, "AB_SETUP_TLS_MASK="+masked, "AB_SETUP_TLS_MODE=", "AGENT_BUS_TLS_DIR=")
	out, err := probe.CombinedOutput()
	if err == nil || !strings.Contains(string(out), path) || !strings.Contains(string(out), "PrivateTmp=yes") ||
		strings.Contains(string(out), "ExecStart=") {
		t.Fatalf("setup did not refuse the TLS directory hidden by PrivateTmp=yes: %v\n%s", err, out)
	}
	if got, err := os.ReadFile(unitFile); err != nil || string(got) != unit {
		t.Fatalf("setup changed the installed unit: %v", err)
	}
}

func TestRewrittenLinuxUnitRefusesTLSLinksThatCrossAHiddenPath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	masked := filepath.Join(root, "home")
	safe := filepath.Join(root, "home-backup")
	if err := os.Mkdir(masked, 0o700); err != nil {
		t.Fatal(err)
	}
	carryTLSFixture(t, safe)
	inner := filepath.Join(masked, "inner")
	if err := os.Symlink(safe, inner); err != nil {
		t.Fatal(err)
	}
	outer := filepath.Join(root, "outer")
	if err := os.Symlink(filepath.Join("home", "inner"), outer); err != nil {
		t.Fatal(err)
	}
	masks := []daemonTLSMask{{masked, "ProtectHome=yes"}}
	c := tlsChoice{dir: safe, carried: true}
	if err := c.checkTLSUnitPaths(masks); err != nil {
		t.Fatalf("the similarly named visible directory was refused: %v", err)
	}
	c.dir = outer
	if err := c.checkTLSUnitPaths(masks); err == nil || !strings.Contains(err.Error(), outer) ||
		!strings.Contains(err.Error(), "ProtectHome=yes") {
		t.Fatalf("setup accepted a TLS link that traverses the hidden directory: %v", err)
	}
	c.dir = safe
	cert := filepath.Join(safe, tlsdir.CertFile)
	movedCert := filepath.Join(masked, tlsdir.CertFile)
	if err := os.Rename(cert, movedCert); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(movedCert, cert); err != nil {
		t.Fatal(err)
	}
	if err := c.checkTLSUnitPaths(masks); err == nil || !strings.Contains(err.Error(), safe) ||
		!strings.Contains(err.Error(), "ProtectHome=yes") {
		t.Fatalf("setup accepted a certificate link into the hidden directory: %v", err)
	}
}
