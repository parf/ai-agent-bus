package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The release archive is what src/agents/package.sh writes, and setup refuses
// an archive that names a file it does not list ("not a release artifact").
// So an agent added to the packager without its files in bundleFiles breaks
// every fresh install, which is how the db agent's host-copied native
// libraries did from 0.9.129. This runs the real packager and holds each file
// it writes against the list, which it does not derive from.
func TestEveryFileTheAgentPackagerWritesIsInTheBundleContract(t *testing.T) {
	dest := t.TempDir()
	out, err := exec.Command("../../agents/package.sh", dest).CombinedOutput()
	if err != nil {
		t.Fatalf("agents/package.sh: %v\n%s", err, out)
	}
	listed := map[string]bool{}
	for _, name := range bundleFiles {
		listed[name] = true
	}
	var unlisted []string
	err = filepath.WalkDir(dest, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dest, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		// The debug agent's tree and the vendored trees are accepted by setup by prefix.
		if !listed[name] && !inVendoredTree(name) && !strings.HasPrefix(name, "agents/debug/") {
			unlisted = append(unlisted, name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(unlisted)
	// And the other way: every agent file the contract requires is written, so a
	// file a packager stops writing, such as a vendored driver, fails here, not at install.
	var missing []string
	for _, name := range bundleFiles {
		if strings.HasPrefix(name, "agents/") {
			if _, err := os.Stat(filepath.Join(dest, name)); err != nil {
				missing = append(missing, name)
			}
		}
	}
	if len(missing) > 0 {
		t.Fatalf("setup's bundleFiles requires %d agent files agents/package.sh does not write: %s", len(missing), strings.Join(missing[:min(len(missing), 8)], ", "))
	}
	if len(unlisted) > 0 {
		t.Fatalf("agents/package.sh writes %d files setup's bundleFiles does not list, so setup would refuse the archive: %s", len(unlisted), strings.Join(unlisted[:min(len(unlisted), 8)], ", "))
	}
	// One rule for every package: wherever a LICENSE.md ships, the notices its
	// dependencies require ship beside it (licenses/NOTICE.md, T-10).
	var bare []string
	err = filepath.WalkDir(filepath.Join(dest, "agents"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "LICENSE.md" || filepath.Base(filepath.Dir(path)) == "clients" {
			return err
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(path), "licenses", "NOTICE.md")); err != nil {
			rel, _ := filepath.Rel(dest, filepath.Dir(path))
			bare = append(bare, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bare) > 0 {
		t.Fatalf("packages ship LICENSE.md without licenses/NOTICE.md beside it: %s", strings.Join(bare, ", "))
	}
	// Discord is R1.1: its code stays in the tree, but no R1 package carries it.
	if _, err := os.Stat(filepath.Join(dest, "agents/discord")); err == nil {
		t.Fatal("agents/discord is in the release: Discord moved to R1.1, so the R1 archives hold no discord tree")
	}
	// db ships like every bundled agent (RD232), with its drivers vendored from pinned wheels.
	if _, err := os.Stat(filepath.Join(dest, "agents/db/db.py")); err != nil {
		t.Fatalf("agents/db is not in the release: %v", err)
	}
}
