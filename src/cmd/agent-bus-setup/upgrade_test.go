package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestUpgradePreservesExactlyTheCurrentUnit(t *testing.T) {
	unit := []byte(unitFor("/usr/local/lib/agent-bus/current/agent-busd", "127.0.0.1:7777", "owner@h", nil, ""))
	j := upgradeJournal{UnitSHA256: bytesSHA256(unit)}
	if !upgradeUnitMatches(j, unit) {
		t.Fatal("current unit refused")
	}
	if upgradeUnitMatches(j, append(unit, []byte("# operator edit\n")...)) {
		t.Fatal("changed unit accepted")
	}
}

func TestUnitAddressRequiresExplicitManagedAddress(t *testing.T) {
	if _, err := unitAddress([]byte("ExecStart=/bin/agent-busd -addr 127.0.0.1:7777\n")); err == nil {
		t.Fatal("obsolete single-dash unit accepted")
	}
	unit := []byte("[Service]\nExecStart=/usr/local/lib/agent-bus/current/agent-busd --addr 127.0.0.1:7777\n")
	got, err := unitAddress(unit)
	if err != nil || got != "127.0.0.1:7777" {
		t.Fatalf("address=%q err=%v", got, err)
	}
	current := unitFor("/usr/local/bin/agent-busd", "127.0.0.1:8888", "owner@h", nil, "")
	if got, err := unitAddress([]byte(current)); err != nil || got != "127.0.0.1:8888" {
		t.Fatalf("current unit address=%q err=%v", got, err)
	}
	if _, err := unitAddress([]byte("[Service]\nExecStart=/bin/agent-busd\n")); err == nil || !strings.Contains(err.Error(), "-addr") {
		t.Fatalf("missing address: %v", err)
	}
}

func TestCurrentReleaseRejectsTargetsOutsideReleaseDirectory(t *testing.T) {
	root, _ := withInstallPaths(t)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../elsewhere", filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	if _, err := currentReleaseID(); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("unsafe current target: %v", err)
	}
}

func TestUpgradeJournalIsDurableAndStrict(t *testing.T) {
	root, _ := withInstallPaths(t)
	j := upgradeJournal{OldRelease: "0.5.68-old", NewRelease: "0.5.69-new", Backup: "/state/backup", UnitSHA256: "abc"}
	if err := writeUpgradeJournal(j); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, upgradeJournalName))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"old_release": "0.5.68-old"`, `"new_release": "0.5.69-new"`, `"backup": "/state/backup"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("journal missing %s: %s", want, b)
		}
	}
	info, err := os.Stat(filepath.Join(root, upgradeJournalName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("journal mode=%v", info.Mode().Perm())
	}
}

// The pre-selection Darwin recovery fixture still calls this helper. Keep
// its snapshot on the Darwin path without changing that fixture.
func copyTreeAtomic(source, destination string) error {
	return snapshotDarwinState(source, destination)
}

