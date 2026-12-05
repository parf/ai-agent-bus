package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/parf/ai-agent-bus/internal/authkeys"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

type userDaemonFixture struct {
	t                        *testing.T
	base, home               string
	layout                   darwinLayout
	install                  darwinUserOps
	output                   bytes.Buffer
	trace                    []string
	spawned, admin, adminEnv []string
	gui, loaded, running     bool
	ownerAdmin               bool
	portErr                  error
	selfLoaded               map[string]bool
}

func newUserDaemonFixture(t *testing.T) *userDaemonFixture {
	t.Helper()
	base, home := userInstallFixture(t)
	l, err := darwinUserLayout(home, 501, "alice")
	if err != nil {
		t.Fatal(err)
	}
	uid := os.Geteuid()
	f := &userDaemonFixture{t: t, base: base, home: home, layout: l, selfLoaded: make(map[string]bool)}
	f.install = darwinUserOps{
		home: home, login: "alice", uid: uid, euid: 501, bundleDir: fixtureBundle(t, "user-service"),
		service: darwinUserServiceOps{
			launchd: f.launchd,
			port: func(addr string) error {
				if addr == darwinSelfWebAddress {
					if f.selfLoaded[darwinSelfWebLabel] {
						return syscall.EADDRINUSE
					}
					return nil
				}
				return f.portErr
			},
			version: func(string) (string, string, error) { return "1.0.66", "fixture-build", nil },
			identity: func(_ context.Context, socket string) (protocol.NodeIdentity, error) {
				if socket != l.userDaemonSocket() {
					t.Fatalf("contacted unexpected socket %s", socket)
				}
				f.trace = append(f.trace, "identity")
				if !f.running {
					return protocol.NodeIdentity{}, os.ErrNotExist
				}
				return protocol.NodeIdentity{Owner: "alice@localhost", Version: "1.0.66", Build: "fixture-build"}, nil
			},
			spawn: func(got darwinLayout, args []string) error {
				if got.home != l.home || f.running {
					t.Fatalf("unexpected spawn in %s, already running %v", got.home, f.running)
				}
				f.spawned = slices.Clone(args)
				f.running = true
				return nil
			},
			admin: func(_ context.Context, argv, env []string, key []byte) error {
				f.trace = append(f.trace, "enrol")
				if !f.running || string(key) != darwinFixturePublicKey+"\n" {
					t.Fatalf("invalid enrolment: running=%v, key=%q", f.running, key)
				}
				f.admin, f.adminEnv = slices.Clone(argv), slices.Clone(env)
				f.ownerAdmin = true
				return nil
			},
			isAdmin: func(_ context.Context, socket, owner string) (bool, error) {
				if socket != l.userDaemonSocket() || owner != "alice@localhost" {
					t.Fatalf("unexpected first-user membership query for %s at %s", owner, socket)
				}
				f.trace = append(f.trace, "membership")
				return f.ownerAdmin, nil
			},
			out: &f.output,
		},
	}
	recordCommands(t) // records --init and writes only the fixture DB
	return f
}

func (f *userDaemonFixture) launchd(_ context.Context, args ...string) error {
	f.trace = append(f.trace, strings.Join(args, " "))
	domain := f.layout.launchdDomain()
	target := domain + "/" + f.layout.label
	switch {
	case slices.Equal(args, []string{"print", domain}):
		if !f.gui {
			return errLaunchdNoDomain
		}
	case slices.Equal(args, []string{"print", target}):
		if !f.loaded {
			return errLaunchdAbsent
		}
	case slices.Equal(args, []string{"bootout", target}):
		f.loaded, f.running = false, false
	case slices.Equal(args, []string{"bootstrap", domain, f.layout.plist}):
		if _, err := f.layout.readUserDaemonJob(); err != nil {
			return err
		}
		f.loaded, f.running = true, true
	case slices.Equal(args, []string{"kickstart", target}):
		f.running = true
	default:
		for _, job := range f.layout.selfJobs() {
			target := domain + "/" + job.label
			switch {
			case slices.Equal(args, []string{"print", target}):
				if !f.selfLoaded[job.label] {
					return errLaunchdAbsent
				}
				return nil
			case slices.Equal(args, []string{"bootout", target}):
				delete(f.selfLoaded, job.label)
				return nil
			case slices.Equal(args, []string{"bootstrap", domain, f.layout.selfJobPath(job.label)}):
				f.selfLoaded[job.label] = true
				return nil
			}
		}
		f.t.Fatalf("unexpected launchctl command: %v", args)
	}
	return nil
}

func (f *userDaemonFixture) addKey() {
	f.t.Helper()
	key := filepath.Join(f.home, ".ssh", "id_ed25519.pub")
	writeBuildFixture(f.t, key, []byte(darwinFixturePublicKey+"\n"), 0o600)
}

