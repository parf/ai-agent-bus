package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestDarwinRestoreCopiesSnapshotLinksWithoutFollowingThem(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	snapshot, home := filepath.Join(root, "snapshot"), filepath.Join(root, "home")
	for _, dir := range []string{snapshot, home} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(root, "outside")
	writeBuildFixture(t, target, []byte("keep me"), 0o640)
	before := darwinFixtureStat(t, target)
	if err := os.Symlink(target, filepath.Join(snapshot, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(home, "old-link")); err != nil {
		t.Fatal(err)
	}
	if err := restoreDarwinUpgradeHome(snapshot, home, exchangeDarwinUpgradeHome); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(filepath.Join(home, "link")); err != nil || got != target {
		t.Fatalf("restored entry = %q, %v, want a link to %s", got, err, target)
	}
	if _, err := os.Lstat(filepath.Join(home, "old-link")); !os.IsNotExist(err) {
		t.Fatalf("old home survived exchange: %v", err)
	}
	assertDarwinStateTargetUnchanged(t, target, before)
}

func TestDarwinStateCopyRefusesPlantedStagingLinks(t *testing.T) {
	for _, where := range []string{"stage root", "directory entry", "file entry"} {
		t.Run(where, func(t *testing.T) {
			root := t.TempDir()
			src, dst, outside := filepath.Join(root, "src"), filepath.Join(root, "dst"), filepath.Join(root, "outside")
			for _, dir := range []string{src, outside} {
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			target := filepath.Join(outside, "data")
			writeBuildFixture(t, target, []byte("keep me"), 0o640)
			before := darwinFixtureStat(t, target)
			entry := filepath.Join(src, "entry")
			link, linkTarget := dst, outside
			if where != "stage root" {
				if err := os.Mkdir(dst, 0o700); err != nil {
					t.Fatal(err)
				}
				link = filepath.Join(dst, "entry")
			}
			if where == "file entry" {
				linkTarget = target
				writeBuildFixture(t, entry, []byte("replace me"), 0o600)
			} else {
				writeBuildFixture(t, filepath.Join(entry, "data"), []byte("replace me"), 0o600)
			}
			if err := os.Symlink(linkTarget, link); err != nil {
				t.Fatal(err)
			}
			if err := copyDarwinState(src, dst); err == nil {
				t.Fatal("copy accepted a symbolic link planted in staging")
			}
			assertDarwinStateTargetUnchanged(t, target, before)
			if got, err := os.Readlink(link); err != nil || got != linkTarget {
				t.Fatalf("staged link = %q, %v, want %s", got, err, linkTarget)
			}
		})
	}
}

func darwinFixtureStat(t *testing.T, path string) *syscall.Stat_t {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Sys().(*syscall.Stat_t)
}

func assertDarwinStateTargetUnchanged(t *testing.T, path string, before *syscall.Stat_t) {
	t.Helper()
	after := darwinFixtureStat(t, path)
	if before.Uid != after.Uid || before.Gid != after.Gid || before.Mode != after.Mode ||
		before.Ino != after.Ino || strings.TrimSpace(readUpgradeFixtureFile(t, path)) != "keep me" {
		t.Fatalf("copy changed the link target %s", path)
	}
}

func TestDarwinPrivateRootsStripAndVerifyInheritedACL(t *testing.T) {
	for _, kind := range []string{"staging", "backup"} {
		t.Run(kind, func(t *testing.T) {
			parent := t.TempDir()
			if err := os.Chmod(parent, 0o700); err != nil {
				t.Fatal(err)
			}
			source := filepath.Join(parent, "daemon")
			if err := os.Mkdir(source, 0o700); err != nil {
				t.Fatal(err)
			}
			l := darwinLayout{home: source}
			backup := darwinBackupRoot(l)
			savedRead, savedStrip := readDarwinFileACL, stripDarwinFileACL
			t.Cleanup(func() {
				readDarwinFileACL, stripDarwinFileACL = savedRead, savedStrip
			})
			raw := fixtureDarwinACL(1 << 3) // Inherited search, with no write grant.
			binary.NativeEndian.PutUint32(raw[72:], 1|1<<4)
			stripped, verified := false, false
			isPrivate := func(path string) bool {
				return path == backup || strings.HasPrefix(filepath.Base(path), ".mac-restore-")
			}
			readDarwinFileACL = func(f *os.File) ([]byte, error) {
				if !isPrivate(f.Name()) {
					return nil, nil
				}
				if !stripped {
					return raw, nil
				}
				verified = true
				empty := make([]byte, 12)
				binary.NativeEndian.PutUint32(empty, uint32(len(empty)))
				return empty, nil
			}
			stripDarwinFileACL = func(f *os.File) error {
				if !isPrivate(f.Name()) {
					t.Fatalf("ACL strip attempted on %s", f.Name())
				}
				entries, err := f.ReadDir(-1)
				if err != nil || len(entries) != 0 {
					t.Fatalf("private root exposed state before ACL strip: %v, %v", entries, err)
				}
				stripped = true
				return nil
			}
			var err error
			if kind == "backup" {
				err = makeDarwinBackupRoot(l)
			} else {
				_, err = stageDarwinState(source, parent, ".mac-restore-")
			}
			if err != nil || !stripped || !verified {
				t.Fatalf("private root ACL: stripped=%t verified=%t err=%v", stripped, verified, err)
			}
		})
	}
}