func TestStateBackupAndRestoreReplaceTheWholeTree(t *testing.T) {
	state := testLinuxUpgradeState(t)
	source := state.home
	backup := filepath.Join(state.backups, "old")
	if err := os.MkdirAll(filepath.Join(source, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "dump.json"), []byte("old snapshot\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "token"), []byte("old credential\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, ".ssh", "authorized_keys"), []byte("old key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("dump.json", filepath.Join(source, "snapshot-link")); err != nil {
		t.Fatal(err)
	}
	if err := state.copyTreeAtomic(backup); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "dump.json"), []byte("updated snapshot\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(source, "token")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "new-file"), []byte("must disappear\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := state.restoreTreeAtomic(backup, exchangeDarwinEntries); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"dump.json": "old snapshot\n", "token": "old credential\n", filepath.Join(".ssh", "authorized_keys"): "old key\n",
	} {
		got, err := os.ReadFile(filepath.Join(source, name))
		if err != nil || string(got) != want {
			t.Errorf("%s=%q err=%v", name, got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(source, "new-file")); !os.IsNotExist(err) {
		t.Fatalf("new-release residue survived restore: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(backup, "dump.json")); err != nil || string(got) != "old snapshot\n" {
		t.Fatalf("backup was consumed: %q %v", got, err)
	}
	if target, err := os.Readlink(filepath.Join(source, "snapshot-link")); err != nil || target != "dump.json" {
		t.Fatalf("state symlink=%q err=%v", target, err)
	}
	if info, err := os.Stat(filepath.Join(source, "token")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("credential mode=%v err=%v", info.Mode().Perm(), err)
	}
}

// These fixtures exercise only filesystem helpers. Their callbacks perform a
// scratch rename or inject an interruption. They never start a service, run
// setup, or resolve a command.
func testLinuxUpgradeState(t *testing.T) linuxUpgradeState {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Linux state exchange")
	}
	base := t.TempDir()
	if err := os.Chmod(base, 0o700); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(base, "state")
	home := filepath.Join(stateDir, "daemon")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	uid := uint32(os.Geteuid())
	return linuxUpgradeState{
		top: base, home: home, backups: filepath.Join(stateDir, "backups"),
		setupUID: uid, daemonUID: uid, mountID: linuxMountID,
	}
}

func writeLinuxUpgradeFixture(t *testing.T, name, value string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLinuxRollbackInterruption(t *testing.T) {
	cut := errors.New("fixture interrupted rollback")
	for _, point := range []string{"before exchange", "after exchange", "after selection"} {
		t.Run(point, func(t *testing.T) {
			state := testLinuxUpgradeState(t)
			withInstallPaths(t)
			j := upgradeJournal{OldRelease: "1.0.1-old", NewRelease: "1.0.2-new", Backup: filepath.Join(state.backups, "old")}
			db := filepath.Join(state.home, "data")
			writeLinuxUpgradeFixture(t, db, "old snapshot")
			if err := state.copyTreeAtomic(j.Backup); err != nil {
				t.Fatal(err)
			}
			writeLinuxUpgradeFixture(t, db, "new state")
			if _, err := selectBundle(j.NewRelease); err != nil {
				t.Fatal(err)
			}
			assertPair := func(wantRelease, wantData string) {
				t.Helper()
				release, err := currentReleaseID()
				if err != nil || release != wantRelease {
					t.Fatalf("selected %q, want %q: %v", release, wantRelease, err)
				}
				data, err := os.ReadFile(db)
				if err != nil || string(data) != wantData {
					t.Fatalf("live daemon state %q, want %q: %v", data, wantData, err)
				}
			}
			exchanges := 0
			exchange := func(from int, stage string, to int, home string) error {
				exchanges++
				assertPair(j.NewRelease, "new state")
				if point == "before exchange" {
					return cut
				}
				return exchangeDarwinEntries(from, stage, to, home)
			}
			selectOld := func(id string) (string, error) {
				assertPair(j.NewRelease, "old snapshot")
				if point == "after exchange" {
					return "", cut
				}
				if _, err := selectBundle(id); err != nil {
					return "", err
				}
				return "", cut
			}
			err := rollbackLinuxState(j, j.NewRelease, state, exchange, selectOld)
			if !errors.Is(err, cut) || exchanges != 1 {
				t.Fatalf("rollback did not reach exactly one atomic exchange before %s: exchanges=%d, err=%v", point, exchanges, err)
			}

			wantRelease, wantData := j.NewRelease, "old snapshot"
			switch point {
			case "before exchange":
				wantData = "new state"
			case "after selection":
				wantRelease = j.OldRelease
			}
			assertPair(wantRelease, wantData)

			// A retry while new is selected restores the same snapshot. A
			// retry after the old daemon boots must keep its new writes.
			if wantRelease == j.OldRelease {
				writeLinuxUpgradeFixture(t, db, "old release continued")
				wantData = "old release continued"
			} else {
				wantData = "old snapshot"
			}
			if err := rollbackLinuxState(j, wantRelease, state, exchangeDarwinEntries, selectBundle); err != nil {
				t.Fatal(err)
			}
			assertPair(j.OldRelease, wantData)
		})
	}
}

func TestLinuxUpgradeRefusesUnsupportedExchange(t *testing.T) {
	for _, errno := range []error{unix.EXDEV, unix.EINVAL} {
		t.Run(errno.Error(), func(t *testing.T) {
			state := testLinuxUpgradeState(t)
			data := filepath.Join(state.home, "data")
			writeLinuxUpgradeFixture(t, data, "live")
			probes := 0
			err := state.preflight(func(from int, stage string, to int, home string) error {
				probes++
				for _, parent := range []int{from, to} {
					dir, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", parent))
					if err != nil || filepath.Dir(dir) != filepath.Dir(state.home) {
						t.Fatalf("exchange probe is not beside the live home: %q: %v", dir, err)
					}
				}
				return errno
			})
			if probes != 1 || !errors.Is(err, errno) || !strings.Contains(err.Error(), "before stopping the daemon") ||
				!strings.Contains(err.Error(), "RENAME_EXCHANGE") {
				t.Fatalf("preflight did not name unsupported exchange: probes=%d, err=%v", probes, err)
			}
			if got, err := os.ReadFile(data); err != nil || string(got) != "live" {
				t.Fatalf("probe changed live state: %q: %v", got, err)
			}
			if files, err := os.ReadDir(filepath.Dir(state.home)); err != nil || len(files) != 1 {
				t.Fatalf("probe left scratch entries: %v: %v", files, err)
			}
		})
	}
}

func TestLinuxUpgradeRejectsUnsafeStateAncestor(t *testing.T) {
	for _, kind := range []string{"symlink", "group-writable"} {
		t.Run(kind, func(t *testing.T) {
			state := testLinuxUpgradeState(t)
			parent := filepath.Dir(state.home)
			if kind == "symlink" {
				if err := os.Rename(parent, parent+"-redirected"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(parent+"-redirected", parent); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Chmod(parent, 0o770); err != nil {
				t.Fatal(err)
			}
			called := false
			err := state.preflight(func(int, string, int, string) error {
				called = true
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), parent) || called {
				t.Fatalf("unsafe state ancestor was used: probe=%v, err=%v", called, err)
			}
			if _, err := os.Lstat(state.backups); !os.IsNotExist(err) {
				t.Fatalf("preflight wrote through unsafe ancestor: %v", err)
			}
		})
	}
}

func TestLinuxCopyTreeRejectsPlantedLinks(t *testing.T) {
	state := testLinuxUpgradeState(t)
	writeLinuxUpgradeFixture(t, filepath.Join(state.home, "data"), "private")
	parent, err := openLinuxUpgradeDirectory(state.top, filepath.Dir(state.home), state.setupUID)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	source, err := state.openHome(parent, filepath.Base(state.home))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	stage, err := newLinuxStateStage(parent, state.setupUID)
	if err != nil {
		t.Fatal(err)
	}
	defer removeLinuxStateStage(stage, parent, state.mountID)
	checkMount, err := linuxMountGuard(parent, state.mountID)
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(stage.Name(), "home")); err != nil {
		t.Fatal(err)
	}
	if err := copyTree(source, stage, checkMount, finishLinuxStateCopy); !errors.Is(err, os.ErrExist) {
		t.Fatalf("planted staging home was not refused: %v", err)
	}
	if files, err := os.ReadDir(target); err != nil || len(files) != 0 {
		t.Fatalf("copy wrote to the symlink target: %v: %v", files, err)
	}
}

func TestLinuxCopyTreePublishesDirectoryMetadataLast(t *testing.T) {
	state := testLinuxUpgradeState(t)
	nested := filepath.Join(state.home, "nested")
	if err := os.Mkdir(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	writeLinuxUpgradeFixture(t, filepath.Join(nested, "data"), "private")
	if err := os.Chmod(nested, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(nested, 0o700) })
	parent, err := openLinuxUpgradeDirectory(state.top, filepath.Dir(state.home), state.setupUID)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	source, err := state.openHome(parent, filepath.Base(state.home))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	stage, err := newLinuxStateStage(parent, state.setupUID)
	if err != nil {
		t.Fatal(err)
	}
	defer removeLinuxStateStage(stage, parent, state.mountID)
	checkMount, err := linuxMountGuard(parent, state.mountID)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	if err := copyTree(source, stage, checkMount, func(src, dst *os.File) error {
		order = append(order, filepath.Base(dst.Name()))
		if filepath.Base(dst.Name()) == "nested" {
			f, err := openLinuxUpgradeAt(dst, "data", unix.O_RDONLY, 0)
			if err != nil {
				t.Fatalf("directory metadata was applied before its children: %v", err)
			}
			defer f.Close()
			if got, err := io.ReadAll(f); err != nil || string(got) != "private" {
				t.Fatalf("child was incomplete at directory metadata: %q: %v", got, err)
			}
		}
		return finishLinuxStateCopy(src, dst)
	}); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(stage.Name(), "home", "nested")
	defer os.Chmod(copied, 0o700) // Cleanup also works for an unprivileged fixture owner.
	if !slices.Equal(order, []string{"data", "nested", "home"}) {
		t.Fatalf("metadata order %v, want child before parent", order)
	}
	if info, err := os.Stat(copied); err != nil || info.Mode().Perm() != 0o500 {
		t.Fatalf("copied directory info=%v, err=%v", info, err)
	}
}

// Fake only the mount identity. All descriptors point into the test's
// scratch directory, so the fixture needs neither mount nor root.
func linuxForeignMount(path string) func(*os.File) (string, error) {
	return func(file *os.File) (string, error) {
		if file.Name() == path {
			return "foreign mount", nil
		}
		return "fixture mount", nil
	}
}

func TestLinuxUpgradeRefusesNestedMounts(t *testing.T) {
	for _, bindDirectory := range []bool{true, false} {
		name := "bind file"
		if bindDirectory {
			name = "bind directory"
		}
		t.Run(name, func(t *testing.T) {
			state := testLinuxUpgradeState(t)
			nested := filepath.Join(state.home, "sub")
			if err := os.Mkdir(nested, 0o700); err != nil {
				t.Fatal(err)
			}
			sentinel := filepath.Join(nested, "private")
			writeLinuxUpgradeFixture(t, sentinel, "outside state")
			mount := sentinel
			if bindDirectory {
				mount = nested
			}
			state.mountID = linuxForeignMount(mount)
			err := state.preflight(func(int, string, int, string) error {
				t.Fatal("a state tree with a nested mount reached the exchange probe")
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), mount) || !strings.Contains(err.Error(), "separate mount") {
				t.Fatalf("preflight did not refuse the nested mount: %v", err)
			}
		})
	}
}

func TestLinuxSnapshotRefusesNestedMounts(t *testing.T) {
	state := testLinuxUpgradeState(t)
	nested := filepath.Join(state.home, "sub")
	if err := os.Mkdir(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(nested, "private")
	writeLinuxUpgradeFixture(t, sentinel, "outside state")
	state.mountID = linuxForeignMount(nested)
	snapshot := filepath.Join(state.backups, "saved")
	err := state.copyTreeAtomic(snapshot)
	if err == nil || !strings.Contains(err.Error(), nested) || !strings.Contains(err.Error(), "separate mount") {
		t.Fatalf("snapshot did not refuse the nested mount: %v", err)
	}
	if _, err := os.Lstat(snapshot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial snapshot was published: %v", err)
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "outside state" {
		t.Fatalf("snapshot changed the nested mount: %q, %v", data, err)
	}
}

func TestLinuxCleanupPreservesForeignMount(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{name: "different mount", want: "separate mount"},
		{name: "unreadable mount ID", err: os.ErrPermission, want: "verify mount ID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := testLinuxUpgradeState(t)
			parent, err := openLinuxUpgradeDirectory(state.top, filepath.Dir(state.home), state.setupUID)
			if err != nil {
				t.Fatal(err)
			}
			defer parent.Close()
			stage, err := newLinuxStateStage(parent, state.setupUID)
			if err != nil {
				t.Fatal(err)
			}
			nested := filepath.Join(stage.Name(), "home", "sub")
			if err := os.MkdirAll(nested, 0o700); err != nil {
				stage.Close()
				t.Fatal(err)
			}
			sentinel := filepath.Join(nested, "private")
			writeLinuxUpgradeFixture(t, sentinel, "outside state")
			err = removeLinuxStateStage(stage, parent, func(file *os.File) (string, error) {
				if file.Name() == nested && tc.err != nil {
					return "", tc.err
				}
				return linuxForeignMount(nested)(file)
			})
			if data, err := os.ReadFile(sentinel); err != nil || string(data) != "outside state" {
				t.Fatalf("cleanup changed the foreign subtree: %q, %v", data, err)
			}
			if err == nil || !strings.Contains(err.Error(), nested) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("cleanup did not name the retained stage and mount: %v", err)
			}
			stage, err = openLinuxUpgradeAt(parent, filepath.Base(stage.Name()), unix.O_RDONLY|unix.O_DIRECTORY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := removeLinuxStateStage(stage, parent, state.mountID); err != nil {
				t.Fatalf("same-mount stage could not be removed: %v", err)
			}
		})
	}
}

func TestLinuxRecoveryRefusesLegacyOrdering(t *testing.T) {
	for _, tc := range []struct{ name, marker string }{
		{name: "missing"},
		{name: "unknown", marker: "selector-before-state"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := testLinuxUpgradeState(t)
			withInstallPaths(t)
			j := upgradeJournal{
				OldRelease: "1.0.1-old", NewRelease: "1.0.2-new",
				Backup: filepath.Join(state.backups, "saved"), LinuxOrder: tc.marker,
			}
			if _, err := selectBundle(j.OldRelease); err != nil {
				t.Fatal(err)
			}
			data := filepath.Join(state.home, "data")
			writeLinuxUpgradeFixture(t, data, "new state behind old selector")
			unit := filepath.Join(state.top, "daemon.service")
			unitText := "ExecStart=/fixture/current/agent-busd --addr 127.0.0.1:7777\n"
			j.UnitSHA256 = bytesSHA256([]byte(unitText))
			writeLinuxUpgradeFixture(t, unit, unitText)
			if err := writeUpgradeJournal(j); err != nil {
				t.Fatal(err)
			}
			journal := upgradeJournalPath()
			before, err := os.ReadFile(journal)
			if err != nil {
				t.Fatal(err)
			}
			called := false
			err = recoverUpgradeWith(unit, func(upgradeJournal, string) error {
				called = true
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), journal) || !strings.Contains(err.Error(), "recover by hand") || called {
				t.Fatalf("legacy journal did not refuse before calling rollback: called=%v, err=%v", called, err)
			}
			if selected, err := currentReleaseID(); err != nil || selected != j.OldRelease {
				t.Fatalf("legacy recovery changed selector: %q, %v", selected, err)
			}
			if got, err := os.ReadFile(data); err != nil || string(got) != "new state behind old selector" {
				t.Fatalf("legacy recovery changed state: %q, %v", got, err)
			}
			if got, err := os.ReadFile(journal); err != nil || string(got) != string(before) {
				t.Fatalf("legacy recovery changed the journal: %q, %v", got, err)
			}
		})
	}
}

func TestCgroupProcessInspectionDescendsDelegatedSubgroups(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"cgroup.procs": "101\n",
		filepath.Join("supervisor", "cgroup.procs"): "202\n",
		filepath.Join("web", "cgroup.procs"):        "303\n202\n",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pids, err := cgroupPIDs(root)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, pid := range pids {
		seen[pid] = true
	}
	for _, want := range []string{"101", "202", "303"} {
		if !seen[want] {
			t.Errorf("missing delegated pid %s from %v", want, pids)
		}
	}
}

func TestCurrentReleaseLinkRefusesForeignTargets(t *testing.T) {
	root, _ := withInstallPaths(t)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/elsewhere", filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	if _, err := currentReleaseID(); err == nil {
		t.Fatal("foreign current link accepted")
	}
}

func TestUpgradeJournalRejectsObsoletePayload(t *testing.T) {
	current := `{"old_release":"1.0.0-a","new_release":"1.0.1-b","unit_sha256":"abc"}`
	if _, err := decodeUpgradeJournal([]byte(current)); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{strings.Replace(current, `}`, `,"unit_before":"old unit"}`, 1), `{}`, current + ` {}`, strings.Replace(current, `"old_release"`, `"OLD_RELEASE"`, 1), strings.Replace(current, `}`, `,"unit_sha256":"other"}`, 1)} {
		if _, err := decodeUpgradeJournal([]byte(body)); err == nil {
			t.Fatalf("unsupported journal accepted: %s", body)
		}
	}
}

func TestRollbackRefusesInvalidTargetBeforeEffects(t *testing.T) {
	for _, damage := range []string{"missing", "corrupt", "mismatch", "obsolete"} {
		t.Run(damage, func(t *testing.T) {
			root, _ := withInstallPaths(t)
			bundle, err := checkBundle(fixtureBundle(t, "rollback"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := stageBundle(bundle); err != nil {
				t.Fatal(err)
			}
			if _, err := selectBundle(bundle.releaseID); err != nil {
				t.Fatal(err)
			}
			old := bundle.releaseID
			target := filepath.Join(root, "releases", old)
			switch damage {
			case "missing":
				old = "missing-release"
			case "corrupt":
				if err := os.WriteFile(filepath.Join(target, "agent-busd"), []byte("changed"), 0755); err != nil {
					t.Fatal(err)
				}
			case "mismatch":
				old = "wrong-name"
				if err := os.Rename(target, filepath.Join(root, "releases", old)); err != nil {
					t.Fatal(err)
				}
			case "obsolete":
				if err := os.Rename(filepath.Join(target, "agent-bus-ts"), filepath.Join(target, "agent-bus-web")); err != nil {
					t.Fatal(err)
				}
			}
			tools := t.TempDir()
			calls := filepath.Join(tools, "calls")
			if err := os.WriteFile(filepath.Join(tools, "systemctl"), []byte("#!/bin/sh\necho called >> \""+calls+"\"\nexit 1\n"), 0700); err != nil {
				t.Fatal(err)
			}
			withToolDirs(t, tools)
			before, err := os.Readlink(filepath.Join(root, "current"))
			if err != nil {
				t.Fatal(err)
			}
			if err := performRollback(upgradeJournal{OldRelease: old}, "unused"); err == nil {
				t.Fatal("invalid rollback target accepted")
			}
			after, err := os.Readlink(filepath.Join(root, "current"))
			if err != nil || after != before {
				t.Fatalf("refusal changed current: %q -> %q: %v", before, after, err)
			}
			if _, err := os.Stat(calls); !os.IsNotExist(err) {
				t.Fatal("refusal ran service commands")
			}
		})
	}
}

func TestUpgradeAndRecoveryValidateInstalledManifest(t *testing.T) {
	const oldVersion = "1.0.55"
	const oldArtifact = "mcp/commands/send.md"
	const manifestName = "MANIFEST.sha256"
	for _, tc := range []struct{ name, want string }{
		{"older inventory", ""},
		{"tampered artifact", oldArtifact + " does not match MANIFEST.sha256"},
		{"wrong manifest digest", oldArtifact + " does not match MANIFEST.sha256"},
		{"escaping manifest path", "unsafe path"},
		{"linked artifact", oldArtifact + " is not a regular file"},
		{"hard-linked artifact", oldArtifact + " is a hard link"},
		{"linked parent", "non-directory parent"},
		{"linked manifest", manifestName + " is not a regular file"},
		{"linked release", "is not a directory"},
		{"missing rollback binary", "agent-busd is not in MANIFEST.sha256"},
		{"non-executable rollback binary", "agent-busd is not executable"},
		{"wrong release ID", "does not match its manifest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, _ := withInstallPaths(t)
			if err := os.Chmod(filepath.Dir(root), 0o700); err != nil {
				t.Fatal(err)
			}
			names := []string{"agent-bus", "agent-busd", "agent-bus-admin", "agent-bus-runner",
				"agent-bus-setup", "agent-bus-token", "agent-bus-ts", "internal/version/VERSION", oldArtifact}
			if tc.name == "missing rollback binary" {
				names = slices.DeleteFunc(names, func(name string) bool { return name == "agent-busd" })
			}
			old := fixtureBundleInventory(t, oldVersion, "installed", names)
			manifestFile := filepath.Join(old, manifestName)
			manifest, err := os.ReadFile(manifestFile)
			if err != nil {
				t.Fatal(err)
			}
			artifact := filepath.Join(old, oldArtifact)
			write := func(path string, data []byte) {
				t.Helper()
				if err := os.WriteFile(path, data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			link := func(path string) {
				t.Helper()
				outside := filepath.Join(t.TempDir(), filepath.Base(path))
				if err := os.Rename(path, outside); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, path); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.name {
			case "tampered artifact":
				write(artifact, []byte("changed after installation"))
			case "wrong manifest digest":
				data, err := os.ReadFile(artifact)
				if err != nil {
					t.Fatal(err)
				}
				manifest = []byte(strings.Replace(string(manifest), bytesSHA256(data), strings.Repeat("0", 64), 1))
				write(manifestFile, manifest)
			case "escaping manifest path":
				manifest = fmt.Appendf(manifest, "%s  ../outside\n", strings.Repeat("0", 64))
				write(manifestFile, manifest)
			case "linked artifact":
				link(artifact)
			case "hard-linked artifact":
				if err := os.Link(artifact, filepath.Join(t.TempDir(), "other")); err != nil {
					t.Fatal(err)
				}
			case "linked parent":
				link(filepath.Dir(artifact))
			case "linked manifest":
				link(manifestFile)
			case "non-executable rollback binary":
				if err := os.Chmod(filepath.Join(old, "agent-busd"), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			id := oldVersion + "-" + bytesSHA256(manifest)
			if tc.name == "wrong release ID" {
				id = oldVersion + "-wrong"
			}
			releases := filepath.Join(root, "releases")
			if err := os.MkdirAll(releases, 0o755); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(releases, id)
			if err := os.Rename(old, target); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(target, 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.name == "linked release" {
				link(target)
			}
			if _, err := selectBundle(id); err != nil {
				t.Fatal(err)
			}

			tools := t.TempDir()
			calls := filepath.Join(tools, "calls")
			withToolDirs(t, tools)
			t.Setenv("FIXTURE_SYSTEMCTL_CALLS", calls)
			const systemctl = "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$FIXTURE_SYSTEMCTL_CALLS\"\n[ \"$1\" != reset-failed ]\n"
			if err := os.WriteFile(filepath.Join(tools, "systemctl"), []byte(systemctl), 0o700); err != nil {
				t.Fatal(err)
			}
			unitFile := filepath.Join(tools, "agent-busd.service")
			unit := []byte(unitFor(filepath.Join(root, "current", "agent-busd"), "127.0.0.1:7777", "owner@h", nil, ""))
			write(unitFile, unit)

			oldID, _, _, _, err := upgradePreflight(unitFile, "1.0.56-next")
			if tc.want == "" {
				if err != nil || oldID != id {
					t.Fatalf("preflight for older inventory: id=%q err=%v", oldID, err)
				}
				if err := os.Remove(calls); err != nil {
					t.Fatal(err)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("preflight: got %v, want %q", err, tc.want)
				}
				if _, err := os.Stat(calls); !os.IsNotExist(err) {
					t.Fatalf("preflight reached systemctl: %v", err)
				}
			}

			const next = "next-release"
			if _, err := selectBundle(next); err != nil {
				t.Fatal(err)
			}
			if err := writeUpgradeJournal(upgradeJournal{
				OldRelease: id, NewRelease: next, UnitSHA256: bytesSHA256(unit),
				LinuxOrder: linuxStateBeforeSelector,
			}); err != nil {
				t.Fatal(err)
			}
			err = recoverUpgradeWith(unitFile, func(j upgradeJournal, addr string) error {
				if j.OldRelease != id || addr != "127.0.0.1:7777" {
					t.Fatalf("recovery target %q at %q", j.OldRelease, addr)
				}
				_, err := validateLinuxRollbackRelease(j.OldRelease, filepath.Dir(root))
				return err
			})
			wantRecoveryError := tc.want
			if tc.name == "linked release" {
				wantRecoveryError = target
			}
			if tc.want == "" {
				if err != nil {
					t.Fatalf("recover older inventory: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), wantRecoveryError) {
				t.Fatalf("recovery: got %v, want %q", err, wantRecoveryError)
			}
			if _, err := os.Stat(calls); !os.IsNotExist(err) {
				t.Fatalf("recovery reached a service command: %v", err)
			}
			if selected, err := currentReleaseID(); err != nil || selected != next {
				t.Fatalf("recovery selected %q, want unchanged %q: %v", selected, next, err)
			}
		})
	}
}

// Q464: --upgrade never moves a node to an older version, whose daemon would
// open state the newer one wrote. Versions compare as numbers, the same
// version from another build is another release, and the refusal comes before
// any service command.
func TestUpgradeRefusesAnOlderBundleBeforeAnyEffect(t *testing.T) {
	const installed = "1.0.55"
	root, _ := withInstallPaths(t)
	old := fixtureBundleInventory(t, installed, "installed", []string{"agent-bus", "agent-busd", "agent-bus-admin", "agent-bus-runner",
		"agent-bus-setup", "agent-bus-token", "agent-bus-ts", "internal/version/VERSION"})
	manifest, err := os.ReadFile(filepath.Join(old, "MANIFEST.sha256"))
	if err != nil {
		t.Fatal(err)
	}
	id := installed + "-" + bytesSHA256(manifest)
	if err := os.MkdirAll(filepath.Join(root, "releases"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, filepath.Join(root, "releases", id)); err != nil {
		t.Fatal(err)
	}
	if _, err := selectBundle(id); err != nil {
		t.Fatal(err)
	}
	tools := t.TempDir()
	calls := filepath.Join(tools, "calls")
	withToolDirs(t, tools)
	if err := os.WriteFile(filepath.Join(tools, "systemctl"), []byte("#!/bin/sh\necho \"$*\" >> \""+calls+"\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	unitFile := filepath.Join(tools, "agent-busd.service")
	if err := os.WriteFile(unitFile, []byte(unitFor(filepath.Join(root, "current", "agent-busd"), "127.0.0.1:7777", "owner@h", nil, "")), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ incoming, refusal string }{
		{"1.0.54-aaaa", "older than the installed 1.0.55"},
		{"1.0.9-aaaa", "older than the installed 1.0.55"}, // numbers, not text
		{"0.9.99-aaaa", "older than the installed 1.0.55"},
		{"1.0-aaaa", "not MAJOR.MINOR.PATCH"},
		{"1.0.055-aaaa", "not MAJOR.MINOR.PATCH"},
		{"1.0.55-rc-" + strings.Repeat("a", 64), `version "1.0.55-rc" is not MAJOR.MINOR.PATCH`},
		{"1.0.55-" + strings.Repeat("a", 64), ""},
		{"1.0.55-anotherbuild", ""},
		{"1.0.56-aaaa", ""},
		{"1.0.100-aaaa", ""}, // numbers, not text
		{"1.1.0-aaaa", ""},
		{"2.0.0-aaaa", ""},
	} {
		_ = os.Remove(calls)
		oldID, _, _, _, err := upgradePreflight(unitFile, tc.incoming)
		if tc.refusal == "" {
			if err != nil || oldID != id {
				t.Errorf("%s over %s: refused: %v", tc.incoming, installed, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.refusal) {
			t.Errorf("%s over %s: got %v, want a refusal with %q", tc.incoming, installed, err, tc.refusal)
		}
		if _, err := os.Stat(calls); !os.IsNotExist(err) {
			t.Errorf("%s: the refusal reached systemctl", tc.incoming)
		}
		if got, err := currentReleaseID(); err != nil || got != id {
			t.Errorf("%s: the refusal changed current to %q: %v", tc.incoming, got, err)
		}
	}
}
