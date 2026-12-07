package main

import (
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

type upgradePlistFixture struct{ path, old, next string }

func installUpgradePlist(t *testing.T, path, old, next string) upgradePlistFixture {
	t.Helper()
	if old == next {
		t.Fatalf("fixture at %s did not change the job", path)
	}
	writeBuildFixture(t, path, []byte(old), 0o600)
	return upgradePlistFixture{path, old, next}
}

func (job upgradePlistFixture) check(t *testing.T, restored bool) {
	t.Helper()
	want := job.next
	if restored {
		want = job.old
	}
	if got := readUpgradeFixtureFile(t, job.path); got != want {
		t.Fatalf("wrong plist at %s:\n got %q\nwant %q", job.path, got, want)
	}
}

func interruptMacPlistUpgrade(t *testing.T, layout darwinLayout, bundle checkedBundle, ops darwinUpgradeOps) {
	t.Helper()
	type unplug struct{}
	defer func() {
		if _, ok := recover().(unplug); !ok {
			t.Fatal("did not interrupt the new release after publishing its plists")
		}
	}()
	identity := ops.identity
	ops.identity = func(addr, version, build string, timeout time.Duration) (protocol.NodeIdentity, error) {
		if version == bundle.releaseIDVersion() {
			panic(unplug{})
		}
		return identity(addr, version, build, timeout)
	}
	if err := upgradeDarwinBundle(layout, bundle, ops); err != nil {
		t.Fatal(err)
	}
}

func TestDarwinUpgradeRegeneratesAndReloadsInstalledSystemFacesAndRunners(t *testing.T) {
	for _, mode := range []string{"upgrade", "recover", "missing-face"} {
		t.Run(mode, func(t *testing.T) {
			f := newDarwinUpgradeFixture(t)
			l, ops := f.layout, f.ops()
			paths := l.releasePaths()
			current := filepath.Join(paths.root, "current")
			previous := filepath.Join(paths.root, "releases", f.old.releaseID)
			faces := darwinFaceSet
			faces.jobs = filepath.Join(filepath.Dir(l.plist), "faces")
			faces.home = filepath.Join(filepath.Dir(l.home), "faces")
			faces.faces = slices.Clone(faces.faces)
			ops.faces = &faces
			ops.facePortHeld = func(int) (bool, error) { return false, nil }
			if err := os.MkdirAll(faces.jobs, 0o700); err != nil {
				t.Fatal(err)
			}
			var jobs []upgradePlistFixture
			loaded := make(map[string]bool)
			faceJobs := make(map[string]upgradePlistFixture)
			var absent []string
			for i := range faces.faces {
				face := &faces.faces[i]
				path := faces.plist(*face)
				if mode == "missing-face" && i == 1 {
					absent = append(absent, path)
					continue
				}
				port := face.port + 10
				bind := fmt.Sprintf("127.0.0.1:%d", port)
				face.probe = func(gotPort int) error {
					if gotPort != port || !loaded[face.label] {
						t.Fatalf("wrong health probe for %s at port %d", face.label, gotPort)
					}
					return nil
				}
				socket := filepath.Join(l.run, "bus.sock")
				old := faces.jobOn(*face, filepath.Join(previous, "agent-bus-ts"), filepath.Join(previous, "web"), socket, bind)
				next := faces.jobOn(*face, filepath.Join(current, "agent-bus-ts"), filepath.Join(current, "web"), socket, bind)
				job := installUpgradePlist(t, path, old, next)
				jobs = append(jobs, job)
				loaded[face.label] = true
				faceJobs[face.label] = job
			}
			var accounts []darwinUpgradeUser
			for _, runner := range f.jobs {
				accounts = append(accounts, darwinUpgradeUser{Login: runner.u.person, UID: runner.u.uid})
				old := runner.plist(filepath.Join(previous, "agent-bus-setup"))
				next := runner.plist(filepath.Join(paths.bin, "agent-bus-setup"))
				jobs = append(jobs, installUpgradePlist(t, runner.path(), old, next))
			}
			f.loggedOut = []darwinUpgradeUser{accounts[2]}
			uninstalled := userRunner{person: "dana", uid: 504, home: filepath.Join(filepath.Dir(paths.root), "dana")}
			f.jobs = append(f.jobs, darwinRunnerJob{u: uninstalled})
			accounts = append(accounts, darwinUpgradeUser{Login: uninstalled.person, UID: uninstalled.uid})
			absent = append(absent, (darwinRunnerJob{u: uninstalled}).path())
			ops.runnerAccounts = func() ([]darwinUpgradeUser, error) { return accounts, nil }
			ops.runnerPlist = func(_ darwinLayout, id string, runner darwinRunnerJob) (darwinPlistTarget, error) {
				if id != f.next.releaseID {
					t.Fatalf("runner IO used release %s, want staged %s", id, f.next.releaseID)
				}
				return darwinPlistTarget{
					path:  runner.path(),
					read:  func() ([]byte, error) { return readDarwinRunnerPlist(runner.u.home) },
					write: func(data []byte) error { return writeDarwinRunnerPlist(runner.u.home, data) },
				}, nil
			}
			ctl := ops.launchd
			ops.launchd = func(ctx context.Context, args ...string) error {
				label := strings.TrimPrefix(args[len(args)-1], "system/")
				if args[0] == "bootstrap" && args[len(args)-1] != l.plist {
					label = strings.TrimSuffix(filepath.Base(args[len(args)-1]), ".plist")
				}
				job, installed := faceJobs[label]
				if !installed {
					if _, face := ops.upgradeFace(label); face {
						t.Fatalf("launchd called for an absent face: %v", args)
					}
					return ctl(ctx, args...)
				}
				switch args[0] {
				case "print":
					if !loaded[label] {
						return errLaunchdAbsent
					}
				case "bootout":
					loaded[label] = false
					f.trace = append(f.trace, "face bootout "+label)
				case "bootstrap":
					if f.serving == "" {
						t.Fatal("face bootstrap preceded daemon readiness")
					}
					job.check(t, f.serving == f.old.releaseID)
					loaded[label] = true
					f.trace = append(f.trace, "face bootstrap "+label)
				default:
					t.Fatalf("unexpected launchd control %v", args)
				}
				return nil
			}
			if mode == "recover" {
				interruptMacPlistUpgrade(t, l, f.next, ops)
				for _, job := range jobs {
					job.check(t, false)
				}
				if err := recoverDarwinUpgrade(l, ops); err != nil {
					t.Fatal(err)
				}
				f.assertFinished(f.old.releaseID)
			} else {
				if err := upgradeDarwinBundle(l, f.next, ops); err != nil {
					t.Fatal(err)
				}
				f.assertFinished(f.next.releaseID)
			}
			for _, job := range jobs {
				job.check(t, mode == "recover")
			}
			for label := range faceJobs {
				boot := slices.Index(f.trace, "face bootstrap "+label)
				if !loaded[label] || boot < 1 || !slices.Contains(f.trace[:boot], "face bootout "+label) {
					t.Fatalf("face %s was not reloaded: %v", label, f.trace)
				}
			}
			for _, path := range absent {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("upgrade created %s: %v", path, err)
				}
			}
		})
	}
}

