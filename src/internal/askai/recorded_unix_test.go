//go:build linux || darwin

package askai

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixed name is read the same way by every caller, and nothing it does
// not vouch for is followed.
func TestAskAIRecordedSocketFollowsOnlyALinkToAStartsOwnSocket(t *testing.T) {
	dir := shortSocketDir(t)
	fixed := filepath.Join(dir, "tmux.sock")
	socket := func(path string) {
		t.Helper()
		l, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		l.(*net.UnixListener).SetUnlinkOnClose(false)
		t.Cleanup(func() { l.Close() })
	}
	reset := func() {
		t.Helper()
		if err := os.RemoveAll(fixed); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := RecordedSocket(fixed); got != "" || err != nil {
		t.Fatalf("no record = %q, %v", got, err)
	}
	// An older start's socket under the fixed name itself.
	socket(fixed)
	if got, err := RecordedSocket(fixed); got != fixed || err != nil {
		t.Fatalf("a socket under the fixed name = %q, %v", got, err)
	}
	own, gone := filepath.Join(dir, "tmux-0123abcd.sock"), filepath.Join(dir, "tmux-89abcdef.sock")
	socket(own)
	for target, want := range map[string]string{own: own, gone: gone} {
		reset()
		if err := os.Symlink(target, fixed); err != nil {
			t.Fatal(err)
		}
		if got, err := RecordedSocket(fixed); got != want || err != nil {
			t.Fatalf("a link to %s = %q, %v; want %q", target, got, err, want)
		}
	}
	// Each target below is refused, never followed.
	file, folder, chain := filepath.Join(dir, "tmux-00000001.sock"), filepath.Join(dir, "tmux-00000002.sock"), filepath.Join(dir, "tmux-00000003.sock")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(own, chain); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "tmux-0123abcd.sock")
	for target, want := range map[string]string{
		file:                                   "which is not a socket",
		folder:                                 "which is not a socket",
		chain:                                  "which is not a socket",
		outside:                                "links outside its own directory",
		filepath.Join(dir, "default"):          "links outside its own directory",
		"tmux-0123abcd.sock":                   "links outside its own directory",
		filepath.Join(dir, "tmux-0123abcd.so"): "links outside its own directory",
	} {
		reset()
		if err := os.Symlink(target, fixed); err != nil {
			t.Fatal(err)
		}
		if got, err := RecordedSocket(fixed); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a link to %s = %q, %v; want a refusal naming %q", target, got, err, want)
		}
	}
	reset()
	if err := os.WriteFile(fixed, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordedSocket(fixed); err == nil || !strings.Contains(err.Error(), "neither a socket nor a link") {
		t.Fatalf("a file under the fixed name = %v", err)
	}
}

// socketBase is the fixtures' parent: tmp, cleaned, unless it is /tmp or under
// it (os.TempDir is /tmp when TMPDIR is unset) or its longest fixture path,
// "<base>/ab-go-<10 digits>/tmux-0123abcd.sock", would not fit sun_path.
func socketBase(tmp string) string {
	base := filepath.Clean(tmp)
	if base == "/tmp" || strings.HasPrefix(base, "/tmp/") || len(base)+len("/ab-go-0123456789/tmux-0123abcd.sock") > 103 {
		return "/var/tmp"
	}
	return base
}

func TestSocketFixturesNeverUseTmp(t *testing.T) {
	for tmp, want := range map[string]string{
		"/tmp": "/var/tmp", "/tmp/": "/var/tmp", "/tmp//x/": "/var/tmp", "/tmp/a/../b": "/var/tmp", "/x/../tmp": "/var/tmp",
		"/tmpfs": "/tmpfs", "/repo/tmp/ab-w2a-tmp/": "/repo/tmp/ab-w2a-tmp", "/" + strings.Repeat("d", 80): "/var/tmp",
	} {
		if got := socketBase(tmp); got != want {
			t.Errorf("socketBase(%q) = %q, want %q", tmp, got, want)
		}
	}
}

// Socket fixtures live under TMPDIR when its socket paths fit sun_path (103
// bytes on BSD and macOS, less on none), and under /var/tmp when a deep
// checkout's temp root would not; never /tmp, which may be out of inodes.
func shortSocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(socketBase(os.TempDir()), "ab-go-")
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
