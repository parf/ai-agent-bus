package api

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTokenDiscoveryRejectsInsecureXDG(t *testing.T) {
	base := shortSocketDir(t)
	xdg := filepath.Join(base, "agent-bus")
	dirs := socketDirs("linux", func(key string) string {
		if key == "XDG_RUNTIME_DIR" {
			return base
		}
		return ""
	}, os.Getuid(), nil)
	if dirs[0].Path != xdg {
		t.Fatalf("XDG candidate = %q, want %q", dirs[0].Path, xdg)
	}
	assertWritableSocketRejected(t, dirs[0])
}

func TestTokenDiscoveryRejectsInsecureInstalledDir(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			dirs := socketDirs(goos, func(string) string { return "" }, os.Getuid(), func() (string, error) { return t.TempDir(), nil })
			installed := dirs[0]
			installed.Path = filepath.Join(shortSocketDir(t), "installed")
			assertWritableSocketRejected(t, installed)
		})
	}
}

func assertWritableSocketRejected(t *testing.T, candidate SocketDir) {
	t.Helper()
	if err := os.Mkdir(candidate.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(candidate.Path, "bus.sock")
	listener, err := listenTestUnix(t, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	for _, mode := range []os.FileMode{0o702, 0o720} {
		if err := os.Chmod(candidate.Path, mode); err != nil {
			t.Fatal(err)
		}
		picked, err := discoverSocket([]SocketDir{candidate}, "tester", true, os.Getuid())
		if picked != "" || err == nil || !strings.Contains(err.Error(), path+" ("+candidate.Path+": directory is group- or other-writable)") {
			t.Fatalf("mode %04o: writable socket directory was accepted or unexplained: %q, %v", mode, picked, err)
		}
	}
}

func TestSocketDiscoveryFallsThroughAStaleSocket(t *testing.T) {
	base := shortSocketDir(t)
	first, second := filepath.Join(base, "first"), filepath.Join(base, "second")
	for _, dir := range []string{first, second} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	stale := filepath.Join(first, "bus.sock")
	sock, err := net.ListenUnix("unix", &net.UnixAddr{Name: stale, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	sock.SetUnlinkOnClose(false)
	if err := sock.Close(); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(second, "bus.sock")
	listener, err := listenTestUnix(t, live)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	dirs := []SocketDir{{Path: first}, {Path: second}}
	if got, err := discoverSocket(dirs, "tester", true, os.Getuid()); got != live || err != nil {
		t.Fatalf("stale socket hid the reachable socket: selected %q, error %v; want %q", got, err, live)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := discoverSocket(dirs, "tester", true, os.Getuid()); err == nil || !strings.Contains(err.Error(), stale+" (connection refused), "+live+" (missing)") {
		t.Fatalf("stale and missing reasons = %v", err)
	}
}
