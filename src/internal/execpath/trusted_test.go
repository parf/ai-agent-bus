package execpath

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
	if got, err := FindTrusted(name, []string{missing, first}, nil, owner); err != nil || got != target {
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
	got, err := FindTrusted("age", []string{"relative", absolute}, nil, os.Geteuid())
	if want := filepath.Join(absolute, "age"); err != nil || got != want {
		t.Fatalf("relative PATH entry was not skipped: got %q, %v, want %q", got, err, want)
	}
}
