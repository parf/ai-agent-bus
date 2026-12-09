package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestDarwinUserCompanionsStartAndUninstallOnlyTheirOwnJobs(t *testing.T) {
	f := newUserDaemonFixture(t)
	if err := darwinUserSetup(f.layout, f.install, alice(t), false); err != nil {
		t.Fatal(err)
	}
	f.gui, f.loaded, f.running = true, true, true
	f.trace = nil
	if err := f.layout.startUserDaemon(f.install.service, f.install.uid, f.layout.syncSelfJobs); err != nil {
		t.Fatal(err)
	}
	want := []string{"identity", "print gui/501", "print gui/501/" + darwinSelfRunnerLabel, "print gui/501/" + darwinSelfWebLabel,
		"bootstrap gui/501 " + f.layout.selfJobPath(darwinSelfRunnerLabel), "bootstrap gui/501 " + f.layout.selfJobPath(darwinSelfWebLabel)}
	if !slices.Equal(f.trace, want) {
		t.Fatalf("start actions = %v, want %v", f.trace, want)
	}
	l := f.layout
	for _, job := range l.selfJobs() {
		data, err := os.ReadFile(l.selfJobPath(job.label))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"AGENT_BUS_TOKEN", "UserName", "GroupName", "6782", "--tls"} {
			if strings.Contains(string(data), s) {
				t.Errorf("%s plist carries %q", job.label, s)
			}
		}
		args, err := plistDaemonArgs(data)
		if err != nil || !slices.Equal(args, job.args) || !under(l.root, args[0]) {
			t.Fatalf("arguments = %v, %v", args, err)
		}
		if job.label == darwinSelfWebLabel {
			for _, want := range []string{"AGENT_BUS_WEB_ADDR</key><string>127.0.0.1:6781", filepath.Join(l.run, "bus.sock"), filepath.Dir(l.run)} {
				if !strings.Contains(string(data), want) {
					t.Errorf("Web Face plist lacks %q", want)
				}
			}
		}
	}
	other := l.selfJobPath("org.agent-bus.other")
	writeBuildFixture(t, other, []byte("other job\n"), 0o600)
	if err := l.uninstallUserDaemon(f.install.service, f.install.service.process, false); err != nil {
		t.Fatal(err)
	}
	for _, job := range l.selfJobs() {
		if f.selfLoaded[job.label] {
			t.Errorf("%s still loaded", job.label)
		}
		if _, err := os.Stat(l.selfJobPath(job.label)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s plist was not removed: %v", job.label, err)
		}
	}
	if data, err := os.ReadFile(other); err != nil || string(data) != "other job\n" {
		t.Fatalf("other job changed: %q, %v", data, err)
	}
}

func TestDarwinUserCompanionsNameAnOccupiedWebPort(t *testing.T) {
	f := newUserDaemonFixture(t)
	f.gui = true
	f.install.service.port = func(addr string) error {
		if addr == darwinSelfWebAddress {
			return syscall.EADDRINUSE
		}
		return nil
	}
	err := darwinUserSetup(f.layout, f.install, alice(t), false)
	if err == nil || !strings.Contains(err.Error(), "port 6781 is in use") || len(f.selfLoaded) != 0 || f.running {
		t.Fatalf("web collision = %v, loaded %v", err, f.selfLoaded)
	}
}

func TestDarwinUserCompanionsRestartAfterUpgradeAndRollback(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		label := "upgrade"
		if rollback {
			label = "rollback"
		}
		t.Run(label, func(t *testing.T) {
			f := newUserUpgradeFixture(t)
			l := f.layout
			if err := l.syncSelfJobs(f.install.service, false); err != nil {
				t.Fatal(err)
			}
			f.trace, f.newFails = nil, rollback
			err := upgradeDarwinBundle(l, f.next, f.ops)
			if rollback {
				if err == nil || !strings.Contains(err.Error(), "rolled back") {
					t.Fatalf("upgrade = %v, want a completed rollback", err)
				}
				f.assertUserRelease(f.old.releaseID)
			} else {
				if err != nil {
					t.Fatal(err)
				}
				f.assertUserRelease(f.next.releaseID)
			}
			for _, job := range l.selfJobs() {
				stop := slices.Index(f.trace, "bootout gui/501/"+job.label)
				stopDaemon := slices.Index(f.trace, "bootout gui/501/"+l.label)
				start := slices.Index(f.trace, "bootstrap gui/501 "+l.selfJobPath(job.label))
				startDaemon := slices.Index(f.trace, "bootstrap gui/501 "+l.plist)
				if stop < 0 || stop >= stopDaemon || start < 0 || start <= startDaemon || !f.selfLoaded[job.label] {
					t.Fatalf("wrong lifetime for %s: %q", job.label, f.trace)
				}
			}
		})
	}
}

