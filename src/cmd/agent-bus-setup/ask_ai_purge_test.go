package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/askai"
)

func installAskAIPurgeFixture(t *testing.T, home string) (state, work, claude string) {
	t.Helper()
	state = filepath.Join(home, askai.StateDirRelative)
	work = askai.WorkDir(home)
	claude = filepath.Join(home, ".claude", "projects", "saved.jsonl")
	writeBuildFixture(t, filepath.Join(state, "jobs", "saved"), []byte("Ask AI job"), 0o600)
	writeBuildFixture(t, filepath.Join(state, "jobs", "posts.json"), []byte("[]"), 0o600)
	writeBuildFixture(t, filepath.Join(work, "nested", "scratch"), []byte("Ask AI work"), 0o600)
	writeBuildFixture(t, claude, []byte("Claude record"), 0o600)
	if err := os.Symlink(filepath.Join(home, ".claude"), filepath.Join(state, "outside")); err != nil {
		t.Fatal(err)
	}
	return state, work, claude
}

func assertAskAIPurge(t *testing.T, purge bool, state, work, claude string) {
	t.Helper()
	if purge {
		for _, path := range []string{state, work} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("purge left %s: %v", path, err)
			}
		}
	} else {
		if got := readUpgradeFixtureFile(t, filepath.Join(state, "jobs", "saved")); got != "Ask AI job" {
			t.Errorf("plain uninstall changed the Ask AI job: %q", got)
		}
		if got := readUpgradeFixtureFile(t, filepath.Join(work, "nested", "scratch")); got != "Ask AI work" {
			t.Errorf("plain uninstall changed the Ask AI work: %q", got)
		}
	}
	if got := readUpgradeFixtureFile(t, claude); got != "Claude record" {
		t.Errorf("uninstall changed the Claude record: %q", got)
	}
}

type purgeUserOps struct{ fakeUserOps }

// Execute only the home-side removal. The runner manager and daemon stay fake.
func (ops *purgeUserOps) helper(u userRunner, verb string, stdin []byte, args ...string) ([]byte, error) {
	if verb != "remove" || len(args) != 1 {
		return ops.fakeUserOps.helper(u, verb, stdin, args...)
	}
	return nil, removeRunnerHomeData(u.home, args[0])
}

func TestLinuxUserRunnerUninstallPurgesOnlyItsAskAIData(t *testing.T) {
	home := canonicalRunnerHomeFixture(t)
	u := userRunner{person: "alice", home: home}
	st := userState{user: true}
	state, work, claude := installAskAIPurgeFixture(t, home)
	shared := filepath.Join(filepath.Dir(filepath.Dir(work)), "keep")
	writeBuildFixture(t, shared, []byte("shared Bus state"), 0o600)
	for _, purge := range []bool{false, true} {
		plan, err := userPlan("uninstall", u, st, "", purge, &purgeUserOps{})
		if err != nil {
			t.Fatal(err)
		}
		for _, action := range plan {
			if err := action.do(); err != nil {
				t.Fatal(err)
			}
		}
		assertAskAIPurge(t, purge, state, work, claude)
		if got := readUpgradeFixtureFile(t, shared); got != "shared Bus state" {
			t.Errorf("purge changed shared state: %q", got)
		}
	}
}

func TestAskAIPurgeRefusesASymlinkedAncestor(t *testing.T) {
	home := canonicalRunnerHomeFixture(t)
	claude := filepath.Join(home, ".claude")
	state := filepath.Join(claude, filepath.Base(askai.StateDirRelative))
	marker := filepath.Join(state, "saved")
	writeBuildFixture(t, marker, []byte("other tool's data"), 0o600)
	if err := os.Mkdir(filepath.Join(home, ".local"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(claude, filepath.Join(home, ".local", "state")); err != nil {
		t.Fatal(err)
	}
	if err := removeRunnerHomeData(home, "ask-ai"); err == nil || !strings.Contains(err.Error(), "without following links") {
		t.Fatalf("purge accepted a linked ancestor: %v", err)
	}
	if got := readUpgradeFixtureFile(t, marker); got != "other tool's data" {
		t.Fatalf("purge changed the symlink target: %q", got)
	}
}