func (f *userDaemonFixture) start() error {
	return f.layout.startUserDaemon(f.install.service, f.install.uid, nil)
}

func TestDarwinUserInstallLoadsThePlistAndEnrolsWithoutSudo(t *testing.T) {
	f := newUserDaemonFixture(t)
	f.gui = true
	f.addKey()
	before := pathsOutside(t, f.base, f.home)
	if err := darwinUserSetup(f.layout, f.install, alice(t), false); err != nil {
		t.Fatal(err)
	}
	if after := pathsOutside(t, f.base, f.home); !slices.Equal(before, after) {
		t.Fatalf("paths outside the login home changed: %v -> %v", before, after)
	}
	target := "gui/501/org.agent-bus.daemon"
	want := []string{"print gui/501", "bootout " + target, "print " + target, "bootstrap gui/501 " + f.layout.plist, "identity", "enrol",
		"print gui/501", "print gui/501/" + darwinSelfRunnerLabel, "print gui/501/" + darwinSelfWebLabel,
		"bootstrap gui/501 " + f.layout.selfJobPath(darwinSelfRunnerLabel), "bootstrap gui/501 " + f.layout.selfJobPath(darwinSelfWebLabel)}
	if !slices.Equal(f.trace, want) {
		t.Fatalf("actions = %v, want %v", f.trace, want)
	}
	data, err := os.ReadFile(f.layout.plist)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"UserName", "GroupName", "--tls-dir"} {
		if strings.Contains(string(data), name) {
			t.Errorf("self-mode plist includes %s", name)
		}
	}
	exe := filepath.Join(f.layout.root, "current", "agent-busd")
	args, err := plistDaemonArgs(data)
	wantArgs := []string{exe, "--addr", darwinUserDefaultAddress, "--socket", filepath.Join(f.layout.run, "bus.sock"),
		"--db", filepath.Join(f.layout.home, "agent-bus.db"), "--log-dir", filepath.Join(f.layout.home, "logs"),
		"--owner", "alice@localhost", "--user", "alice=alice@localhost"}
	if err != nil || !slices.Equal(args, wantArgs) {
		t.Fatalf("plist arguments = %v, %v, want %v", args, err, wantArgs)
	}
	wantAdmin := []string{filepath.Join(filepath.Dir(exe), "agent-bus-admin"), "user", "add", "alice@localhost", "-", "--admin"}
	if !slices.Equal(f.admin, wantAdmin) || !slices.Contains(f.adminEnv, "AGENT_BUS_ADDR="+f.layout.userDaemonSocket()) ||
		!slices.Contains(f.adminEnv, "AGENT_BUS_HOME="+f.layout.home) {
		t.Fatalf("first-user command = %v, env %v", f.admin, f.adminEnv)
	}
	if _, err := os.Lstat(f.layout.pendingUserKey()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending key was not cleared: %v", err)
	}
}

func TestDarwinUserInstallDefersWithoutAGUIDomain(t *testing.T) {
	f := newUserDaemonFixture(t)
	f.addKey()
	if err := darwinUserSetup(f.layout, f.install, alice(t), false); err != nil {
		t.Fatal(err)
	}
	if f.running || len(f.admin) != 0 || !slices.Equal(f.trace, []string{"print gui/501", "print gui/501"}) {
		t.Fatalf("no-GUI install tried to start or enrol: %v", f.trace)
	}
	if !strings.Contains(f.output.String(), "agent-bus-setup --user-install start") {
		t.Fatalf("no-GUI install did not name start: %s", f.output.String())
	}
	for _, file := range []string{f.layout.plist, f.layout.pendingUserKey(),
		f.layout.selfJobPath(darwinSelfRunnerLabel), f.layout.selfJobPath(darwinSelfWebLabel)} {
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v, want mode 0600", file, info, err)
		}
	}
}

func TestDarwinUserStartSpawnsTheExactJobWithoutAGUIDomain(t *testing.T) {
	f := newUserDaemonFixture(t)
	f.install.addr = "[::1]:6770"
	if err := darwinUserSetup(f.layout, f.install, alice(t), false); err != nil {
		t.Fatal(err)
	}
	job, err := f.layout.readUserDaemonJob()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.start(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.spawned, job.args) {
		t.Fatalf("spawn arguments = %v, want the plist's %v", f.spawned, job.args)
	}
	f.spawned, f.trace = nil, nil
	if err := f.start(); err != nil || len(f.spawned) != 0 || !slices.Equal(f.trace, []string{"identity"}) {
		t.Fatalf("second start did more than check identity: %v, %v, %v", err, f.spawned, f.trace)
	}
}

