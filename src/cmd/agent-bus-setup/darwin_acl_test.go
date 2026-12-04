package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	saved := readDarwinPathACL
	t.Cleanup(func() { readDarwinPathACL = saved })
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
		{"read only", parent, fixtureDarwinACL(1 << 1), nil, ""},
		{"write", parent, fixtureDarwinACL(1 << 2), nil, "ACL grants"},
		{"add directory", root, fixtureDarwinACL(1 << 5), nil, "ACL grants"},
		{"delete child", root, fixtureDarwinACL(1 << 6), nil, "ACL grants"},
		{"chown", parent, fixtureDarwinACL(1 << 13), nil, "ACL grants"},
		{"truncated ACL", parent, fixtureDarwinACL(1 << 2)[:70], nil, "cannot verify macOS ACL"},
		{"unknown ACL", root, nil, errors.New("not available"), "cannot verify macOS ACL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			readDarwinPathACL = func(path string) ([]byte, error) {
				if path == tc.path {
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
	saved := readDarwinPathACL
	t.Cleanup(func() { readDarwinPathACL = saved })
	readDarwinPathACL = func(path string) ([]byte, error) {
		if path == fl.home {
			return fixtureDarwinACL(1 << 4), nil
		}
		return nil, nil
	}
	err := fl.installFaces(ts, testSharedSocket)
	if err == nil || !strings.Contains(err.Error(), fl.home+": macOS ACL grants changes") ||
		strings.Contains(strings.Join(*ran, "\n"), "chown") {
		t.Fatalf("install = %v, commands = %v", err, *ran)
	}
}
