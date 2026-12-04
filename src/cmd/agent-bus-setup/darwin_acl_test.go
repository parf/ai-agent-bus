package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// One kauth_filesec with one permit entry. The nonzero GUID is the grantee.
func fixtureDarwinACL(rights uint32) []byte {
	raw := make([]byte, 12+44+24)
	binary.NativeEndian.PutUint32(raw, uint32(len(raw)))
	binary.NativeEndian.PutUint32(raw[4:], 8)
	binary.NativeEndian.PutUint32(raw[8:], 44+24)
	binary.NativeEndian.PutUint32(raw[12:], 0x012cc16d)
	binary.NativeEndian.PutUint32(raw[48:], 1)
	raw[56] = 1
	binary.NativeEndian.PutUint32(raw[72:], 1)
	binary.NativeEndian.PutUint32(raw[76:], rights)
	return raw
}

func TestDarwinProtectedChainRefusesWritableACL(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(root, "parent")
	if err := os.Mkdir(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	rootPermit := fixtureDarwinACL(1 << 2)
	copy(rootPermit[56:72], darwinRootGUID)
	deny := fixtureDarwinACL(1 << 2)
	binary.NativeEndian.PutUint32(deny[72:], 2)
	empty := make([]byte, 12)
	binary.NativeEndian.PutUint32(empty, uint32(len(empty)))
	saved := readDarwinFileACL
	t.Cleanup(func() { readDarwinFileACL = saved })
	for _, tc := range []struct {
		name string
		path string
		raw  []byte
		err  error
		want string
	}{
		{"no ACL", parent, empty, nil, ""},
		{"root can write", parent, rootPermit, nil, ""},
		{"deny write", parent, deny, nil, ""},
		{"read only", parent, fixtureDarwinACL(1 << 1), nil, "ACL grants access"},
		{"write", parent, fixtureDarwinACL(1 << 2), nil, "ACL grants"},
		{"add directory", root, fixtureDarwinACL(1 << 5), nil, "ACL grants"},
		{"delete child", root, fixtureDarwinACL(1 << 6), nil, "ACL grants"},
		{"chown", parent, fixtureDarwinACL(1 << 13), nil, "ACL grants"},
		{"truncated ACL", parent, fixtureDarwinACL(1 << 2)[:70], nil, "cannot verify macOS ACL"},
		{"unknown ACL", root, nil, errors.New("not available"), "cannot verify macOS ACL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			readDarwinFileACL = func(f *os.File) ([]byte, error) {
				if f.Name() == tc.path {
					return tc.raw, tc.err
				}
				return nil, nil
			}
			err := rootOwnedChain(filepath.Join(parent, "home"), root, uint32(os.Geteuid()))
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), tc.path) {
				t.Fatalf("chain check = %v, want %q for %s", err, tc.want, tc.path)
			}
		})
	}
}

func TestDarwinInstallAndUpgradeUseTheSameProtectedParents(t *testing.T) {
	release, bin := withInstallPaths(t)
	top := filepath.Dir(release)
	l := darwinLayout{
		home:  filepath.Join(top, "var", "agent-bus", "daemon"),
		run:   filepath.Join(top, "var", "run", "agent-bus"),
		plist: filepath.Join(top, "jobs", "agent-busd.plist"),
	}
	owner := uint32(os.Geteuid())
	check := func(archive, install bool) error {
		return l.checkSetupParents(archive, func(path string) error {
			return darwinProtectedParents(path, top, owner, install)
		})
	}
	if err := os.Chmod(top, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := check(true, true); err != nil {
		t.Fatalf("fresh install with missing directories: %v", err)
	}
	for _, dir := range []string{filepath.Join(release, "releases"), bin,
		filepath.Dir(l.home), filepath.Dir(l.run), filepath.Dir(l.plist)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{bin, release, filepath.Join(top, "var")} {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			if err := os.Chmod(dir, 0o775); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chmod(dir, 0o755); err != nil {
					t.Error(err)
				}
			})
			install, upgrade := check(true, true), check(true, false)
			diagnostic := fmt.Sprintf("%s can be changed by an account other than root (owner %d, mode 0775)", dir, owner)
			if install == nil || upgrade == nil || install.Error() != upgrade.Error() || !strings.Contains(install.Error(), diagnostic) {
				t.Fatalf("want the same refusal naming %q, got install %v and upgrade %v", diagnostic, install, upgrade)
			}
			if dir == bin {
				if err := check(false, true); err != nil {
					t.Fatalf("--exec install checks unused release paths: %v", err)
				}
			}
		})
	}
}

func TestDarwinFacesRefuseWritableHomeACLBeforeChown(t *testing.T) {
	fl, ts, ran := fakeFaces(t)
	if err := os.Mkdir(fl.home, 0o700); err != nil {
		t.Fatal(err)
	}
	saved := readDarwinFileACL
	t.Cleanup(func() { readDarwinFileACL = saved })
	readDarwinFileACL = func(f *os.File) ([]byte, error) {
		if f.Name() == fl.home {
			return fixtureDarwinACL(1 << 4), nil
		}
		return nil, nil
	}
	err := fl.installFaces(ts, testSharedSocket)
	if err == nil || !strings.Contains(err.Error(), fl.home+": macOS ACL grants access") ||
		strings.Contains(strings.Join(*ran, "\n"), "chown") {
		t.Fatalf("install = %v, commands = %v", err, *ran)
	}
}

