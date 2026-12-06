package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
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

func TestPruneReleasesKeepsAReleaseAProcessStillRuns(t *testing.T) {
	p, releases := pruneTree(t, "1.0.63-cccc")
	saved := releaseProcesses
	t.Cleanup(func() { releaseProcesses = saved })
	releaseProcesses = func(dir string) []string {
		if filepath.Base(dir) == "1.0.62-bbbb" {
			return []string{"4242"}
		}
		return nil
	}
	var warn bytes.Buffer
	if removed := p.pruneReleases("1.0.63-cccc", &warn); !slices.Equal(removed, []string{"1.0.61-aaaa"}) {
		t.Fatalf("removed %v, want only the idle release", removed)
	}
	if !strings.Contains(warn.String(), "1.0.62-bbbb: kept, still running as process 4242") {
		t.Fatalf("warning = %q", warn.String())
	}
	if _, err := os.Stat(filepath.Join(releases, "1.0.62-bbbb", "agent-busd")); err != nil {
		t.Fatalf("a running release was removed: %v", err)
	}
}

// The real scan finds a program started from a release directory.
func TestReleaseProcessesFindsAProgramRunningFromTheRelease(t *testing.T) {
	if _, err := os.Stat("/proc/self/exe"); err != nil {
		t.Skip("no /proc")
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	data, err := os.ReadFile(sleep)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "releases", "1.0.61-aaaa")
	writeBuildFixture(t, filepath.Join(dir, "sleep"), data, 0o755)
	start := func(cmd *exec.Cmd) string {
		t.Helper()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		return strconv.Itoa(cmd.Process.Pid)
	}
	// Its program is in the release; its arguments do not name it.
	byExe := exec.Command(filepath.Join(dir, "sleep"), "30")
	byExe.Args[0] = "sleep"
	exePID := start(byExe)
	// Its program is elsewhere; an argument names a path in the release.
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	byArg := exec.Command(sh, "-c", "read line", filepath.Join(dir, "web", "server.js"))
	if _, err := byArg.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	argPID := start(byArg)
	got := procReleaseProcesses(dir)
	if !slices.Contains(got, exePID) || !slices.Contains(got, argPID) {
		t.Fatalf("scan found %v, want %s and %s", got, exePID, argPID)
	}
	if got := procReleaseProcesses(dir + "-other"); slices.Contains(got, exePID) || slices.Contains(got, argPID) {
		t.Fatalf("scan matched a sibling directory: %v", got)
	}
}

// The Linux finish moves system runners, then user runners, onto the new
// release, and only then prunes.
func TestLinuxUpgradeFinishRestartsRunnersBeforeThePrune(t *testing.T) {
	var trace []string
	var out, warn bytes.Buffer
	linuxUpgradeFinish{
		restartRunners: func(io.Writer) { trace = append(trace, "system runners") },
		refreshUsers:   func() { trace = append(trace, "user runners") },
		prune: func(keep string, _ io.Writer) []string {
			trace = append(trace, "prune "+keep)
			return []string{"1.0.62-bbbb"}
		},
	}.run("1.0.63-cccc", &out, &warn)
	if want := []string{"system runners", "user runners", "prune 1.0.63-cccc"}; !slices.Equal(trace, want) {
		t.Fatalf("finish order = %v, want %v", trace, want)
	}
	if !strings.Contains(out.String(), "removed older releases: 1.0.62-bbbb") {
		t.Fatalf("output = %q", out.String())
	}
}

// systemctlStub logs every call and answers list-units with listing; a
// try-restart of failUnit exits 1.
func systemctlStub(t *testing.T, listing, failUnit string) string {
	t.Helper()
	tools := t.TempDir()
	calls := filepath.Join(tools, "calls")
	withToolDirs(t, tools)
	script := "#!/bin/sh\necho \"$*\" >> \"" + calls + "\"\n" +
		"case \"$1\" in list-units) printf '%s' '" + listing + "' ;; try-restart) [ \"$2\" = '" + failUnit + "' ] && { echo refused >&2; exit 1; } ;; esac\nexit 0\n"
	if err := os.WriteFile(filepath.Join(tools, "systemctl"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return calls
}

func TestRestartSystemRunnersTryRestartsOnlyActiveRunnerUnits(t *testing.T) {
	calls := systemctlStub(t, "agent-bus-runner.service loaded active running Runner\nagent-bus-runner@ops.service loaded active running Runner\nagent-busd.service loaded active running Daemon\n", "")
	var warn bytes.Buffer
	restartSystemRunners(&warn)
	if warn.Len() != 0 {
		t.Fatalf("warned: %s", warn.String())
	}
	got := strings.Split(strings.TrimSpace(readUpgradeFixtureFile(t, calls)), "\n")
	want := []string{
		"list-units agent-bus-runner.service agent-bus-runner@*.service --state=active --plain --no-legend",
		"try-restart agent-bus-runner.service",
		"try-restart agent-bus-runner@ops.service",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("systemctl calls = %q, want %q", got, want)
	}
}

// A runner that will not restart only warns; the release it still runs from
// is kept by the prune.
func TestFailedRunnerRestartWarnsAndThePruneKeepsItsRelease(t *testing.T) {
	systemctlStub(t, "agent-bus-runner@ops.service loaded active running Runner\n", "agent-bus-runner@ops.service")
	p, releases := pruneTree(t, "1.0.63-cccc")
	saved := releaseProcesses
	t.Cleanup(func() { releaseProcesses = saved })
	releaseProcesses = func(dir string) []string {
		if filepath.Base(dir) == "1.0.62-bbbb" {
			return []string{"4242"}
		}
		return nil
	}
	var out, warn bytes.Buffer
	linuxUpgradeFinish{restartRunners: restartSystemRunners, refreshUsers: func() {}, prune: p.pruneReleases}.run("1.0.63-cccc", &out, &warn)
	if !strings.Contains(warn.String(), "agent-bus-runner@ops.service did not restart") ||
		!strings.Contains(warn.String(), "1.0.62-bbbb: kept, still running as process 4242") {
		t.Fatalf("warnings = %q", warn.String())
	}
	if _, err := os.Stat(filepath.Join(releases, "1.0.62-bbbb")); err != nil {
		t.Fatalf("the in-use release was removed: %v", err)
	}
	if !strings.Contains(out.String(), "removed older releases: 1.0.61-aaaa") {
		t.Fatalf("output = %q", out.String())
	}
}
