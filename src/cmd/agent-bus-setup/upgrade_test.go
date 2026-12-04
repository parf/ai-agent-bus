package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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

func TestStateBackupAndRestoreReplaceTheWholeTree(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "daemon")
	backup := filepath.Join(base, "backups", "old")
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
	if err := copyTreeAtomic(source, backup); err != nil {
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
	if err := restoreTreeAtomic(backup, source); err != nil {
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
			t.Setenv("PATH", tools)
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
			if tc.name == "linked release" {
				link(target)
			}
			if _, err := selectBundle(id); err != nil {
				t.Fatal(err)
			}

			tools := t.TempDir()
			calls := filepath.Join(tools, "calls")
			t.Setenv("PATH", tools)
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
			if err := writeUpgradeJournal(upgradeJournal{OldRelease: id, NewRelease: next, UnitSHA256: bytesSHA256(unit)}); err != nil {
				t.Fatal(err)
			}
			err = recoverUpgrade(unitFile)
			wantRecoveryError, wantSelected := tc.want, next
			if tc.want == "" {
				// The stub stops at service restart, before a real readiness probe.
				wantRecoveryError, wantSelected = "could not start "+id, id
				if got, err := os.ReadFile(calls); err != nil || string(got) != "stop agent-busd\nreset-failed agent-busd\n" {
					t.Fatalf("recovery service calls: %q, %v", got, err)
				}
			} else if _, err := os.Stat(calls); !os.IsNotExist(err) {
				t.Fatalf("recovery reached systemctl: %v", err)
			}
			if err == nil || !strings.Contains(err.Error(), wantRecoveryError) {
				t.Fatalf("recovery: got %v, want %q", err, wantRecoveryError)
			}
			if selected, err := currentReleaseID(); err != nil || selected != wantSelected {
				t.Fatalf("recovery selected %q, want %q: %v", selected, wantSelected, err)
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
	t.Setenv("PATH", tools)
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
