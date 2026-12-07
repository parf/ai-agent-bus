package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

type darwinUpgradeFixture struct {
	t         *testing.T
	layout    darwinLayout
	old, next checkedBundle
	jobs      []darwinRunnerJob
	loaded    map[int]bool
	loggedOut []darwinUpgradeUser
	serving   string
	trace     []string
	out       bytes.Buffer
	warnings  bytes.Buffer
}

func newDarwinUpgradeFixture(t *testing.T) *darwinUpgradeFixture {
	t.Helper()
	return darwinUpgradeFixtureWithVersion(t, "1.0.63")
}

func darwinUpgradeFixtureWithVersion(t *testing.T, installedVersion string) *darwinUpgradeFixture {
	t.Helper()
	root, bin := withInstallPaths(t)
	if err := os.Chmod(filepath.Dir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	base := filepath.Dir(root)
	l := darwinLayout{
		home: filepath.Join(base, "state", "daemon"), account: "_agentbusd",
		plist: filepath.Join(base, "jobs", "agent-busd.plist"), label: "agent-busd",
		run: filepath.Join(base, "run"),
	}
	f := &darwinUpgradeFixture{t: t, layout: l, loaded: map[int]bool{501: true, 502: true}}
	var err error
	oldTree := fixtureBundleVersion(t, installedVersion, "old")
	if err := os.Chmod(oldTree, 0o755); err != nil {
		t.Fatal(err)
	}
	f.old, err = checkBundleVersion(oldTree, "")
	if err != nil {
		t.Fatal(err)
	}
	f.next, err = checkBundle(fixtureBundle(t, "new"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "releases"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(oldTree, filepath.Join(root, "releases", f.old.releaseID)); err != nil {
		t.Fatal(err)
	}
	if _, err := selectBundle(f.old.releaseID); err != nil {
		t.Fatal(err)
	}
	f.serving = f.old.releaseID
	f.writeJob(filepath.Join(installRoot, "current", "agent-busd"), "")
	writeBuildFixture(t, f.state(""), []byte("old-db"), 0o600)
	writeBuildFixture(t, f.state("-wal"), []byte("old-wal"), 0o600)
	writeBuildFixture(t, f.state("-shm"), []byte("old-shm"), 0o600)
	for i, login := range []string{"alice", "bob", "carol"} {
		u := userRunner{person: login, uid: 501 + i, home: filepath.Join(base, login)}
		f.jobs = append(f.jobs, darwinRunnerJob{u: u, ctl: f.runnerControl(u)})
	}
	return f
}

func (f *darwinUpgradeFixture) state(suffix string) string {
	return filepath.Join(f.layout.home, "agent-bus.db"+suffix)
}

func (f *darwinUpgradeFixture) writeJob(exe, tls string) {
	job := f.layout.launchdJob(exe, "127.0.0.1:6798", "fixture@h", tls)
	writeBuildFixture(f.t, f.layout.plist, []byte(job), 0o600)
}

func (f *darwinUpgradeFixture) daemonControl(_ context.Context, args ...string) error {
	switch args[0] {
	case "print":
		f.trace = append(f.trace, "daemon print")
		if f.serving == "" {
			return errLaunchdAbsent
		}
	case "bootout":
		f.trace = append(f.trace, "daemon bootout")
		if _, err := os.Stat(upgradeJournalPath()); err != nil {
			f.t.Fatalf("daemon stopped without the journal: %v", err)
		}
		for uid, loaded := range f.loaded {
			if loaded {
				f.t.Fatalf("daemon stopped while runner %d was loaded", uid)
			}
		}
		f.serving = ""
	case "bootstrap":
		if args[1] != "system" || args[2] != f.layout.plist {
			f.t.Fatalf("daemon bootstrap used %q", args)
		}
		f.trace = append(f.trace, "daemon bootstrap")
		var err error
		f.serving, err = currentReleaseID()
		if err != nil {
			return err
		}
	}
	return nil
}

func (f *darwinUpgradeFixture) runnerControl(u userRunner) launchdControl {
	return func(_ context.Context, args ...string) error {
		switch args[0] {
		case "print":
			job := darwinRunnerJob{u: u}
			if args[1] == job.domain() || f.loaded[u.uid] {
				return nil
			}
			return errLaunchdAbsent
		case "bootout":
			if args[1] != (darwinRunnerJob{u: u}).target() {
				f.t.Fatalf("runner bootout used %q", args)
			}
			if _, err := os.Stat(upgradeJournalPath()); err != nil {
				f.t.Fatalf("runner stopped without the journal: %v", err)
			}
			f.trace = append(f.trace, "runner bootout "+u.person)
			f.loaded[u.uid] = false
		case "bootstrap":
			job := darwinRunnerJob{u: u}
			if args[1] != job.domain() || args[2] != job.path() {
				f.t.Fatalf("runner bootstrap used %q", args)
			}
			lastBoot := -1
			for i, event := range f.trace {
				if event == "daemon bootstrap" {
					lastBoot = i
				}
			}
			if f.serving == "" || lastBoot < 0 || !slices.Contains(f.trace[lastBoot+1:], "verify "+releaseVersion(f.serving)) {
				f.t.Fatalf("runner started before verification: %v", f.trace)
			}
			if _, err := os.Stat(upgradeJournalPath()); !errors.Is(err, os.ErrNotExist) {
				f.t.Fatalf("runner started before journal removal: %v", err)
			}
			f.trace = append(f.trace, "runner bootstrap "+u.person)
			f.loaded[u.uid] = true
		}
		return nil
	}
}

func (f *darwinUpgradeFixture) ops() darwinUpgradeOps {
	return darwinUpgradeOps{
		protectedParents: func(path string) error {
			return rootOwnedChain(path, filepath.Dir(installRoot), uint32(os.Geteuid()))
		},
		daemonUID:     func(string) (uint32, error) { return uint32(os.Geteuid()), nil },
		exchangeState: exchangeDarwinUpgradeHome,
		launchd:       f.daemonControl,
		loadedRunners: func() ([]darwinRunnerJob, []darwinUpgradeUser, error) {
			var out []darwinRunnerJob
			for _, job := range f.jobs {
				if f.loaded[job.u.uid] {
					out = append(out, job)
				}
			}
			return out, f.loggedOut, nil
		},
		runnerJob: func(who darwinUpgradeUser) (darwinRunnerJob, error) {
			for _, job := range f.jobs {
				if job.u.uid == who.UID && job.u.person == who.Login {
					return job, nil
				}
			}
			return darwinRunnerJob{}, fmt.Errorf("no fixture login %s", who.Login)
		},
		version: func(exe string) (string, string, error) {
			id := filepath.Base(filepath.Dir(exe))
			return releaseVersion(id), id, nil
		},
		identity: func(addr, version, build string, deadline time.Duration) (protocol.NodeIdentity, error) {
			f.trace = append(f.trace, "verify "+version)
			if addr != "127.0.0.1:6798" || deadline <= 0 || f.serving == "" || f.serving != build || releaseVersion(f.serving) != version {
				return protocol.NodeIdentity{}, fmt.Errorf("identity was %s, asked for %s %s at %s", f.serving, version, build, addr)
			}
			return protocol.NodeIdentity{Version: version, Build: build}, nil
		},
		space: enoughBackupSpace, prerequisites: func() error { return nil },
		out: &f.out, warnings: &f.warnings,
	}
}

func (f *darwinUpgradeFixture) assertCurrent(id string) {
	f.t.Helper()
	link, err := os.Readlink(filepath.Join(installRoot, "current"))
	if err != nil || link != filepath.Join("releases", id) {
		f.t.Fatalf("current = %q, %v, want %s", link, err, id)
	}
}

func (f *darwinUpgradeFixture) journal() upgradeJournal {
	f.t.Helper()
	data, err := os.ReadFile(upgradeJournalPath())
	if err != nil {
		f.t.Fatal(err)
	}
	j, err := decodeUpgradeJournal(data)
	if err != nil {
		f.t.Fatal(err)
	}
	return j
}

// assertReleases checks the release directories left on disk, by name.
func (f *darwinUpgradeFixture) assertReleases(ids ...string) {
	f.t.Helper()
	entries, err := os.ReadDir(filepath.Join(installRoot, "releases"))
	if err != nil {
		f.t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			got = append(got, e.Name())
		}
	}
	slices.Sort(ids)
	if !slices.Equal(got, ids) {
		f.t.Fatalf("releases = %v, want %v", got, ids)
	}
}

func (f *darwinUpgradeFixture) assertFinished(id string) {
	f.t.Helper()
	f.assertCurrent(id)
	if f.serving != id || !f.loaded[501] || !f.loaded[502] || f.loaded[503] {
		f.t.Fatalf("wrong serving release or runners: %s, %v", f.serving, f.loaded)
	}
	if _, err := os.Stat(upgradeJournalPath()); !errors.Is(err, os.ErrNotExist) {
		f.t.Fatalf("journal not cleared: %v", err)
	}
}

func TestDarwinUpgradeRestartsRunnersAfterVerifyingDaemon(t *testing.T) {
	f := newDarwinUpgradeFixture(t)
	tls := filepath.Join(filepath.Dir(f.layout.home), "tls")
	carryTLSFixture(t, tls)
	savedRead := readTLSAsDaemon
	t.Cleanup(func() { readTLSAsDaemon = savedRead })
	readTLSAsDaemon = func(string, string) error { return nil }
	f.writeJob(filepath.Join(installRoot, "current", "agent-busd"), tls)
	job := readUpgradeFixtureFile(t, f.layout.plist)

	if err := upgradeDarwinBundle(f.layout, f.next, f.ops()); err != nil {
		t.Fatal(err)
	}
	f.assertFinished(f.next.releaseID)
	want := []string{"daemon print", "verify 1.0.63", "runner bootout alice", "runner bootout bob", "daemon bootout", "daemon print", "daemon bootstrap", "verify " + f.next.releaseIDVersion(), "runner bootstrap alice", "runner bootstrap bob"}
	if !slices.Equal(f.trace, want) {
		t.Fatalf("launchd order = %v, want %v", f.trace, want)
	}
	if got := readUpgradeFixtureFile(t, f.layout.plist); got != job {
		t.Fatal("upgrade changed the launchd job")
	}
	if got := f.out.String(); !strings.Contains(got, "before stop: DB 6 bytes, WAL 7 bytes, SHM 7 bytes") ||
		!strings.Contains(got, "after stop: DB 6 bytes, WAL 7 bytes, SHM 7 bytes") {
		t.Fatalf("upgrade did not report the non-empty WAL after the stop:\n%s", got)
	}
	snapshots, err := os.ReadDir(darwinBackupRoot(f.layout))
	if err != nil || len(snapshots) != 1 {
		t.Fatalf("expected one persistent snapshot: %v, %v", snapshots, err)
	}
	if got := readUpgradeFixtureFile(t, filepath.Join(darwinBackupRoot(f.layout), snapshots[0].Name(), "agent-bus.db-wal")); got != "old-wal" {
		t.Fatalf("snapshot WAL = %q", got)
	}
	f.assertReleases(f.next.releaseID)
	if !strings.Contains(f.out.String(), "removed older releases: "+f.old.releaseID) {
		t.Fatalf("upgrade did not report the pruned release:\n%s", f.out.String())
	}
}

func TestDarwinUpgradeRegeneratesSystemDaemonPlist(t *testing.T) {
	f := newDarwinUpgradeFixture(t)
	l := f.layout
	l.login = "parf"
	exe := filepath.Join(installRoot, "current", "agent-busd")
	want := l.launchdJob(exe, "127.0.0.1:6798", "fixture@h", "")
	keys := "<string>--ssh-keys</string>\n\t\t<string>" + filepath.Join(l.home, ".ssh", "authorized_keys") + "</string>\n\t\t"
	old := strings.Replace(want, keys, "", 1)
	if old == want {
		t.Fatal("failed to recreate the old daemon job")
	}
	writeBuildFixture(t, f.layout.plist, []byte(old), 0o600)
	f.interruptAfterSwitch()
	if got := readUpgradeFixtureFile(t, l.plist); got != want {
		t.Fatalf("new daemon job did not carry settings and add the key arguments:\n%s", got)
	}
	ops := f.ops()
	ctl := ops.launchd
	ops.launchd = func(ctx context.Context, args ...string) error {
		if args[0] == "bootstrap" && readUpgradeFixtureFile(t, l.plist) != old {
			t.Fatal("recovery bootstrapped the daemon before restoring the original plist")
		}
		return ctl(ctx, args...)
	}
	if err := recoverDarwinUpgrade(l, ops); err != nil {
		t.Fatal(err)
	}
	f.assertFinished(f.old.releaseID)
	if got := readUpgradeFixtureFile(t, l.plist); got != old {
		t.Fatal("recovery changed the original plist")
	}
}

func TestDarwinUpgradeFailedSelectorKeepsCurrentLink(t *testing.T) {
	f := newDarwinUpgradeFixture(t)
	// Block creation of the temporary selector without moving current.
	trap := filepath.Join(installRoot, fmt.Sprintf(".current-%d", os.Getpid()), "keep")
	writeBuildFixture(t, trap, nil, 0o600)
	err := upgradeDarwinBundle(f.layout, f.next, f.ops())
	if err == nil || !strings.Contains(err.Error(), "select new release") {
		t.Fatalf("failed selector returned %v", err)
	}
	f.assertFinished(f.old.releaseID)
	f.assertReleases(f.old.releaseID, f.next.releaseID)
}

func TestDarwinUpgradeRollsBackAnUnhealthyNewRelease(t *testing.T) {
	f := newDarwinUpgradeFixture(t)
	ops := f.ops()
	verify := ops.identity
	ops.identity = func(addr, version, build string, deadline time.Duration) (protocol.NodeIdentity, error) {
		if version == f.next.releaseIDVersion() {
			writeBuildFixture(t, f.state(""), []byte("new DB writes"), 0o600)
			return protocol.NodeIdentity{}, fmt.Errorf("the new daemon reported the wrong build")
		}
		return verify(addr, version, build, deadline)
	}
	err := upgradeDarwinBundle(f.layout, f.next, ops)
	if err == nil || !strings.Contains(err.Error(), "rolled back to 1.0.63 (state snapshot restored)") {
		t.Fatalf("upgrade returned %v", err)
	}
	f.assertFinished(f.old.releaseID)
	if got := readUpgradeFixtureFile(t, f.state("")); got != "old-db" {
		t.Fatalf("rollback retained new DB writes: %q", got)
	}
	f.assertReleases(f.old.releaseID, f.next.releaseID)
}

func TestRecoverDarwinUpgradeAfterRebootOnNewRelease(t *testing.T) {
	f := newDarwinUpgradeFixture(t)
	f.interruptAfterSwitch()
	j := f.journal()
	f.assertCurrent(f.next.releaseID)
	if j.Backup == "" || len(j.MacRunners) != 2 || f.serving != f.next.releaseID {
		t.Fatalf("interruption did not reach the new release: %+v, %s", j, f.serving)
	}
	// Alice logged in after reboot. Bob's job was recorded before the
	// switch and can be restarted once his graphical domain is available.
	f.loaded[501] = true
	writeBuildFixture(t, f.state(""), []byte("new DB writes"), 0o600)
	writeBuildFixture(t, f.state("-wal"), []byte("new WAL writes"), 0o600)
	f.trace = nil
	if err := recoverDarwinUpgrade(f.layout, f.ops()); err != nil {
		t.Fatal(err)
	}
	f.assertFinished(f.old.releaseID)
	if got := readUpgradeFixtureFile(t, f.state("")); got != "old-db" {
		t.Fatalf("recovery did not restore the snapshot DB: %q", got)
	}
	if got := readUpgradeFixtureFile(t, f.state("-wal")); got != "old-wal" {
		t.Fatalf("recovery did not restore the snapshot WAL: %q", got)
	}
	want := []string{"runner bootout alice", "daemon bootout", "daemon print", "daemon bootstrap", "verify 1.0.63", "runner bootstrap alice", "runner bootstrap bob"}
	if !slices.Equal(f.trace, want) {
		t.Fatalf("rollback launchd order = %v, want %v", f.trace, want)
	}
	if _, err := os.Stat(j.Backup); err != nil {
		t.Fatalf("recovery did not retain the snapshot: %v", err)
	}
	f.assertReleases(f.old.releaseID, f.next.releaseID)
}

func TestRecoverDarwinUpgradeRejectsChangedJob(t *testing.T) {
	f := newDarwinUpgradeFixture(t)
	f.interruptAfterSwitch()
	before := readUpgradeFixtureFile(t, f.layout.plist)
	writeBuildFixture(t, f.layout.plist, []byte(before+"\n"), 0o600)
	f.trace = nil
	err := recoverDarwinUpgrade(f.layout, f.ops())
	if err == nil || !strings.Contains(err.Error(), "changed after the upgrade began") {
		t.Fatalf("recovery accepted a job whose digest changed: %v", err)
	}
	f.assertCurrent(f.next.releaseID)
	if len(f.trace) != 0 {
		t.Fatalf("recovery contacted launchd despite the refusal: %v", f.trace)
	}
	f.journal()
}

func (f *darwinUpgradeFixture) interruptAfterSwitch() {
	f.t.Helper()
	type powerLoss struct{}
	defer func() {
		if _, ok := recover().(powerLoss); !ok {
			f.t.Fatal("upgrade did not reach the new release's verification")
		}
	}()
	ops := f.ops()
	verify := ops.identity
	ops.identity = func(addr, version, build string, deadline time.Duration) (protocol.NodeIdentity, error) {
		if version == f.next.releaseIDVersion() {
			panic(powerLoss{})
		}
		return verify(addr, version, build, deadline)
	}
	if err := upgradeDarwinBundle(f.layout, f.next, ops); err != nil {
		f.t.Fatal(err)
	}
}

func TestRecoverDarwinUpgradeKeepsOldReleaseWritesBeforeSelection(t *testing.T) {
	f := newDarwinUpgradeFixture(t)
	if err := makeDarwinBackupRoot(f.layout); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(darwinBackupRoot(f.layout), "saved")
	if err := copyTreeAtomic(f.layout.home, backup); err != nil {
		t.Fatal(err)
	}
	job := readUpgradeFixtureFile(t, f.layout.plist)
	j := upgradeJournal{OldRelease: f.old.releaseID, NewRelease: f.next.releaseID, UnitSHA256: bytesSHA256([]byte(job)), Backup: backup}
	if err := writeUpgradeJournal(j); err != nil {
		t.Fatal(err)
	}
	writeBuildFixture(t, f.state(""), []byte("old release wrote after reboot"), 0o600)
	if err := recoverDarwinUpgrade(f.layout, f.ops()); err != nil {
		t.Fatal(err)
	}
	f.assertFinished(f.old.releaseID)
	if got := readUpgradeFixtureFile(t, f.state("")); got != "old release wrote after reboot" {
		t.Fatalf("recovery dropped old release writes: %q", got)
	}
}

func readUpgradeFixtureFile(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A downgrade runs like any upgrade: the older archive is checked, selected
// and verified, and only it is kept.
func TestDarwinUpgradeAcceptsAnOlderBundle(t *testing.T) {
	f := darwinUpgradeFixtureWithVersion(t, "99.0.0")
	if err := upgradeDarwinBundle(f.layout, f.next, f.ops()); err != nil {
		t.Fatalf("Darwin upgrade refused an older bundle: %v", err)
	}
	f.assertFinished(f.next.releaseID)
	f.assertReleases(f.next.releaseID)
}

func TestDarwinUpgradeRefusesBeforeStoppingTheOldRelease(t *testing.T) {
	for _, tc := range []struct {
		name, refusal string
		prepare       func(*darwinUpgradeFixture, *darwinUpgradeOps)
		keepsJournal  bool
	}{
		{"no current", "read current release", func(f *darwinUpgradeFixture, _ *darwinUpgradeOps) {
			if err := os.Remove(filepath.Join(installRoot, "current")); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"unsafe current", "unsafe target", func(f *darwinUpgradeFixture, _ *darwinUpgradeOps) {
			current := filepath.Join(installRoot, "current")
			if err := os.Remove(current); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("/different/install", current); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"damaged rollback target", "not a valid rollback target", func(f *darwinUpgradeFixture, _ *darwinUpgradeOps) {
			writeBuildFixture(f.t, filepath.Join(installRoot, "releases", f.old.releaseID, "agent-busd"), []byte("wrong digest"), 0o755)
		}, false},
		{"same release", "already current", func(f *darwinUpgradeFixture, _ *darwinUpgradeOps) {
			f.next = f.old
		}, false},
		{"journal exists", "run agent-bus-setup --recover first", func(f *darwinUpgradeFixture, _ *darwinUpgradeOps) {
			if err := writeUpgradeJournal(upgradeJournal{OldRelease: f.old.releaseID, NewRelease: f.next.releaseID, UnitSHA256: "digest"}); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"missing job", "read installed launchd job", func(f *darwinUpgradeFixture, _ *darwinUpgradeOps) {
			if err := os.Remove(f.layout.plist); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"exec job", "does not start the managed current release", func(f *darwinUpgradeFixture, _ *darwinUpgradeOps) {
			f.writeJob("/opt/source/agent-busd", "")
		}, false},
		{"program overrides argv", "expected Program to name", func(f *darwinUpgradeFixture, _ *darwinUpgradeOps) {
			job := readUpgradeFixtureFile(f.t, f.layout.plist)
			job = strings.Replace(job, "<key>ProgramArguments</key>", "<key>Program</key><string>/other/agent-busd</string><key>ProgramArguments</key>", 1)
			writeBuildFixture(f.t, f.layout.plist, []byte(job), 0o600)
		}, false},
		{"job not loaded", "not loaded", func(_ *darwinUpgradeFixture, ops *darwinUpgradeOps) {
			ops.launchd = func(context.Context, ...string) error { return errLaunchdAbsent }
		}, false},
		{"job not serving", "not serving", func(_ *darwinUpgradeFixture, ops *darwinUpgradeOps) {
			ops.identity = func(string, string, string, time.Duration) (protocol.NodeIdentity, error) {
				return protocol.NodeIdentity{}, errors.New("wrong build at identity")
			}
		}, false},
		{"broken TLS", "cannot keep TLS", func(f *darwinUpgradeFixture, _ *darwinUpgradeOps) {
			f.writeJob(filepath.Join(installRoot, "current", "agent-busd"), filepath.Join(f.t.TempDir(), "missing"))
		}, false},
		{"daemon cannot read TLS", "cannot read", func(f *darwinUpgradeFixture, _ *darwinUpgradeOps) {
			dir := filepath.Join(f.t.TempDir(), "tls")
			saved := readTLSAsDaemon
			f.t.Cleanup(func() { readTLSAsDaemon = saved })
			readTLSAsDaemon = func(string, string) error { return os.ErrPermission }
			carryTLSFixture(f.t, dir)
			f.writeJob(filepath.Join(installRoot, "current", "agent-busd"), dir)
		}, false},
		{"low space", "not enough free space", func(_ *darwinUpgradeFixture, ops *darwinUpgradeOps) {
			ops.space = func(string, string) error { return errors.New("not enough free space") }
		}, false},
		{"prerequisite missing", "upgrade prerequisites: brew missing", func(_ *darwinUpgradeFixture, ops *darwinUpgradeOps) {
			ops.prerequisites = func() error { return errors.New("brew missing") }
		}, false},
		{"wrong staged manifest", "has a different manifest", func(f *darwinUpgradeFixture, _ *darwinUpgradeOps) {
			other := fixtureBundle(f.t, "different contents, same version")
			if err := os.Chmod(other, 0o755); err != nil {
				f.t.Fatal(err)
			}
			if err := os.Rename(other, filepath.Join(installRoot, "releases", f.next.releaseID)); err != nil {
				f.t.Fatal(err)
			}
		}, false},
		{"damaged incoming stage", "stage release", func(f *darwinUpgradeFixture, _ *darwinUpgradeOps) {
			writeBuildFixture(f.t, filepath.Join(f.next.root, "agent-busd"), []byte("wrong digest"), 0o755)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDarwinUpgradeFixture(t)
			ops := f.ops()
			tc.prepare(f, &ops)
			current := filepath.Join(installRoot, "current")
			before, beforeErr := os.Readlink(current)
			jobBefore, _ := os.ReadFile(f.layout.plist)

			err := upgradeDarwinBundle(f.layout, f.next, ops)
			if err == nil || !strings.Contains(err.Error(), tc.refusal) {
				t.Fatalf("upgrade returned %v, want %q", err, tc.refusal)
			}
			for _, action := range f.trace {
				if strings.Contains(action, "boot") {
					t.Fatalf("refused upgrade changed a launchd job: %v", f.trace)
				}
			}
			after, afterErr := os.Readlink(current)
			if after != before || errors.Is(afterErr, os.ErrNotExist) != errors.Is(beforeErr, os.ErrNotExist) {
				t.Fatalf("refused upgrade changed current: %q to %q", before, after)
			}
			jobAfter, _ := os.ReadFile(f.layout.plist)
			if !bytes.Equal(jobAfter, jobBefore) {
				t.Fatal("refused upgrade changed the job file")
			}
			if _, err := os.Lstat(upgradeJournalPath()); tc.keepsJournal != (err == nil) {
				t.Fatalf("refused upgrade has unexpected journal state: %v", err)
			}
		})
	}
}

func TestDarwinUpgradeProbesExactRunnerTargets(t *testing.T) {
	users, err := darwinUpgradeUsers("alice 501\nbob 502\ncarol 503\n_agentbusd 455\nroot 0\n")
	if err != nil {
		t.Fatal(err)
	}
	var probes []string
	control := func(_ context.Context, args ...string) error {
		probes = append(probes, strings.Join(args, " "))
		if strings.HasPrefix(args[1], "gui/502/") {
			return errLaunchdAbsent
		}
		return nil
	}
	jobs, _, err := loadedDarwinRunners(t.Context(), users, control, func(who darwinUpgradeUser) (darwinRunnerJob, error) {
		return darwinRunnerJob{u: userRunner{person: who.Login, uid: who.UID}}, nil
	})
	if err != nil || len(jobs) != 2 || jobs[0].u.person != "alice" || jobs[1].u.person != "carol" {
		t.Fatalf("loaded runner jobs = %v, %v", jobs, err)
	}
	want := []string{"print gui/501/" + darwinRunnerLabel, "print gui/502/" + darwinRunnerLabel, "print gui/503/" + darwinRunnerLabel}
	if !slices.Equal(probes, want) {
		t.Fatalf("launchd probes = %v, want %v", probes, want)
	}
}

// fakeLaunchctl is a launchctl stand-in that answers print for each user's
// GUI target as macOS does: a logged-out user's domain does not exist.
func fakeLaunchctl(t *testing.T, answers map[string]string) launchdControl {
	t.Helper()
	var script strings.Builder
	script.WriteString("#!/bin/sh\ncase \"$2\" in\n")
	for target, answer := range answers {
		fmt.Fprintf(&script, "%s) %s ;;\n", target, answer)
	}
	script.WriteString("esac\nexit 0\n")
	path := filepath.Join(t.TempDir(), "launchctl")
	if err := os.WriteFile(path, []byte(script.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	return func(ctx context.Context, args ...string) error {
		return runLaunchctl(ctx, append([]string{path}, args...), args)
	}
}

func TestDarwinUpgradeSkipsTheRunnersOfLoggedOutUsers(t *testing.T) {
	users := []darwinUpgradeUser{{"alice", 501}, {"bob", 502}, {"carol", 503}}
	control := fakeLaunchctl(t, map[string]string{
		"gui/502/" + darwinRunnerLabel: `echo "Could not print domain: 125: Domain does not support specified action"; exit 125`,
		"gui/503/" + darwinRunnerLabel: `echo 'Could not find service "` + darwinRunnerLabel + `" in domain for user gui: 503'; exit 113`,
	})
	jobs, loggedOut, err := loadedDarwinRunners(t.Context(), users, control, func(who darwinUpgradeUser) (darwinRunnerJob, error) {
		return darwinRunnerJob{u: userRunner{person: who.Login, uid: who.UID}}, nil
	})
	if err != nil {
		t.Fatalf("a logged-out user refused the upgrade: %v", err)
	}
	if len(jobs) != 1 || jobs[0].u.person != "alice" {
		t.Fatalf("loaded runner jobs = %v, want alice's alone", jobs)
	}
	if !slices.Equal(loggedOut, []darwinUpgradeUser{{"bob", 502}}) {
		t.Fatalf("logged-out users = %v, want bob", loggedOut)
	}
}

func TestDarwinUpgradeRefusesAnyOtherRunnerInspectionFailure(t *testing.T) {
	users := []darwinUpgradeUser{{"alice", 501}, {"bob", 502}}
	for name, answer := range map[string]string{
		"other 125":     `echo "Domain does not support specified action"; exit 125`,
		"generic 125":   `echo "Could not print domain: 125: other"; exit 125`,
		"not permitted": `echo "Operation not permitted"; exit 1`,
		"other 113":     `echo "another launchctl error"; exit 113`,
	} {
		control := fakeLaunchctl(t, map[string]string{"gui/502/" + darwinRunnerLabel: answer})
		_, _, err := loadedDarwinRunners(t.Context(), users, control, func(who darwinUpgradeUser) (darwinRunnerJob, error) {
			return darwinRunnerJob{u: userRunner{person: who.Login, uid: who.UID}}, nil
		})
		if err == nil || !strings.Contains(err.Error(), "inspect bob's runner job") || errors.Is(err, errLaunchdAbsent) {
			t.Errorf("%s: inspection returned %v, want a refusal naming bob", name, err)
		}
	}
}

func TestDarwinSystemTargetNeverReadsAsAMissingDomain(t *testing.T) {
	control := fakeLaunchctl(t, map[string]string{
		"system/agent-busd": `echo "Could not print domain: 125: Domain does not support specified action"; exit 125`,
	})
	err := control(t.Context(), "print", "system/agent-busd")
	if err == nil || errors.Is(err, errLaunchdAbsent) {
		t.Fatalf("system print returned %v, want a failure that is not absence", err)
	}
}

func TestDarwinUpgradeJournalsLoggedOutUsersAndRollbackNeverStartsThem(t *testing.T) {
	f := newDarwinUpgradeFixture(t)
	carol := darwinUpgradeUser{Login: "carol", UID: 503}
	f.loggedOut = []darwinUpgradeUser{carol}
	f.interruptAfterSwitch()
	j := f.journal()
	if !slices.Equal(j.MacLoggedOut, []darwinUpgradeUser{carol}) || len(j.MacRunners) != 2 {
		t.Fatalf("journal = %+v, want carol recorded as logged out beside two runners", j)
	}
	// Carol is still logged out at recovery: setup stopped no runner of
	// hers, so it starts none.
	f.trace = nil
	if err := recoverDarwinUpgrade(f.layout, f.ops()); err != nil {
		t.Fatal(err)
	}
	f.assertFinished(f.old.releaseID)
	for _, step := range f.trace {
		if strings.HasSuffix(step, " carol") {
			t.Fatalf("recovery touched carol's runner: %v", f.trace)
		}
	}
}

func TestDarwinRecoveryHandlesARunnerLoadedByALoginLikeAnyOther(t *testing.T) {
	f := newDarwinUpgradeFixture(t)
	f.loggedOut = []darwinUpgradeUser{{Login: "carol", UID: 503}}
	f.interruptAfterSwitch()
	// Carol logs in before the recovery and launchd loads her runner.
	f.loggedOut = nil
	f.loaded[503] = true
	f.trace = nil
	if err := recoverDarwinUpgrade(f.layout, f.ops()); err != nil {
		t.Fatal(err)
	}
	want := []string{"runner bootout carol", "daemon bootout", "daemon print", "daemon bootstrap", "verify 1.0.63", "runner bootstrap carol", "runner bootstrap alice", "runner bootstrap bob"}
	if !slices.Equal(f.trace, want) {
		t.Fatalf("recovery launchd order = %v, want %v", f.trace, want)
	}
	if !f.loaded[501] || !f.loaded[502] || !f.loaded[503] {
		t.Fatalf("runners after recovery = %v, want all three", f.loaded)
	}
}

func TestRestoreRunnerListLeavesLoggedOutUsersAlone(t *testing.T) {
	f := newDarwinUpgradeFixture(t)
	saved := []darwinUpgradeUser{{"alice", 501}, {"carol", 503}}
	got := f.ops().restoreRunnerList(nil, saved, []darwinUpgradeUser{{"carol", 503}})
	if len(got) != 1 || got[0].u.person != "alice" {
		t.Fatalf("restored runners = %v, want alice alone", got)
	}
}
