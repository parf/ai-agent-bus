package execpath

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Model a protected directory above the fixture. The checkout's scratch
// parent can be group-writable, while every path inside the fixture is real.
func protectedFixtureAncestors(t *testing.T, root string) ProgramStat {
	t.Helper()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return func(path string) (int, fs.FileMode, error) {
		if path == "/" || strings.HasPrefix(root, path+"/") {
			return 0, fs.ModeDir | 0o755, nil
		}
		return StatProgram(path)
	}
}

func TestFindTrustedChecksResolvedFileAndStopsOnUnsafeFirstMatch(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const name = "age"
	first, later := filepath.Join(root, "first"), filepath.Join(root, "later")
	target := filepath.Join(root, "tool")
	for _, dir := range []string{first, later} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(target, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	owner := os.Geteuid()
	if owner == 0 {
		owner = 12345
		if err := os.Chown(target, owner, -1); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(target, filepath.Join(first, name)); err != nil {
		t.Fatal(err)
	}
	rootTool, err := filepath.EvalSymlinks("/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rootTool, filepath.Join(later, name)); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(root, "missing")
	if got, err := findTrusted(name, []string{missing, first}, nil, owner, protectedFixtureAncestors(t, root), lstatProgramWithGroup); err != nil || got != target {
		t.Fatalf("caller-owned candidate after a missing one = %q, %v, want %q", got, err, target)
	}
	if got, err := FindTrusted(name, []string{missing, later}, nil, owner); err != nil || got != rootTool {
		t.Fatalf("root-owned candidate after a missing one = %q, %v, want %q", got, err, rootTool)
	}

	dirs := []string{first, later}
	checkRefusal := func(uid int, reason string) {
		t.Helper()
		got, err := FindTrusted(name, dirs, nil, uid)
		if got != "" || err == nil || !strings.Contains(err.Error(), target) || !strings.Contains(err.Error(), reason) {
			t.Errorf("first candidate should be refused by path (%s), got %q, %v", reason, got, err)
		}
	}
	checkRefusal(owner+1, fmt.Sprintf("belongs to user ID %d", owner))
	if err := os.Chmod(target, 0777); err != nil {
		t.Fatal(err)
	}
	checkRefusal(owner, "no write permission for group or others")
}

func TestFindTrustedSkipsRelativePathEntries(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	absolute := filepath.Join(root, "absolute")
	for _, dir := range []string{"relative", absolute} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "age"), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	got, err := findTrusted("age", []string{"relative", absolute}, nil, os.Geteuid(), protectedFixtureAncestors(t, root), lstatProgramWithGroup)
	if want := filepath.Join(absolute, "age"); err != nil || got != want {
		t.Fatalf("relative PATH entry was not skipped: got %q, %v, want %q", got, err, want)
	}
}

func TestFindTrustedRefusesWritableCanonicalAncestors(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode os.FileMode
		link bool
	}{
		{"PATH directory with group write", 0o775, false},
		{"symlink target under a sticky writable ancestor", os.ModeSticky | 0o777, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			unsafe := filepath.Join(root, "untrusted")
			targetDir, pathDir := unsafe, unsafe
			if tc.link {
				targetDir = filepath.Join(unsafe, "nested", "bin")
				pathDir = filepath.Join(root, "on-path")
			}
			for _, dir := range []string{targetDir, pathDir} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Chmod(unsafe, tc.mode); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(targetDir, "age")
			if err := os.WriteFile(target, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.link {
				if err := os.Symlink(target, filepath.Join(pathDir, "age")); err != nil {
					t.Fatal(err)
				}
			}

			got, err := findTrusted("age", []string{pathDir, "/usr/bin"}, nil, os.Geteuid(), protectedFixtureAncestors(t, root), lstatProgramWithGroup)
			if got != "" || err == nil || !strings.Contains(err.Error(), unsafe+" is writable by group or others") {
				t.Fatalf("unsafe age ancestor should be refused by name; got %q, %v", got, err)
			}
		})
	}
}

func TestFindTrustedAcceptsCallersAgeUnderProtectedHomeChain(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(bin, "age")
	if err := os.WriteFile(target, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	caller := os.Geteuid()
	if caller == 0 {
		caller = 12345
		if err := os.Chown(target, caller, -1); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{home, filepath.Dir(bin), bin} {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if os.Geteuid() == 0 {
			if err := os.Chown(dir, caller, -1); err != nil {
				t.Fatal(err)
			}
		}
	}
	stat := protectedFixtureAncestors(t, root)
	path := []string{bin}
	if got, err := findTrusted("age", path, nil, caller, stat, lstatProgramWithGroup); err != nil || got != target {
		t.Fatalf("caller's own age = %q, %v; want %s", got, err, target)
	}
	lstat := func(dir string) (int, int, fs.FileMode, error) {
		if dir == "/" || strings.HasPrefix(root, dir+"/") {
			return 0, 0, fs.ModeDir | 0o755, nil
		}
		return lstatProgramWithGroup(dir)
	}
	if got, err := findTrusted("age", path, path, caller+1, stat, lstat); err != nil || got != target {
		t.Fatalf("package directory owner's age = %q, %v; want %s", got, err, target)
	}
	link := filepath.Join(home, "linked-bin")
	if err := os.Symlink(bin, link); err != nil {
		t.Fatal(err)
	}
	if got, err := findTrusted("age", nil, []string{link}, caller+1, stat, lstat); got != "" || err == nil ||
		!strings.Contains(err.Error(), link+" is not a directory") {
		t.Fatalf("symlinked package directory vouched for its owner: %q, %v", got, err)
	}
	foreignHome := func(path string) (int, fs.FileMode, error) {
		if path == home {
			return caller + 1, fs.ModeDir | 0o755, nil
		}
		return stat(path)
	}
	if got, err := findTrusted("age", path, nil, caller, foreignHome, lstatProgramWithGroup); got != "" || err == nil ||
		!strings.Contains(err.Error(), home+" is owned by uid") {
		t.Fatalf("foreign home directory not refused by name: %q, %v", got, err)
	}
}
