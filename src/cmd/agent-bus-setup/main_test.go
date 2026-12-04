package main

import (
	"flag"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The daemon's unit runs no web face since 0.8.50: that is its own unit, so
// the daemon keeps no cgroup delegation and no --web.
func TestTheDaemonUnitRunsNoWebFace(t *testing.T) {
	unit := unitFor("/program/agent-busd", "127.0.0.1:6767", "owner@example", nil, "")
	if strings.Count(unit, "CapabilityBoundingSet=CAP_CHOWN") != 1 {
		t.Error("the daemon unit lost its one capability")
	}
	if strings.Count(unit, " --syslog") != 1 {
		t.Fatal("managed daemon unit must explicitly enable host syslog")
	}

	for _, gone := range []string{"Delegate", " --web"} {
		if strings.Contains(unit, gone) {
			t.Errorf("the daemon unit still has %q", gone)
		}
	}
}

// Setup installs the logrotate rule for the three logs, on a host with no
// logrotate.d yet too, rotating them in place as the daemon's account.
func TestSetupInstallsTheLogrotateRule(t *testing.T) {
	path := filepath.Join(t.TempDir(), "etc", "logrotate.d", "agent-bus")
	if err := installLogrotate(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("no logrotate rule was written: %v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("the rule is mode %o, not 644", info.Mode().Perm())
	}
	body, _ := os.ReadFile(path)
	for _, line := range []string{"/var/log/agent-bus/*.log {", "copytruncate", "su agent-busd adm"} {
		if !strings.Contains(string(body), line) {
			t.Errorf("the rule lacks %q:\n%s", line, body)
		}
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := installLogrotate(path); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("reinstalled rule is mode %o, not 644", info.Mode().Perm())
	}
}

// One rule for one log set: what setup writes is the tracked rule on the shelf
// (src/maintenance/agent-bus.logrotate, daily, 10 MiB, three archives), byte for
// byte, so repeating setup never swaps the node's rule for another.
func TestSetupWritesTheTrackedLogrotateRuleByteForByte(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("..", "..", "maintenance", "agent-bus.logrotate"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "logrotate.d", "agent-bus")
	if err := installLogrotate(path); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(want) {
		t.Fatalf("setup's rule differs from the tracked one:\n--- setup\n%s--- tracked\n%s", got, want)
	}
	for _, line := range []string{"daily", "maxsize 10M", "rotate 3"} {
		if !strings.Contains(string(got), line) {
			t.Errorf("the rule lacks %q:\n%s", line, got)
		}
	}
}

// The daemon's unit names the account's authorized_keys and the credential
// program beside the installed daemon, so a key pasted in the web face lands
// where sshd reads it and reaches the program agent-bus-admin names.
func TestTheDaemonUnitTakesKeysFromTheWebFace(t *testing.T) {
	unit := unitFor("/usr/local/bin/agent-busd", "127.0.0.1:6767", "owner@example", nil, "")
	if !strings.Contains(unit, " --ssh-keys "+svcHome+"/.ssh/authorized_keys --ssh-token /usr/local/bin/agent-bus-token") {
		t.Fatalf("the unit does not pass the key file and program:\n%s", unit)
	}
}

// The web unit setup installs is the one the release ships: its account, no
// capabilities, loopback only, and the shared socket.
func TestTheWebUnitIsLockedDown(t *testing.T) {
	unit, err := os.ReadFile("../../web/agent-bus-web.service")
	if err != nil {
		t.Fatal(err)
	}
	unit = webUnit(unit, "/fixture/web")
	for _, want := range []string{
		"User=agent-bus-web", "\nCapabilityBoundingSet=\n", "NoNewPrivileges=yes", "ProtectSystem=strict",
		"IPAddressDeny=any", "IPAddressAllow=localhost", "Environment=AGENT_BUS_ADDR=/run/agent-bus/bus.sock",
		"Environment=AGENT_BUS_WEB_ADDR=127.0.0.1:6780", "ExecStart=/usr/bin/bun run /fixture/web/server.ts",
		"MemoryMax=256M", "TasksMax=64", "NoExecPaths=/",
	} {
		if !strings.Contains(string(unit), want) {
			t.Errorf("the web unit lacks %q", want)
		}
	}
	if m := webAddr.FindSubmatch(unit); m == nil || string(m[1]) != "127.0.0.1:6780" {
		t.Errorf("setup reads the web address as %q", m)
	}
}

// A release's unit (build.sh rewrites it) runs the compiled face from the
// release root, the directory that holds web/.
func TestTheReleaseWebUnitRunsTheCompiledFace(t *testing.T) {
	template := []byte("ExecStart=@ROOT@/agent-bus-ts web\nWorkingDirectory=@WEB_DIR@\nExecPaths=@ROOT@/agent-bus-ts /usr/lib64/libc.so.6\n")
	unit := string(webUnit(template, "/usr/local/lib/agent-bus/current/web"))
	for _, want := range []string{"ExecStart=/usr/local/lib/agent-bus/current/agent-bus-ts web\n",
		"WorkingDirectory=/usr/local/lib/agent-bus/current/web\n", "ExecPaths=/usr/local/lib/agent-bus/current/agent-bus-ts "} {
		if !strings.Contains(unit, want) {
			t.Errorf("release web unit lacks %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "@") {
		t.Errorf("a placeholder survived:\n%s", unit)
	}
}

func TestWebDirFollowsTheCurrentRelease(t *testing.T) {
	withInstallPaths(t)
	if got := webDirFor(filepath.Join(installRoot, "releases", "0.8.50-abc", "agent-busd")); got != filepath.Join(installRoot, "current", "web") {
		t.Errorf("a packaged release's web: %s", got)
	}
	if got := webDirFor("/usr/local/src/x/src/agent-busd"); got != "/usr/local/src/x/src/web" {
		t.Errorf("an explicit build's web: %s", got)
	}
}

func TestFirstUserWaitsForTheCredentialSocket(t *testing.T) {
	path := filepath.Join(shortSocketDir(t), "account.sock")
	ready := make(chan net.Listener, 1)
	go func() {
		time.Sleep(20 * time.Millisecond)
		l, err := listenTestUnix(t, path)
		if err != nil {
			ready <- nil
			return
		}
		ready <- l
	}()
	if err := waitForSocket(path, time.Second); err != nil {
		t.Fatal(err)
	}
	l := <-ready
	if l == nil {
		t.Fatal("fixture listener failed")
	}
	l.Close()

	regular := filepath.Join(t.TempDir(), "not-a-socket")
	if err := os.WriteFile(regular, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := waitForSocket(regular, 25*time.Millisecond); err == nil {
		t.Fatal("regular file satisfied the credential-socket wait")
	}
}

// ldd's lines name each library by path; the unit may execute those alone.
func TestExecPathsComeFromTheLibrariesBunLinks(t *testing.T) {
	out := []byte("\tlinux-vdso.so.1 (0x00007ffd)\n\tlibc.so.6 => /lib64/libc.so.6 (0x00007f)\n\t/lib64/ld-linux-x86-64.so.2 (0x00007f)\n")
	var got []string
	for _, m := range lddPath.FindAllSubmatch(out, -1) {
		got = append(got, string(m[1]))
	}
	if strings.Join(got, " ") != "/lib64/libc.so.6 /lib64/ld-linux-x86-64.so.2" {
		t.Fatalf("libraries read from ldd: %v", got)
	}
	dir := t.TempDir()
	fakeLdd(t, dir)
	withToolDirs(t, dir)
	lib, err := filepath.EvalSymlinks(filepath.Join(dir, "ldd"))
	if err != nil {
		t.Fatal(err)
	}
	if p, err := hostExecPaths("/opt/fixture/bun"); err != nil || p != "ExecPaths=/opt/fixture/bun "+lib {
		t.Fatalf("exec paths from ldd: %q %v", p, err)
	}
}

// A root hint names setup by the path it was found on: RHEL's sudo
// secure_path leaves /usr/local/bin out, so a bare name would not be found.
func TestSudoLineNamesSetupByItsPath(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "agent-bus-setup"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	saved := os.Args
	defer func() { os.Args = saved }()
	os.Args = []string{"agent-bus-setup", "--runner", "install"}
	if got, want := sudoLine(), "sudo "+filepath.Join(bin, "agent-bus-setup")+" --runner install"; got != want {
		t.Fatalf("sudoLine() = %q, want %q", got, want)
	}
	os.Args = []string{"./agent-bus-setup", "--upgrade"}
	if got, want := sudoLine(), "sudo ./agent-bus-setup --upgrade"; got != want {
		t.Fatalf("a path as given changed: sudoLine() = %q, want %q", got, want)
	}
}

func TestSetupRejectsRetiredOptionsBeforeActions(t *testing.T) {
	oldArgs, oldFlags := os.Args, flag.CommandLine
	defer func() { os.Args = oldArgs; flag.CommandLine = oldFlags }()
	for _, args := range [][]string{{"--reinstall"}, {"-owner", "owner@test"}, {"-h"}, {"-help"}} {
		fs := flag.NewFlagSet("setup", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		flag.CommandLine = fs
		os.Args = append([]string{"setup"}, args...)
		if err := setup(); err == nil {
			t.Fatalf("retired option accepted: %v", args)
		}
		for _, name := range []string{"upgrade", "recover", "owner", "tls"} {
			if fs.Lookup(name) == nil {
				t.Fatalf("current option %s missing", name)
			}
		}
	}
}

func TestSetupRejectsPositionalsBeforeActions(t *testing.T) {
	oldArgs, oldFlags := os.Args, flag.CommandLine
	defer func() { os.Args, flag.CommandLine = oldArgs, oldFlags }()
	for _, args := range [][]string{{"--print-unit", "--tls", "off", "junk"}, {"--runner", "install", "--dry-run", "--tls", "off", "junk", "-retired"}} {
		fs := flag.NewFlagSet("setup", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		flag.CommandLine = fs
		os.Args = append([]string{"setup"}, args...)
		if err := setup(); err == nil || !strings.Contains(err.Error(), "unexpected positional arguments") {
			t.Fatalf("positional input reached action: %v: %v", args, err)
		}
	}
}
