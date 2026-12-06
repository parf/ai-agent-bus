package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// pruneTree is a release root holding three releases, current at keep, and
// entries a prune must never touch.
func pruneTree(t *testing.T, current string) (releasePaths, string) {
	t.Helper()
	root := t.TempDir()
	releases := filepath.Join(root, "releases")
	for _, dir := range []string{"1.0.61-aaaa", "1.0.62-bbbb", "1.0.63-cccc", ".stage-123", "notes"} {
		writeBuildFixture(t, filepath.Join(releases, dir, "agent-busd"), []byte(dir), 0o755)
	}
	writeBuildFixture(t, filepath.Join(releases, ".guard"), nil, 0o600)
	writeBuildFixture(t, filepath.Join(releases, "1.0.60-file"), nil, 0o600)
	if err := os.Symlink("1.0.61-aaaa", filepath.Join(releases, "1.0.59-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", current), filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	return releasePaths{root: root, bin: filepath.Join(root, "bin")}, releases
}

func releaseEntries(t *testing.T, releases string) []string {
	t.Helper()
	entries, err := os.ReadDir(releases)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestPruneReleasesKeepsOnlyTheLiveRelease(t *testing.T) {
	p, releases := pruneTree(t, "1.0.63-cccc")
	var warn bytes.Buffer
	removed := p.pruneReleases("1.0.63-cccc", &warn)
	if warn.Len() != 0 {
		t.Fatalf("prune warned: %s", warn.String())
	}
	if want := []string{"1.0.61-aaaa", "1.0.62-bbbb"}; !slices.Equal(removed, want) {
		t.Fatalf("removed %v, want %v", removed, want)
	}
	want := []string{".guard", ".stage-123", "1.0.59-link", "1.0.60-file", "1.0.63-cccc", "notes"}
	if got := releaseEntries(t, releases); !slices.Equal(got, want) {
		t.Fatalf("releases left %v, want %v", got, want)
	}
	if _, err := os.Stat(filepath.Join(releases, "1.0.63-cccc", "agent-busd")); err != nil {
		t.Fatalf("live release damaged: %v", err)
	}
}

func TestPruneReleasesRemovesNothingUnlessCurrentIsTheKeptRelease(t *testing.T) {
	p, releases := pruneTree(t, "1.0.62-bbbb")
	before := releaseEntries(t, releases)
	var warn bytes.Buffer
	if removed := p.pruneReleases("1.0.63-cccc", &warn); len(removed) != 0 {
		t.Fatalf("removed %v while current was another release", removed)
	}
	if !strings.Contains(warn.String(), "nothing removed") {
		t.Fatalf("warning = %q", warn.String())
	}
	if got := releaseEntries(t, releases); !slices.Equal(got, before) {
		t.Fatalf("releases changed: %v, want %v", got, before)
	}
}
