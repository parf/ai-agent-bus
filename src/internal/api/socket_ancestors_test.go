package api

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestSocketDiscoveryRejectsWritableAncestorUnlessSticky(t *testing.T) {
	parent := filepath.Join(shortSocketDir(t), "writable")
	dir := filepath.Join(parent, "agent-bus")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "bus.sock")
	listener, err := listenTestUnix(t, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	dirs := []SocketDir{{Path: dir}}
	if err := os.Chmod(parent, 0o777); err != nil {
		t.Fatal(err)
	}
	if got, err := discoverSocket(dirs, "tester", true, os.Getuid()); got != "" || err == nil || !strings.Contains(err.Error(), parent+": directory is group- or other-writable") {
		t.Fatalf("writable ancestor was accepted or unexplained: %q, %v", got, err)
	}
	if err := os.Chmod(parent, os.ModeSticky|0o777); err != nil {
		t.Fatal(err)
	}
	if got, err := discoverSocket(dirs, "tester", true, os.Getuid()); got != path || err != nil {
		t.Fatalf("sticky ancestor with caller-owned child: selected %q, error %v; want %q", got, err, path)
	}
}

func TestSocketDiscoveryRejectsSymlinkAncestor(t *testing.T) {
	base := shortSocketDir(t)
	parent := filepath.Join(base, "real")
	dir := filepath.Join(parent, "agent-bus")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := listenTestUnix(t, filepath.Join(dir, "bus.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	link := filepath.Join(base, "link")
	if err := os.Symlink(parent, link); err != nil {
		t.Fatal(err)
	}
	dirs := []SocketDir{{Path: filepath.Join(link, "agent-bus")}}
	if got, err := discoverSocket(dirs, "tester", true, os.Getuid()); got != "" || err == nil || !strings.Contains(err.Error(), link+": not a real directory (symlink)") {
		t.Fatalf("symlink ancestor was accepted or unexplained: %q, %v", got, err)
	}
}

func TestSocketDiscoveryNamesForeignAncestorAndOwner(t *testing.T) {
	const callerUID = 12345
	const ownerUID = 12346
	const ancestor = "/usr/local"
	err := checkSocketDir("/usr/local/var/run/agent-bus", callerUID, "_agentbusd", func(path string) (os.FileInfo, error) {
		var uid uint32
		if path == ancestor {
			uid = ownerUID
		}
		return socketPathInfo{uid: uid, mode: os.ModeDir | 0o755}, nil
	})
	if err == nil || !strings.Contains(err.Error(), ancestor+": directory is not owned by an admitted account (owner ") || !strings.Contains(err.Error(), "uid 12346") {
		t.Fatalf("foreign ancestor was accepted or owner was omitted: %v", err)
	}
}

func TestDarwinVarAliasMustBeTheRootOwnedSystemLink(t *testing.T) {
	const path = "/var/folders/user/T/agent-bus"
	for _, tc := range []struct {
		name, target string
		uid          uint32
		mode         os.FileMode
		want         string
	}{
		{name: "absolute target", target: "/private/var", mode: os.ModeSymlink, want: "/private" + path},
		{name: "relative target from root", target: "private/var", mode: os.ModeSymlink, want: "/private" + path},
		{name: "other target", target: "/private/tmp", mode: os.ModeSymlink},
		{name: "non-system owner", target: "/private/var", mode: os.ModeSymlink, uid: 12345},
		{name: "not a symlink", target: "/private/var", mode: os.ModeDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveDarwinVarAlias(path, func(path string) (os.FileInfo, error) {
				if path != "/var" {
					t.Fatalf("checked alias at %q, want /var", path)
				}
				return socketPathInfo{uid: tc.uid, mode: tc.mode}, nil
			}, func(path string) (string, error) {
				if path != "/var" {
					t.Fatalf("read alias at %q, want /var", path)
				}
				return tc.target, nil
			})
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Fatalf("alias resolution = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	const other = "/other/folders/user/T/agent-bus"
	if got, err := resolveDarwinVarAlias(other, nil, nil); got != other || err != nil {
		t.Fatalf("other path was rewritten: %q, %v", got, err)
	}
}

type socketPathInfo struct {
	os.FileInfo
	uid  uint32
	mode os.FileMode
}

func (info socketPathInfo) IsDir() bool       { return info.mode.IsDir() }
func (info socketPathInfo) Mode() os.FileMode { return info.mode }
func (info socketPathInfo) Sys() any          { return &syscall.Stat_t{Uid: info.uid} }