func TestDarwinUserStartUsesLaunchdWhenTheDomainExists(t *testing.T) {
	for _, loaded := range []bool{false, true} {
		t.Run(fmt.Sprintf("loaded=%v", loaded), func(t *testing.T) {
			f := newUserDaemonFixture(t)
			if err := darwinUserSetup(f.layout, f.install, alice(t), false); err != nil {
				t.Fatal(err)
			}
			f.gui, f.loaded = true, loaded
			f.trace = nil
			if err := f.start(); err != nil {
				t.Fatal(err)
			}
			target := "gui/501/org.agent-bus.daemon"
			action := "bootstrap gui/501 " + f.layout.plist
			if loaded {
				action = "kickstart " + target
			}
			want := []string{"identity", "print gui/501", "print " + target, action, "identity"}
			if len(f.spawned) != 0 || !slices.Equal(f.trace, want) {
				t.Fatalf("start ran %v, want %v", f.trace, want)
			}
		})
	}
}

func TestDarwinUserStartHandsTheDetachedDaemonToLaunchd(t *testing.T) {
	for _, previousJob := range []bool{false, true} {
		t.Run(fmt.Sprintf("previous=%v", previousJob), func(t *testing.T) {
			f := newUserDaemonFixture(t)
			l := f.layout
			if err := darwinUserSetup(l, f.install, alice(t), false); err != nil {
				t.Fatal(err)
			}
			data := readUpgradeFixtureFile(t, l.plist)
			if !strings.Contains(data, darwinUserLaunchdThrottle) || strings.Contains(darwinInstall.launchdJob("/fixture/agent-busd", "127.0.0.1:6767", "alice", ""), "ThrottleInterval") {
				t.Fatal("the throttle must be present only in the user job")
			}
			if previousJob {
				old := strings.Replace(data, darwinUserLaunchdThrottle, "", 1)
				if err := l.writeUserDaemonFile(l.plist, []byte(old)); err != nil {
					t.Fatal(err)
				}
			}
			if err := l.writeUserDaemonFile(l.detachedRecordPath(), []byte(`{"pid":101,"start_sec":42}`)); err != nil {
				t.Fatal(err)
			}
			f.gui, f.loaded, f.running = true, true, true
			detached := true
			f.install.service.launchd = func(ctx context.Context, args ...string) error {
				err := f.launchd(ctx, args...)
				if args[0] == "bootout" {
					f.running = detached
				}
				return err
			}
			f.install.service.process = darwinUserProcessOps{
				inspect: func(int) (darwinDetachedProcess, error) {
					if !detached {
						return darwinDetachedProcess{}, os.ErrNotExist
					}
					return darwinDetachedProcess{PID: 101, Seconds: 42}, nil
				},
				term: func(pid int) error {
					f.trace = append(f.trace, fmt.Sprintf("SIGTERM %d", pid))
					detached, f.running = false, false
					return nil
				},
			}
			f.trace = nil
			if err := f.start(); err != nil {
				t.Fatal(err)
			}
			stop, start := slices.Index(f.trace, "SIGTERM 101"), slices.Index(f.trace, "bootstrap gui/501 "+l.plist)
			if stop < 0 || start <= stop || detached || !f.running || !f.loaded || len(f.spawned) != 0 {
				t.Fatalf("invalid detached handover: actions=%v, detached=%v, running=%v, loaded=%v", f.trace, detached, f.running, f.loaded)
			}
			if _, err := os.Lstat(l.detachedRecordPath()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("detached PID record survived handover: %v", err)
			}
		})
	}
}

func TestDarwinUserStartCompletesOnlyPendingEnrolmentWhenLaunchdStartedFirst(t *testing.T) {
	for _, alreadyEnrolled := range []bool{false, true} {
		t.Run(fmt.Sprintf("enrolled=%v", alreadyEnrolled), func(t *testing.T) {
			f := newUserDaemonFixture(t)
			f.addKey()
			if err := darwinUserSetup(f.layout, f.install, alice(t), false); err != nil {
				t.Fatal(err)
			}
			f.gui, f.loaded, f.running = true, true, true
			if alreadyEnrolled {
				f.ownerAdmin = true
				admin := filepath.Join(f.layout.root, "current", "agent-bus-admin")
				line, err := authkeys.Line(admin, "alice@localhost", darwinFixturePublicKey)
				if err != nil {
					t.Fatal(err)
				}
				writeBuildFixture(t, filepath.Join(f.layout.home, ".ssh", "authorized_keys"), []byte(line+"\n"), 0o600)
			}
			f.trace = nil
			if err := f.start(); err != nil {
				t.Fatal(err)
			}
			want := []string{"identity"}
			if !alreadyEnrolled {
				want = append(want, "enrol")
			} else {
				want = append(want, "membership")
			}
			if !slices.Equal(f.trace, want) || len(f.spawned) != 0 {
				t.Fatalf("start ran %v, want %v", f.trace, want)
			}
			if _, err := os.Lstat(f.layout.pendingUserKey()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("pending key was not cleared: %v", err)
			}
		})
	}
}

