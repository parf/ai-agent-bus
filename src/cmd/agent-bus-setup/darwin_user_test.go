package main

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// userInstallFixture is a scratch tree with a home folder and a sibling
// outside it, and the system install's paths pointed beside them, so a
// fallback to them shows up as a new path outside the home.
func userInstallFixture(t *testing.T) (base, home string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home = filepath.Join(base, "Users", "alice")
	for _, dir := range []string{home, filepath.Join(base, "outside")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	oldRoot, oldBin := installRoot, installBin
	installRoot, installBin = filepath.Join(base, "system", "lib"), filepath.Join(base, "system", "bin")
	t.Cleanup(func() { installRoot, installBin = oldRoot, oldBin })
	return base, home
}

// pathsOutside lists every path under base that is not inside home: a
// stand-in for `find / -newer <stamp>` on the Mac.
func pathsOutside(t *testing.T, base, home string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == home || strings.HasPrefix(path, home+"/") {
			if d.IsDir() && path != home {
				return filepath.SkipDir
			}
			return nil
		}
		out = append(out, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// recordCommands replaces setup's command runner; the database --init
// creates the file, as the real daemon would.
func recordCommands(t *testing.T) *[][]string {
	t.Helper()
	var calls [][]string
	saved := darwinCommand
	darwinCommand = func(stdin []byte, name string, args ...string) error {
		calls = append(calls, append([]string{name}, args...))
		for i, a := range args {
			if a == "--db" && i+1 < len(args) {
				return os.WriteFile(args[i+1], nil, 0o600)
			}
		}
		return nil
	}
	t.Cleanup(func() { darwinCommand = saved })
	return &calls
}

func alice(t *testing.T) protocol.Name {
	t.Helper()
	me, err := protocol.ParseName("alice@localhost")
	if err != nil {
		t.Fatal(err)
	}
	return me
}

func runUserInstall(t *testing.T, l darwinLayout, home string, hook func(context.Context, string, string, string) (string, string, error)) error {
	t.Helper()
	bundle := fixtureBundle(t, "user")
	return darwinUserSetup(l, darwinUserOps{home: home, login: "alice", uid: 501, euid: 501, bundleDir: bundle, terminalTools: hook},
		alice(t), false)
}

func TestUserInstallWritesOnlyInsideTheHomeFolder(t *testing.T) {
	base, home := userInstallFixture(t)
	l, err := darwinUserLayout(home, 501, "alice")
	if err != nil {
		t.Fatal(err)
	}
	before := pathsOutside(t, base, home)
	calls := recordCommands(t)
	var hooked []string
	hook := func(_ context.Context, h, bin, release string) (string, string, error) {
		hooked = []string{h, bin, release}
		return "", "", nil
	}
	if err := runUserInstall(t, l, home, hook); err != nil {
		t.Fatal(err)
	}
	if after := pathsOutside(t, base, home); !slices.Equal(before, after) {
		t.Fatalf("user install wrote outside %s:\nbefore %q\nafter  %q", home, before, after)
	}
	err = filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == home {
			return err
		}
		return insideHome(home, path)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		filepath.Join(home, ".local", "lib", "agent-bus", "current", "agent-busd"),
		filepath.Join(home, ".local", "bin", "agent-bus"),
		filepath.Join(home, "Library", "Application Support", "agent-bus", "agent-bus.db"),
	} {
		if _, err := os.Stat(want); err != nil {
			t.Errorf("user install did not create %s: %v", want, err)
		}
	}
	for _, dir := range []string{l.home, filepath.Join(l.home, "logs"), l.run} {
		if info, err := os.Lstat(dir); err != nil || info.Mode().Perm() != 0o700 || !info.IsDir() {
			t.Errorf("%s: %v %v, want a 0700 directory", dir, info, err)
		}
	}
	// One command: the daemon's own --init, as the login. No sudo, launchctl,
	// dscl or Homebrew.
	if len(*calls) != 1 || (*calls)[0][0] != filepath.Join(home, ".local", "lib", "agent-bus", "current", "agent-busd") ||
		!slices.Contains((*calls)[0], "--init") {
		t.Fatalf("commands=%q, want only the release's agent-busd --init", *calls)
	}
	want := []string{home, filepath.Join(home, ".local", "bin"), filepath.Join(home, ".local", "lib", "agent-bus", "current")}
	if !slices.Equal(hooked, want) {
		t.Fatalf("terminal tools hook got %q, want %q", hooked, want)
	}
}

func TestUserInstallRefusesAPathOutsideTheHomeFolder(t *testing.T) {
	base, home := userInstallFixture(t)
	outside := filepath.Join(base, "outside")
	if err := os.Symlink(outside, filepath.Join(home, "escape")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, "Library", "Application Support", "agent-bus", "agent-bus.db"),
	} {
		if err := insideHome(home, path); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	for _, path := range []string{
		"/usr/local/bin",
		outside,
		home,
		filepath.Join(home, "..", "bob", ".local"),
		filepath.Join(home, "escape", "bin"),
		".local/bin",
	} {
		if err := insideHome(home, path); err == nil {
			t.Errorf("%s was admitted", path)
		}
	}
	// The layout's own writers are guarded too: links aimed outside refuse
	// before anything is written.
	l, err := darwinUserLayout(home, 501, "alice")
	if err != nil {
		t.Fatal(err)
	}
	l.bin = filepath.Join(home, "escape", "bin")
	before := pathsOutside(t, base, home)
	recordCommands(t)
	if err := runUserInstall(t, l, home, nil); err == nil || !strings.Contains(err.Error(), "outside the home folder") {
		t.Fatalf("links through a link outside home: %v", err)
	}
	if after := pathsOutside(t, base, home); !slices.Equal(before, after) {
		t.Fatalf("refused install still wrote outside %s: %q", home, after)
	}
}

func TestUserInstallRefusesASocketPathMacOSCannotBind(t *testing.T) {
	for home, ok := range map[string]bool{
		"/Users/alice": true,
		filepath.Join("/Users", strings.Repeat("a", 57)): true,  // user-alice.sock: 103 bytes
		filepath.Join("/Users", strings.Repeat("a", 58)): false, // 104
		filepath.Join("/Users", strings.Repeat("a", 80)): false,
	} {
		l, err := darwinUserLayout(home, 501, "alice")
		if err != nil {
			t.Fatal(err)
		}
		err = l.checkSocketPaths()
		if ok && err != nil || !ok && (err == nil || !strings.Contains(err.Error(), "macOS allows 103")) {
			t.Errorf("home of %d bytes: %v", len(home), err)
		}
	}
}

func TestUserInstallRefusesRoot(t *testing.T) {
	l, err := darwinUserLayout("/Users/alice", 501, "alice")
	if err != nil {
		t.Fatal(err)
	}
	err = darwinUserSetup(l, darwinUserOps{home: "/Users/alice", login: "alice", uid: 0, euid: 0}, alice(t), false)
	if err == nil || !strings.Contains(err.Error(), "without sudo") {
		t.Fatalf("user install as root: %v", err)
	}
}

func TestUserLayoutIsTheLoginsGUIDomain(t *testing.T) {
	l, err := darwinUserLayout("/Users/alice", 501, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if l.launchdDomain() != "gui/501" || !l.self || l.releasePaths().root != "/Users/alice/.local/lib/agent-bus" ||
		l.releasePaths().bin != "/Users/alice/.local/bin" || l.run != "/Users/alice/.local/state/agent-bus" ||
		!strings.HasPrefix(l.upgradeLock(), "/Users/alice/") {
		t.Fatalf("user layout=%+v", l)
	}
	if darwinInstall.launchdDomain() != "system" || darwinInstall.self || darwinInstall.upgradeLock() != darwinUpgradeLock {
		t.Fatalf("root layout changed: %+v", darwinInstall)
	}
}

func TestBareUserFlagSelectsUserModeOnlyOnMacOS(t *testing.T) {
	args, user := takeUserMode("darwin", []string{"--user", "--dry-run"})
	if !user || !slices.Equal(args, []string{"--dry-run"}) {
		t.Fatalf("darwin --user: %q %v", args, user)
	}
	if args, user := takeUserMode("darwin", []string{"--user=alice=alice@h"}); user || len(args) != 1 {
		t.Fatalf("darwin --user=mapping: %q %v", args, user)
	}
	if args, user := takeUserMode("linux", []string{"--user", "alice=alice@h"}); user || len(args) != 2 {
		t.Fatalf("linux --user mapping: %q %v", args, user)
	}
}

func TestSetupWithoutRootNamesUserMode(t *testing.T) {
	err := darwinNeedsRoot("install the release", darwinInstall, []string{"/opt/x/agent-bus-setup", "--owner", "a"})
	if err == nil || !strings.Contains(err.Error(), "sudo /opt/x/agent-bus-setup --owner a") ||
		!strings.Contains(err.Error(), "agent-bus-setup --user installs everything inside your home folder") {
		t.Fatalf("no-root message: %v", err)
	}
}
