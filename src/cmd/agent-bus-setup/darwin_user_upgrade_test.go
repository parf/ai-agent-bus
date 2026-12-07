package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

type userUpgradeFixture struct {
	*userDaemonFixture
	old, next checkedBundle
	ops       darwinUpgradeOps
	newFails  bool
}

func newUserUpgradeFixture(t *testing.T) *userUpgradeFixture {
	t.Helper()
	f := &userUpgradeFixture{userDaemonFixture: newUserDaemonFixture(t)}
	var err error
	oldTree := fixtureBundleVersion(t, "1.0.63", "old user release")
	if err := os.Chmod(oldTree, 0o755); err != nil {
		t.Fatal(err)
	}
	f.old, err = checkBundleVersion(oldTree, "")
	if err != nil {
		t.Fatal(err)
	}
	f.next, err = checkBundle(f.install.bundleDir)
	if err != nil {
		t.Fatal(err)
	}
	l := f.layout
	p := l.releasePaths()
	releases := filepath.Join(p.root, "releases")
	if err := os.MkdirAll(releases, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(oldTree, filepath.Join(releases, f.old.releaseID)); err != nil {
		t.Fatal(err)
	}
	if err := p.installCommandLinks(); err != nil {
		t.Fatal(err)
	}
	current, err := p.selectBundle(f.old.releaseID)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{l.home, filepath.Join(l.home, "logs"), l.run} {
		if err := l.privateDir(dir); err != nil {
			t.Fatal(err)
		}
	}
	writeBuildFixture(t, f.db(), []byte("old database"), 0o600)
	writeBuildFixture(t, f.db()+"-wal", []byte("old wal"), 0o600)
	if err := l.writeUserDaemonFile(l.plist, []byte(l.launchdJob(filepath.Join(current, "agent-busd"), darwinUserDefaultAddress, "alice@localhost", ""))); err != nil {
		t.Fatal(err)
	}
	f.gui, f.loaded, f.running = true, true, true
	f.install.service.version = func(exe string) (string, string, error) {
		return releaseVersion(filepath.Base(filepath.Dir(exe))), "fixture build", nil
	}
	f.install.service.identity = func(_ context.Context, socket string) (protocol.NodeIdentity, error) {
		if socket != l.userDaemonSocket() {
			t.Fatalf("unexpected identity socket %s", socket)
		}
		if !f.running {
			return protocol.NodeIdentity{}, os.ErrNotExist
		}
		id, err := p.currentReleaseID()
		if err != nil {
			return protocol.NodeIdentity{}, err
		}
		v := releaseVersion(id)
		if id == f.next.releaseID && f.newFails {
			writeBuildFixture(t, f.db(), []byte("new release changed the database"), 0o600)
			v = "failed verification"
		}
		return protocol.NodeIdentity{Owner: "alice@localhost", Version: v, Build: "fixture build"}, nil
	}
	// The GUI fixture never needs a process lookup or signal. Those seams are
	// deliberately nil, and a real call is never reachable from this fixture.
	f.ops, err = l.userUpgradeOps(f.install.service, darwinUserProcessOps{}, f.install.uid)
	if err != nil {
		t.Fatal(err)
	}
	f.ops.space = func(string, string) error { return nil }
	return f
}

func (f *userUpgradeFixture) db() string { return filepath.Join(f.layout.home, "agent-bus.db") }

func (f *userUpgradeFixture) assertUserRelease(id string) {
	f.t.Helper()
	p := f.layout.releasePaths()
	if got, err := p.currentReleaseID(); err != nil || got != id {
		f.t.Fatalf("user current = %s, %v, want %s", got, err, id)
	}
	if !f.running || !f.loaded {
		f.t.Fatal("the user daemon is not serving")
	}
	if _, err := os.Lstat(p.upgradeJournalPath()); !errors.Is(err, os.ErrNotExist) {
		f.t.Fatalf("user journal still present: %v", err)
	}
	if _, err := os.Lstat(installRoot); !errors.Is(err, os.ErrNotExist) {
		f.t.Fatalf("the system release root was touched: %v", err)
	}
}

func TestDarwinUserUpgradeSwitchesOnlyTheUserRelease(t *testing.T) {
	f := newUserUpgradeFixture(t)
	want := readUpgradeFixtureFile(t, f.layout.plist)
	// Model an older renderer using a single argument for the same bind.
	legacy := strings.Replace(want, "<string>--addr</string>\n\t\t<string>"+darwinUserDefaultAddress,
		"<string>--addr="+darwinUserDefaultAddress, 1)
	if legacy == want {
		t.Fatal("failed to change the previous release's daemon arguments")
	}
	if err := f.layout.writeUserDaemonFile(f.layout.plist, []byte(legacy)); err != nil {
		t.Fatal(err)
	}
	if err := upgradeDarwinBundle(f.layout, f.next, f.ops); err != nil {
		t.Fatal(err)
	}
	f.assertUserRelease(f.next.releaseID)
	if got := readUpgradeFixtureFile(t, f.layout.plist); got != want {
		t.Fatalf("upgrade did not regenerate the user's LaunchAgent:\n%s", got)
	}
	if got := readUpgradeFixtureFile(t, f.db()); got != "old database" {
		t.Fatalf("upgraded DB = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(f.layout.releasePaths().root, "releases", f.old.releaseID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old release was not removed after the checked upgrade: %v", err)
	}
	if _, err := f.layout.releasePaths().validateRollbackRelease(f.next.releaseID); err != nil {
		t.Fatalf("live release damaged: %v", err)
	}
}

func TestDarwinUserUpgradeRestartsTheRecordedDetachedDaemon(t *testing.T) {
	f := newUserUpgradeFixture(t)
	l := f.layout
	f.gui, f.loaded = false, false
	identity := darwinDetachedProcess{PID: 101, Seconds: 42}
	record := func() error {
		data, err := json.Marshal(identity)
		if err != nil {
			return err
		}
		return l.writeUserDaemonFile(l.detachedRecordPath(), data)
	}
	if err := record(); err != nil {
		t.Fatal(err)
	}
	process := darwinUserProcessOps{
		inspect: func(pid int) (darwinDetachedProcess, error) {
			if !f.running || pid != identity.PID {
				return darwinDetachedProcess{}, os.ErrNotExist
			}
			return identity, nil
		},
		term: func(pid int) error {
			if pid != identity.PID {
				t.Fatalf("unexpected PID %d signalled", pid)
			}
			f.running = false
			return nil
		},
	}
	f.install.service.spawn = func(_ darwinLayout, args []string) error {
		if f.running || args[0] != filepath.Join(l.root, "current", "agent-busd") {
			t.Fatalf("unexpected detached restart: running=%v, argv=%v", f.running, args)
		}
		identity = darwinDetachedProcess{PID: 102, Seconds: 43}
		f.running = true
		return record()
	}
	ops, err := l.userUpgradeOps(f.install.service, process, f.install.uid)
	if err != nil {
		t.Fatal(err)
	}
	ops.space = func(string, string) error { return nil }
	if err := upgradeDarwinBundle(l, f.next, ops); err != nil {
		t.Fatal(err)
	}
	current, err := l.releasePaths().currentReleaseID()
	if err != nil || current != f.next.releaseID || !f.running || f.loaded || identity.PID != 102 {
		t.Fatalf("detached upgrade = %q, %v, running=%v, loaded=%v, PID=%d", current, err, f.running, f.loaded, identity.PID)
	}
	if got, err := l.readDetachedUserDaemon(); err != nil || got != identity {
		t.Fatalf("detached replacement record = %+v, %v", got, err)
	}
}

func TestDarwinUserUpgradeRollsBackAnUnhealthyRelease(t *testing.T) {
	f := newUserUpgradeFixture(t)
	f.newFails = true
	err := upgradeDarwinBundle(f.layout, f.next, f.ops)
	if err == nil || !strings.Contains(err.Error(), "rolled back to 1.0.63") {
		t.Fatalf("unhealthy upgrade = %v, want successful rollback", err)
	}
	f.assertUserRelease(f.old.releaseID)
	if got := readUpgradeFixtureFile(t, f.db()); got != "old database" {
		t.Fatalf("rollback DB = %q", got)
	}
	if got := readUpgradeFixtureFile(t, f.db()+"-wal"); got != "old wal" {
		t.Fatalf("rollback WAL = %q", got)
	}
}

func TestDarwinUserRecoverReturnsToTheSavedReleaseAndState(t *testing.T) {
	f := newUserUpgradeFixture(t)
	l, p := f.layout, f.layout.releasePaths()
	if _, err := p.stageBundle(f.next); err != nil {
		t.Fatal(err)
	}
	if err := makeDarwinBackupRoot(l); err != nil {
		t.Fatal(err)
	}
	job, err := l.readUserDaemonJob()
	if err != nil {
		t.Fatal(err)
	}
	j := upgradeJournal{OldRelease: f.old.releaseID, NewRelease: f.next.releaseID, UnitSHA256: bytesSHA256(job.plist)}
	if err := p.writeUpgradeJournal(j); err != nil {
		t.Fatal(err)
	}
	if err := switchDarwinUpgrade(l, f.next, f.ops, job.addr, nil, &j); err != nil {
		t.Fatal(err)
	}
	writeBuildFixture(t, f.db(), []byte("interrupted release DB"), 0o600)
	if err := recoverDarwinUpgrade(l, f.ops); err != nil {
		t.Fatal(err)
	}
	f.assertUserRelease(f.old.releaseID)
	if got := readUpgradeFixtureFile(t, f.db()); got != "old database" {
		t.Fatalf("recovered DB = %q", got)
	}
}

func TestDarwinUserUninstallRemovesOnlyItsJobLinksAndReleases(t *testing.T) {
	f := newUserUpgradeFixture(t)
	l := f.layout
	p := l.releasePaths()
	customLink := filepath.Join(p.bin, "agent-bus-token")
	if err := os.Remove(customLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("user-tool", customLink); err != nil {
		t.Fatal(err)
	}
	tmux := filepath.Join(p.bin, "tmux")
	if err := os.Symlink(filepath.Join(p.root, "current", "tools", "tmux"), tmux); err != nil {
		t.Fatal(err)
	}
	state, work, claude := installAskAIPurgeFixture(t, l.loginHome())
	if err := l.uninstallUserDaemon(f.install.service, darwinUserProcessOps{}, false); err != nil {
		t.Fatal(err)
	}
	if f.running || f.loaded {
		t.Fatal("the user job is still running")
	}
	for _, path := range []string{l.plist, filepath.Join(p.root, "current"), filepath.Join(p.root, "releases"), tmux} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s survived uninstall: %v", path, err)
		}
	}
	for name := range p.commandLinks() {
		path := filepath.Join(p.bin, name)
		if path == customLink {
			if got, err := os.Readlink(path); err != nil || got != "user-tool" {
				t.Errorf("custom link = %q, %v", got, err)
			}
			continue
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("command link %s survived: %v", name, err)
		}
	}
	if got := readUpgradeFixtureFile(t, f.db()); got != "old database" {
		t.Fatalf("uninstall changed the saved data: %q", got)
	}
	assertAskAIPurge(t, false, state, work, claude)
	if err := l.uninstallUserDaemon(f.install.service, darwinUserProcessOps{}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(l.home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("explicit purge left data: %v", err)
	}
	assertAskAIPurge(t, true, state, work, claude)
}

func TestDarwinUserPurgeUnlinksAskAIStateSymlink(t *testing.T) {
	f := newUserUpgradeFixture(t)
	l := f.layout
	home := l.loginHome()
	claude := filepath.Join(home, ".claude", "projects", "saved.jsonl")
	writeBuildFixture(t, claude, []byte("Claude record"), 0o600)
	state := filepath.Join(home, askai.StateDirRelative)
	if err := os.Symlink(filepath.Join(home, ".claude"), state); err != nil {
		t.Fatal(err)
	}
	if err := l.uninstallUserDaemon(f.install.service, darwinUserProcessOps{}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(state); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("symlink survived purge: %v", err)
	}
	if got := readUpgradeFixtureFile(t, claude); got != "Claude record" {
		t.Fatalf("purge followed the symlink: %q", got)
	}
}

func TestDarwinDetachedStopRequiresMatchingProcessIdentity(t *testing.T) {
	f := newUserUpgradeFixture(t)
	l := f.layout
	f.gui, f.loaded = false, false
	actual := darwinDetachedProcess{PID: 101, Seconds: 42}
	var signals []int
	process := darwinUserProcessOps{
		inspect: func(int) (darwinDetachedProcess, error) {
			if !f.running {
				return darwinDetachedProcess{}, os.ErrNotExist
			}
			return actual, nil
		},
		term: func(pid int) error {
			signals = append(signals, pid)
			f.running = false
			return nil
		},
	}
	if err := l.stopUserService(context.Background(), f.install.service, process); err == nil || !strings.Contains(err.Error(), "no PID and start-time record") {
		t.Fatalf("unrecorded daemon stop = %v", err)
	}
	if err := l.writeUserDaemonFile(l.detachedRecordPath(), []byte(`{"pid":101,"start_sec":43}`)); err != nil {
		t.Fatal(err)
	}
	if err := l.stopUserService(context.Background(), f.install.service, process); err == nil || !strings.Contains(err.Error(), "start time differs") || len(signals) != 0 {
		t.Fatalf("unmatched stop = %v, signals %v", err, signals)
	}
	if err := l.writeUserDaemonFile(l.detachedRecordPath(), []byte(`{"pid":101,"start_sec":42}`)); err != nil {
		t.Fatal(err)
	}
	if err := l.stopUserService(context.Background(), f.install.service, process); err != nil || !slices.Equal(signals, []int{101}) {
		t.Fatalf("matched stop = %v, signals %v", err, signals)
	}
}

// An upgrade refreshes Ask AI's folder as an install readies it.
func TestDarwinUserUpgradeReadiesAskAIFolder(t *testing.T) {
	home := t.TempDir()
	defer func(was func(int) (string, error)) { darwinUserHome = was }(darwinUserHome)
	darwinUserHome = func(int) (string, error) { return home, nil }
	darwinLayout{root: filepath.Join(home, "lib")}.prepareAskAI(501)
	work := askai.WorkDir(home)
	guide, err := os.ReadFile(filepath.Join(work, "CLAUDE.md"))
	if err != nil || !strings.HasPrefix(string(guide), askai.GuideMarker) {
		t.Fatalf("no guide after the upgrade: %v", err)
	}
	config, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil || !strings.Contains(string(config), `"hasTrustDialogAccepted": true`) || !strings.Contains(string(config), work) {
		t.Fatalf("Claude does not trust Ask AI's folder after the upgrade: %s %v", config, err)
	}
}