func TestDarwinUpgradeRegeneratesOnlyInstalledUserCompanions(t *testing.T) {
	for _, mode := range []string{"upgrade", "recover", "missing-web"} {
		t.Run(mode, func(t *testing.T) {
			f := newUserUpgradeFixture(t)
			l := f.layout
			daemon := readUpgradeFixtureFile(t, l.plist)
			legacy := strings.Replace(daemon, "<string>--addr</string>\n\t\t<string>"+darwinUserDefaultAddress,
				"<string>--addr="+darwinUserDefaultAddress, 1)
			jobs := []upgradePlistFixture{installUpgradePlist(t, l.plist, legacy, daemon)}
			for _, job := range l.selfJobs() {
				if mode == "missing-web" && job.label == darwinSelfWebLabel {
					continue
				}
				canonical := job.plist()
				job.args[0] = filepath.Join(l.releasePaths().root, "releases", f.old.releaseID, filepath.Base(job.args[0]))
				jobs = append(jobs, installUpgradePlist(t, l.selfJobPath(job.label), job.plist(), canonical))
				f.selfLoaded[job.label] = true
			}
			if mode == "recover" {
				interruptMacPlistUpgrade(t, l, f.next, f.ops)
				for _, job := range jobs {
					job.check(t, false)
				}
				if err := recoverDarwinUpgrade(l, f.ops); err != nil {
					t.Fatal(err)
				}
				f.assertUserRelease(f.old.releaseID)
			} else {
				if err := upgradeDarwinBundle(l, f.next, f.ops); err != nil {
					t.Fatal(err)
				}
				f.assertUserRelease(f.next.releaseID)
			}
			for _, job := range jobs {
				job.check(t, mode == "recover")
			}
			if !f.selfLoaded[darwinSelfRunnerLabel] || f.selfLoaded[darwinSelfWebLabel] != (mode != "missing-web") {
				t.Fatalf("incorrect user job reloads: %v (%v)", f.selfLoaded, f.trace)
			}
			if mode == "missing-web" {
				path := l.selfJobPath(darwinSelfWebLabel)
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("upgrade created %s: %v", path, err)
				}
			}
		})
	}
}