func TestDarwinUserStartRetriesPartialAndDifferentKeyEnrolment(t *testing.T) {
	_, encoded, _ := strings.Cut(darwinFixturePublicKey, " ")
	wire, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	wire[len(wire)-1]++
	for _, tc := range []struct {
		name, key string
		admin     bool
		want      []string
	}{
		{"same-key-needs-membership", darwinFixturePublicKey, false, []string{"identity", "membership", "enrol"}},
		{"different-key", "ssh-ed25519 " + base64.StdEncoding.EncodeToString(wire), true, []string{"identity", "enrol"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUserDaemonFixture(t)
			f.addKey()
			if err := darwinUserSetup(f.layout, f.install, alice(t), false); err != nil {
				t.Fatal(err)
			}
			admin := filepath.Join(f.layout.root, "current", "agent-bus-admin")
			line, err := authkeys.Line(admin, "alice@localhost", tc.key)
			if err != nil {
				t.Fatal(err)
			}
			writeBuildFixture(t, filepath.Join(f.layout.home, ".ssh", "authorized_keys"), []byte(line+"\n"), 0o600)
			f.gui, f.loaded, f.running, f.ownerAdmin = true, true, true, tc.admin
			f.trace = nil
			if err := f.start(); err != nil || !slices.Equal(f.trace, tc.want) || !f.ownerAdmin {
				t.Fatalf("enrolment retry: %v, actions=%v, admin=%v", err, f.trace, f.ownerAdmin)
			}
			if _, err := os.Lstat(f.layout.pendingUserKey()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("pending key was not cleared: %v", err)
			}
		})
	}
}

func TestDarwinUserStartRejectsAnEditedPendingKey(t *testing.T) {
	f := newUserDaemonFixture(t)
	f.addKey()
	if err := darwinUserSetup(f.layout, f.install, alice(t), false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.layout.pendingUserKey(), []byte("ssh-ed25519 YQ==\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.gui, f.loaded, f.running = true, true, true
	f.trace = nil
	if err := f.start(); err == nil || !strings.Contains(err.Error(), "public key") {
		t.Fatalf("start with invalid pending key = %v", err)
	}
	if !slices.Equal(f.trace, []string{"identity"}) {
		t.Fatalf("invalid key caused an action: %v", f.trace)
	}
}

func TestDarwinUserReinstallReplacesItsOwnOccupiedLaunchAgent(t *testing.T) {
	f := newUserDaemonFixture(t)
	f.gui = true
	if err := darwinUserSetup(f.layout, f.install, alice(t), false); err != nil {
		t.Fatal(err)
	}
	f.portErr, f.trace = syscall.EADDRINUSE, nil
	if err := darwinUserSetup(f.layout, f.install, alice(t), false); err != nil {
		t.Fatal(err)
	}
	target := "gui/501/org.agent-bus.daemon"
	want := []string{"identity", "print gui/501", "print " + target, "bootout " + target, "print " + target, "bootstrap gui/501 " + f.layout.plist, "identity",
		"print gui/501", "print gui/501/" + darwinSelfRunnerLabel, "print gui/501/" + darwinSelfWebLabel,
		"bootout gui/501/" + darwinSelfWebLabel, "print gui/501/" + darwinSelfWebLabel,
		"bootout gui/501/" + darwinSelfRunnerLabel, "print gui/501/" + darwinSelfRunnerLabel,
		"bootstrap gui/501 " + f.layout.selfJobPath(darwinSelfRunnerLabel), "bootstrap gui/501 " + f.layout.selfJobPath(darwinSelfWebLabel)}
	if len(f.spawned) != 0 || !slices.Equal(f.trace, want) {
		t.Fatalf("reinstall actions = %v, want %v", f.trace, want)
	}
}

func TestDarwinUserInstallRefusesOccupiedAndNonLoopbackPorts(t *testing.T) {
	f := newUserDaemonFixture(t)
	f.portErr = syscall.EADDRINUSE
	err := darwinUserSetup(f.layout, f.install, alice(t), false)
	if err == nil || err.Error() != "port 6768 is in use; choose another with --addr 127.0.0.1:<port>" {
		t.Fatalf("occupied address = %v", err)
	}
	f.install.addr = "0.0.0.0:6768"
	err = darwinUserSetup(f.layout, f.install, alice(t), false)
	if err == nil || !strings.Contains(err.Error(), "requires a loopback --addr") {
		t.Fatalf("non-loopback address = %v", err)
	}
	if len(f.trace) != 0 {
		t.Fatalf("refused address reached launchd: %v", f.trace)
	}
}
