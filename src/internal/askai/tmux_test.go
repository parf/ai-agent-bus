package askai

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// J216: macOS Ask AI runs the tmux its own release carries beside the
// running program, never a tmux from PATH, and refuses a release without one.
func TestMacTmuxComesOnlyFromATrustedInstall(t *testing.T) {
	uid := os.Geteuid()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o755); err != nil { // whatever the umask
		t.Fatal(err)
	}
	release := filepath.Join(root, "releases", "1.1.1")
	if err := os.MkdirAll(filepath.Join(release, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(release, "agent-bus-runner")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The command folder links to the release, as setup installs it.
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(bin, "agent-bus-runner")
	if err := os.Symlink(program, link); err != nil {
		t.Fatal(err)
	}
	// The directories above the fixture stand for a protected system chain;
	// everything from the fixture down is checked as it is.
	stat := func(path string) (int, os.FileMode, error) {
		if path != root && !strings.HasPrefix(path, root+"/") {
			return 0, os.ModeDir | 0o755, nil
		}
		return StatProgram(path)
	}
	find := func(uid int, exe string) (string, error) { return releaseTmux(uid, exe, filepath.EvalSymlinks, os.Lstat, stat) }
	if _, err := find(uid, link); err == nil || !strings.Contains(err.Error(), filepath.Join(release, "tools", "tmux")) || !strings.Contains(err.Error(), "this release has none") {
		t.Fatalf("a release without tools/tmux was not refused by name: %v", err)
	}
	// A tmux on PATH is never taken: there is no PATH to give.
	bundled := filepath.Join(release, "tools", "tmux")
	if err := os.WriteFile(bundled, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := find(uid, link); err != nil || got != bundled {
		t.Fatalf("the release's tmux = %q, %v; want %s", got, err, bundled)
	}
	for _, c := range []struct {
		name string
		mode os.FileMode
	}{{"group-writable", 0o775}, {"other-writable", 0o757}, {"not executable", 0o644}} {
		if err := os.Chmod(bundled, c.mode); err != nil {
			t.Fatal(err)
		}
		if got, err := find(uid, link); err == nil || !strings.Contains(err.Error(), "refuses the tmux of its release") {
			t.Errorf("a %s release tmux was accepted: %q, %v", c.name, got, err)
		}
	}
	if err := os.Chmod(bundled, 0o755); err != nil {
		t.Fatal(err)
	}
	// Another login's release tmux is refused for this person.
	if uid != 0 {
		if got, err := find(uid+1, link); err == nil {
			t.Errorf("another login's release tmux was accepted: %q", got)
		}
	}
	if TmuxSocket(1001) != "/run/user/1001/agent-bus-ask-ai/tmux.sock" {
		t.Errorf("the Linux control socket moved: %s", TmuxSocket(1001))
	}
}

func TestMacTmuxUsesStrictTrustWithoutHomebrewOwner(t *testing.T) {
	const path = "/usr/local/sbin/tmux"
	const uid = 1001
	for _, tc := range []struct {
		name string
		mode fs.FileMode
		want string
	}{
		{"protected chain", 0o755, ""},
		{"writable chain", 0o775, "/usr/local/sbin is writable by group or others"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolve := func(path string) (string, error) { return path, nil }
			stat := func(name string) (int, fs.FileMode, error) {
				switch name {
				case path:
					return uid, 0o755, nil
				case "/usr/local/sbin":
					return uid, fs.ModeDir | tc.mode, nil
				default:
					return 0, fs.ModeDir | 0o755, nil
				}
			}
			homebrewOwner := func(string) (int, error) { return -1, os.ErrNotExist }
			homebrewDir := func(string, int, int, ProgramStat) error {
				t.Fatal("used the Homebrew directory rule without a verified owner")
				return nil
			}
			got, err := checkProgram(path, uid, -1, true, resolve, stat, homebrewDir, homebrewOwner)
			if tc.want == "" {
				if err != nil || got != path {
					t.Fatalf("strict-safe tmux = %q, %v; want %s", got, err, path)
				}
			} else if err == nil || got != "" || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("writable tmux chain = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
