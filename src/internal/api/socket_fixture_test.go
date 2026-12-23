package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func init() { BlockHostSocketsForTests() }

func TestHostSocketGuardBlocksDiscoveryAndExplicitDial(t *testing.T) {
	for _, path := range []string{linuxRuntimeDir, darwinRuntimeDir, "/var/run/agent-bus"} {
		if err := checkHostTestSocket(filepath.Join(path, sharedSocket)); !errors.Is(err, errHostTestSocket) {
			t.Errorf("installed path %s must be blocked, got %v", path, err)
		}
	}

	// Exercise both live dial paths with a disposable listener posing as
	// the original XDG daemon. Installed path checks above never dial.
	xdg := shortSocketDir(t)
	dir := filepath.Join(xdg, "agent-bus")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, sharedSocket)
	listener, err := listenTestUnix(t, socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	alias := filepath.Join(xdg, "socket-alias")
	if err := os.Symlink(socket, alias); err != nil {
		t.Fatal(err)
	}
	blocked := hostSocketTestDirs(xdg, "")
	saved := hostTestSocketDirs.Swap(&blocked)
	t.Cleanup(func() { hostTestSocketDirs.Store(saved) })

	if _, err := discoverSocket([]SocketDir{{Path: dir}}, "", true, os.Getuid()); err == nil || !strings.Contains(err.Error(), errHostTestSocket.Error()) {
		t.Errorf("discovery must report the guarded XDG socket, got %v", err)
	}
	for _, path := range []string{socket, alias} {
		client, base := Dial(path)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/status", nil)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if resp != nil {
			resp.Body.Close()
		}
		cancel()
		if !errors.Is(err, errHostTestSocket) {
			t.Errorf("explicit dial %s must report the protected XDG socket, got %v", path, err)
		}
	}
}

// A macOS user install binds below the account's home, or below XDG_STATE_HOME.
// Children have a home and a state directory of the fixture's: the host's stay
// blocked there, and the fixture's own can be used.
func TestHostSocketGuardKnowsTheUserInstallInEveryChild(t *testing.T) {
	const stage, original = "AB_GUARD_STAGE", "/original/state"
	if os.Getenv(stage) == "" {
		account, err := user.Current()
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("AB_GUARD_HOME", account.HomeDir)
	}
	child := func(next, home, state string) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHostSocketGuardKnowsTheUserInstallInEveryChild$", "-test.v")
		cmd.Env = append(os.Environ(), stage+"="+next, "HOME="+home, "XDG_STATE_HOME="+state)
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "stage "+next+" checked") {
			t.Errorf("stage %s: %v\n%s", next, err, out)
		}
	}
	blocked := func(dir string) bool {
		return errors.Is(checkHostTestSocket(filepath.Join(dir, "user-tester.sock")), errHostTestSocket)
	}
	real := filepath.Join(os.Getenv("AB_GUARD_HOME"), ".local/state/agent-bus")
	if !blocked(real) {
		t.Errorf("the user install's %s must be blocked", real)
	}
	switch os.Getenv(stage) {
	case "":
		saved := os.Getenv(hostStateMemo)
		defer os.Setenv(hostStateMemo, saved)
		os.Unsetenv(hostStateMemo) // the child is as go test starts it, with a state directory of the host's
		child("first", shortSocketDir(t), original)
		return
	case "first":
		child("second", shortSocketDir(t), shortSocketDir(t))
	case "second":
		for _, base := range []string{filepath.Join(os.Getenv("HOME"), ".local/state"), os.Getenv("XDG_STATE_HOME")} {
			dir := filepath.Join(base, "agent-bus")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			listener, err := listenTestUnix(t, filepath.Join(dir, "user-tester.sock"))
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			if got, err := discoverSocket([]SocketDir{{Path: dir}}, "tester", false, os.Getuid()); err != nil {
				t.Errorf("a fixture's own socket in %s cannot be used: %q, %v", dir, got, err)
			}
		}
	}
	if !blocked(filepath.Join(original, "agent-bus")) {
		t.Errorf("the host's XDG_STATE_HOME must be blocked")
	}
	t.Logf("stage %s checked", os.Getenv(stage))
}

// Socket fixtures cannot inherit TMPDIR: deep checkouts exceed sun_path.
func shortSocketDir(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(base, "ab-go-")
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

func listenTestUnix(t *testing.T, path string) (net.Listener, error) {
	t.Helper()
	// 103 bytes also fits BSD/macOS, whose sun_path is shorter than Linux’s.
	const maxUnixSocketPath = 103
	if len(path) > maxUnixSocketPath {
		t.Fatalf("Unix socket fixture path exceeds portable sun_path limit: %d bytes, maximum %d: %s", len(path), maxUnixSocketPath, path)
	}
	return net.Listen("unix", path)
}

func TestUnixSocketFixtureIgnoresLongTMPDIR(t *testing.T) {
	deep := filepath.Join(t.TempDir(), strings.Repeat("deep", 30))
	if err := os.MkdirAll(deep, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", deep)
	listener, err := listenTestUnix(t, filepath.Join(shortSocketDir(t), "fixture.sock"))
	if err != nil {
		t.Fatal(err)
	}
	listener.Close()
}
