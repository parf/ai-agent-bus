package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestDarwinRestoreCopiesSnapshotLinksWithoutFollowingThem(t *testing.T) {
	root := t.TempDir()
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
