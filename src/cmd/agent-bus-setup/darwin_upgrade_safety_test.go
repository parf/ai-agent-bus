package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type rollbackPowerCut struct{}

func runUntilRollbackPowerCut(t *testing.T, run func()) {
	t.Helper()
	defer func() {
		got := recover()
		if _, ok := got.(rollbackPowerCut); !ok {
			t.Fatalf("expected simulated rollback interruption, got %v", got)
		}
	}()
	run()
}

func TestDarwinRollbackKeepsWorkingReleaseAndHomeAtEveryBoundary(t *testing.T) {
	for _, point := range []string{"before state publication", "during state publication"} {
		t.Run(point, func(t *testing.T) {
			f := newDarwinUpgradeFixture(t)
			f.interruptAfterSwitch()
			writeBuildFixture(t, f.state(""), []byte("new-db"), 0o600)

			ops := f.ops()
			exchange := ops.exchangeState
			ops.exchangeState = func(stage, home string) error {
				if point == "during state publication" {
					if err := exchange(stage, home); err != nil {
						return err
					}
				}
				panic(rollbackPowerCut{})
			}
			runUntilRollbackPowerCut(t, func() {
				err := recoverDarwinUpgrade(f.layout, ops)
				if err != nil {
					t.Fatal(err)
				}
			})
			id, err := currentReleaseID()
			if err != nil {
				t.Fatal(err)
			}
			db, err := os.ReadFile(f.state(""))
			if err != nil {
				t.Fatalf("rollback interruption left no working daemon home: %v", err)
			}
			if id == f.old.releaseID && !bytes.Equal(db, []byte("old-db")) {
				t.Fatalf("rollback interruption selected the old release with new daemon state %q", db)
			}
			// Boot the selected release on the in-place state, then retry.
			f.serving = id
			if err := recoverDarwinUpgrade(f.layout, f.ops()); err != nil {
				t.Fatal(err)
			}
			f.assertFinished(f.old.releaseID)
			if got := readUpgradeFixtureFile(t, f.state("")); got != "old-db" {
				t.Fatalf("retry did not restore old state: %q", got)
			}
		})
	}
}

func TestDarwinUpgradeVersionProbeDropsDaemonCredentials(t *testing.T) {
	exe := "/usr/local/lib/agent-bus/releases/fixture/agent-busd"
	want := []string{"/usr/bin/sudo", "-n", "-u", "_agentbusd", "-g", "_agentbusd", "--", exe, "--version"}
	if got := darwinUpgradeVersionArgs("_agentbusd", exe); !slices.Equal(got, want) {
		t.Fatalf("version probe would run without dropping setup's privileges: %q", got)
	}
}

func TestDarwinUpgradeRefusesWritableAncestorsBeforeTheProbe(t *testing.T) {
	for _, where := range []string{"installed release", "installed binary", "existing candidate", "daemon state"} {
		t.Run(where, func(t *testing.T) {
			f := newDarwinUpgradeFixture(t)
			path := filepath.Join(installRoot, "releases", f.old.releaseID)
			switch where {
			case "installed binary":
				path = filepath.Join(path, "agent-busd")
			case "existing candidate":
				path = filepath.Join(installRoot, "releases", f.next.releaseID)
				if err := os.Rename(f.next.root, path); err != nil {
					t.Fatal(err)
				}
			case "daemon state":
				path = filepath.Dir(f.layout.home)
			}
			if err := os.Chmod(path, 0o775); err != nil {
				t.Fatal(err)
			}
			ops := f.ops()
			probe := ops.version
			called := false
			ops.version = func(exe string) (string, string, error) {
				called = true
				return probe(exe)
			}
			got := upgradeDarwinBundle(f.layout, f.next, ops)
			if got == nil || !strings.Contains(got.Error(), path) || called {
				t.Fatalf("writable ancestor %s was not refused before the executable probe: %v (probed %v)", path, got, called)
			}
		})
	}
}