type selfRunnerBusFixture struct {
	t               *testing.T
	person, owner   string
	registrations   int
	issued, checked int
}

// A fresh runner is registered bare (SN1).
const selfRunnerFixtureName = "#runner/alice-user"
const selfRunnerFixtureToken = "abcdef123456"

func (b *selfRunnerBusFixture) call(method, path string, body any) (int, []byte, error) {
	b.t.Helper()
	switch method + " " + path {
	case "GET /status":
		return http.StatusOK, []byte(`{"realm":"fixture","you":"` + b.person + `"}`), nil
	case "GET /ls?kind=agent":
		return http.StatusOK, []byte("[]"), nil
	case "POST /register":
		in := body.(map[string]any)
		if in["name"] != selfRunnerFixtureName || in["kind"] != "agent" || !reflect.DeepEqual(in["allow"], []string{"@owner"}) {
			b.t.Fatalf("wrong registration: %v", in)
		}
		b.registrations++
		b.owner = b.person
		return http.StatusOK, nil, nil
	case "POST /token":
		if body.(map[string]any)["name"] != selfRunnerFixtureName || b.owner != b.person {
			b.t.Fatalf("unexpected credential request: %v", body)
		}
		b.issued++
		return http.StatusOK, []byte(`{"token":"` + selfRunnerFixtureToken + `"}`), nil
	default:
		b.t.Fatalf("unexpected request: %s %s", method, path)
		return 0, nil, nil
	}
}

func (b *selfRunnerBusFixture) lookup(name string) (map[string]any, bool, error) {
	b.t.Helper()
	if name != selfRunnerFixtureName {
		b.t.Fatalf("lookup %q", name)
	}
	return map[string]any{"owner": b.owner, "kind": "agent"}, b.owner != "", nil
}

func (b *selfRunnerBusFixture) callAs(token, method, path string, _ any) (int, []byte, error) {
	b.t.Helper()
	if token != selfRunnerFixtureToken || method != "GET" || path != "/status" {
		b.t.Fatal("unexpected credential-bearing request")
	}
	b.checked++
	return http.StatusOK, []byte(`{"you":"` + selfRunnerFixtureName + `"}`), nil
}

func TestDarwinUserCompanionsProvisionOnlyTheLocalLogin(t *testing.T) {
	f := newUserDaemonFixture(t)
	l := f.layout
	bus := &selfRunnerBusFixture{t: t, person: "someone-else"}
	if _, err := l.selfRunnerToken(bus, os.Geteuid()); err == nil || !strings.Contains(err.Error(), "must answer as alice") {
		t.Fatalf("wrong account = %v", err)
	}
	bus.person, bus.owner = "alice", "bob"
	if _, err := l.selfRunnerToken(bus, os.Geteuid()); err == nil || !strings.Contains(err.Error(), "not alice's runner") {
		t.Fatalf("foreign runner = %v", err)
	}
	bus.owner = ""
	token, err := l.selfRunnerToken(bus, os.Geteuid())
	if err != nil || token != selfRunnerFixtureToken {
		t.Fatalf("provision own runner = %v", err)
	}
	path := filepath.Join(l.selfRunnerState(), "runner.env")
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("runner.env: %v, %v", info, err)
	}
	reused, err := l.selfRunnerToken(bus, os.Geteuid())
	if err != nil || reused != token || bus.registrations != 1 || bus.issued != 1 || bus.checked != 1 {
		t.Fatalf("reuse = %v; %d registrations, %d issuances, %d credential checks", err, bus.registrations, bus.issued, bus.checked)
	}
	argv, env, err := l.selfRunnerCommand(f.home, token)
	wantBundled := filepath.Join(l.root, "current", "agents")
	if err != nil || strings.Contains(strings.Join(argv, " "), token) || !slices.Contains(argv, wantBundled) ||
		!slices.Contains(env, "AGENT_BUS_TOKEN="+token) || !slices.Contains(env, "AGENT_BUS_ADDR="+filepath.Join(l.run, "bus.sock")) ||
		!slices.Contains(env, "XDG_RUNTIME_DIR="+filepath.Dir(l.run)) || !slices.Contains(env, "AGENT_BUS_USER_INSTALL=1") {
		t.Fatal("runner's credential or private socket was not confined to its environment")
	}
}