func TestDarwinInstallRefusesWritableLeafACL(t *testing.T) {
	for _, leaf := range []string{"home", "logs", "run", "job"} {
		t.Run(leaf, func(t *testing.T) {
			l, ran := fakeDarwin(t)
			u, err := user.Current()
			if err != nil {
				t.Fatal(err)
			}
			l.account = u.Username
			savedUser, savedGroup, savedACL := darwinLookupUser, darwinLookupGroup, readDarwinFileACL
			t.Cleanup(func() {
				darwinLookupUser, darwinLookupGroup, readDarwinFileACL = savedUser, savedGroup, savedACL
			})
			darwinLookupUser = func(string) (*user.User, error) { return u, nil }
			darwinLookupGroup = func(name string) (*user.Group, error) { return &user.Group{Name: name, Gid: u.Gid}, nil }

			logs := filepath.Join(l.home, "logs")
			for dir, mode := range map[string]os.FileMode{logs: 0o700, l.home: 0o700, l.run: 0o711} {
				if err := os.MkdirAll(dir, mode); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(dir, mode); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(l.plist, []byte("old job"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(l.home, "agent-bus.db"), []byte("existing db"), 0o600); err != nil {
				t.Fatal(err)
			}
			path := map[string]string{"home": l.home, "logs": logs, "run": l.run, "job": l.plist}[leaf]
			readDarwinFileACL = func(f *os.File) ([]byte, error) {
				if f.Name() == path {
					return fixtureDarwinACL(1 << 2), nil
				}
				return nil, nil
			}
			got := l.install("/x/agent-busd", mustName(t, "alice"), &tlsChoice{mode: "off", dir: filepath.Join(t.TempDir(), "tls")}, "new job")
			if got == nil || !strings.Contains(got.Error(), path+": macOS ACL grants access") {
				t.Fatalf("install = %v, want ACL refusal naming %s", got, path)
			}
			saved, err := os.ReadFile(l.plist)
			if err != nil || string(saved) != "old job" || len(*ran) != 0 {
				t.Fatalf("install changed the job or ran a system command: %q %v %v", saved, err, *ran)
			}
		})
	}
}

func TestDarwinInstallRefusesLinkedLogs(t *testing.T) {
	l, ran := fakeDarwin(t)
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	l.account = u.Username
	savedUser, savedGroup := darwinLookupUser, darwinLookupGroup
	t.Cleanup(func() { darwinLookupUser, darwinLookupGroup = savedUser, savedGroup })
	darwinLookupUser = func(string) (*user.User, error) { return u, nil }
	darwinLookupGroup = func(name string) (*user.Group, error) { return &user.Group{Name: name, Gid: u.Gid}, nil }
	if err := os.MkdirAll(l.home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(l.home, 0o700); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if err := os.Chmod(target, 0o700); err != nil {
		t.Fatal(err)
	}
	logs := filepath.Join(l.home, "logs")
	if err := os.Symlink(target, logs); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	got := l.install("/x/agent-busd", mustName(t, "alice"), &tlsChoice{mode: "off", dir: filepath.Join(t.TempDir(), "tls")}, "new job")
	after, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	beforeOwner, afterOwner := before.Sys().(*syscall.Stat_t), after.Sys().(*syscall.Stat_t)
	if got == nil || !strings.Contains(got.Error(), logs+" must be a directory, not a link") ||
		!os.SameFile(before, after) || before.Mode() != after.Mode() ||
		beforeOwner.Uid != afterOwner.Uid || beforeOwner.Gid != afterOwner.Gid || len(*ran) != 0 {
		t.Fatalf("install = %v, target metadata changed or a system command ran: %v", got, *ran)
	}
}

func TestDarwinArchiveInstallAndProbeRefuseWritableExecutableACL(t *testing.T) {
	f := newDarwinUpgradeFixture(t)
	savedParents, savedACL := darwinInstallParentChain, readDarwinFileACL
	t.Cleanup(func() { darwinInstallParentChain, readDarwinFileACL = savedParents, savedACL })
	darwinInstallParentChain = f.ops().protectedParents
	exe := filepath.Join(installRoot, "releases", f.old.releaseID, "agent-busd")
	readDarwinFileACL = func(f *os.File) ([]byte, error) {
		if f.Name() == exe {
			return fixtureDarwinACL(1 << 2), nil
		}
		return nil, nil
	}
	want := exe + ": macOS ACL grants access"
	if _, err := installDarwinBundle(f.old); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("reused archive install = %v, want ACL refusal", err)
	}
	if _, err := os.Lstat(filepath.Join(installBin, "agent-bus")); !os.IsNotExist(err) {
		t.Fatalf("refused install changed command links: %v", err)
	}
	called := false
	probe := func(account, path string) (string, string, error) {
		if account != f.layout.account || path != exe {
			t.Fatalf("version probe received %s %s", account, path)
		}
		called = true
		return "1.0.63", "fixture", nil
	}
	proxy := filepath.Join(installRoot, "current", "agent-busd")
	if _, _, err := darwinInstallProgramVersion(f.layout.account, proxy, f.old.releaseID, probe); err == nil ||
		!strings.Contains(err.Error(), want) || called {
		t.Fatalf("archive version probe ran before ACL refusal: called = %v, err = %v", called, err)
	}
	readDarwinFileACL = func(*os.File) ([]byte, error) { return nil, nil }
	if _, _, err := darwinInstallProgramVersion(f.layout.account, proxy, f.old.releaseID, probe); err != nil || !called {
		t.Fatalf("protected archive version probe: called = %v, err = %v", called, err)
	}
}
