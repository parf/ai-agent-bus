package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// linkFixture is a disposable state root and a login whose runner state
// is a private directory, as the person's own runner leaves it.
func linkFixture(t *testing.T) (userRunner, string) {
	t.Helper()
	root := t.TempDir()
	saved := userLinkRoot
	userLinkRoot = root
	t.Cleanup(func() { userLinkRoot = saved })
	home := filepath.Join(t.TempDir(), "alice")
	u := userRunner{person: "alice", home: home, name: "#runner/alice-user@n"}
	if err := os.MkdirAll(u.state(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(u.state(), "runner.env"), []byte("AGENT_BUS_TOKEN=00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return u, root
}

// Install links <login>-runner to the state, uninstall removes the link alone,
// and the target stays the person's 0700 directory throughout.
func TestUserRunnerLinkPointsAndNeverOwnsItsTarget(t *testing.T) {
	u, root := linkFixture(t)
	if u.link() != filepath.Join(root, "alice-runner") {
		t.Fatalf("the link is %s", u.link())
	}
	if got := linkState(u); got != "missing" {
		t.Fatalf("before install: %s", got)
	}
	ops := hostUserOps{}
	if err := ops.makeLink(u); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(u.link()); err != nil || got != u.state() || linkState(u) != "ours" {
		t.Fatalf("the link reads %q, %v, state %s", got, err, linkState(u))
	}
	if fi, err := os.Stat(u.state()); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the target changed: %v %v", fi.Mode(), err)
	}
	if err := ops.removeLink(u); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(u.link()); !os.IsNotExist(err) {
		t.Fatalf("the link stayed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(u.state(), "runner.env")); err != nil {
		t.Fatalf("removing the link removed its target: %v", err)
	}
	// Something else at the link's path is never taken over or removed.
	if err := os.Mkdir(u.link(), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := linkState(u); got != "other" {
		t.Fatalf("a directory at the link's path is %s", got)
	}
	if err := ops.removeLink(u); err == nil {
		t.Fatal("a directory at the link's path was removed")
	}
	if _, err := userPlan("install", u, userState{user: true, seen: userSeen{State: "dir", Agents: "dir"}, link: "other"}, "u", false, &fakeUserOps{}); err == nil || !strings.Contains(err.Error(), "move it away") {
		t.Fatalf("install over a foreign path: %v", err)
	}
	if got := strings.Join(runPlan(t, "uninstall", userState{user: true, link: "other"}, false), "; "); strings.Contains(got, "unlink") {
		t.Fatalf("uninstall removes what is not its link: %s", got)
	}
}

// No system runner check counts or follows a login's link: a link under the
// state root, even one named like a runner's directory, is never a runner,
// and a runner path that is a link is no directory (T-104).
func TestSystemRunnerChecksNeverFollowALink(t *testing.T) {
	u, root := linkFixture(t)
	if err := (hostUserOps{}).makeLink(u); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "runner-ops")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "runner.env"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// A link shaped like a named runner's directory, to a login's runner state.
	if err := os.Symlink(u.state(), filepath.Join(root, "runner-planted")); err != nil {
		t.Fatal(err)
	}
	if got := namedRunnerDirs(root); len(got) != 1 || got[0] != real {
		t.Fatalf("named runners found: %q", got)
	}
	for _, link := range []string{u.link(), filepath.Join(root, "runner-planted")} {
		if d := dirAt(link); d.exists {
			t.Fatalf("%s, a link, was taken for a directory: %+v", link, d)
		}
	}
}
