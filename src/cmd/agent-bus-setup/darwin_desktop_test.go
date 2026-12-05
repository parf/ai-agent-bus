package main

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

// fakeInvoker sets sudo's view of the installer and records provisioner calls.
func fakeInvoker(t *testing.T, name, uid string, accounts map[string]string) *[]string {
	t.Helper()
	t.Setenv("SUDO_USER", name)
	t.Setenv("SUDO_UID", uid)
	savedLookup, savedProvision := darwinLookupUser, darwinProvisionRunner
	darwinLookupUser = func(n string) (*user.User, error) {
		if id, ok := accounts[n]; ok {
			return &user.User{Username: n, Uid: id, Gid: "20", HomeDir: "/Users/" + n}, nil
		}
		return nil, user.UnknownUserError(n)
	}
	var calls []string
	darwinProvisionRunner = func(verb, person string, purge, dry bool) error {
		calls = append(calls, verb+" "+person)
		return nil
	}
	t.Cleanup(func() { darwinLookupUser, darwinProvisionRunner = savedLookup, savedProvision })
	return &calls
}

// The login sudo names by name and id gets its runner through the provisioner.
func TestDarwinCleanSetupProvisionsTheSudoLoginsRunner(t *testing.T) {
	calls := fakeInvoker(t, "first.last", "502", map[string]string{"first.last": "502"})
	if err := provisionDesktopRunner(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(*calls, ";") != "install first.last" {
		t.Fatalf("calls %v", *calls)
	}
	if s := desktopRunnerStep(); !strings.Contains(s, "set up first.last's desktop runner") {
		t.Fatalf("step %q", s)
	}
}

// Root itself, or a sudo login that does not resolve to that ordinary
// account, gets no runner and a named note: never a guess.
func TestDarwinCleanSetupGuessesNoRunnerWithoutAVerifiedLogin(t *testing.T) {
	for _, c := range []struct{ name, uid, why string }{
		{"", "", "not run through sudo"},
		{"ann", "", "not run through sudo"},
		{"root", "0", "not an ordinary macOS login"},
		{"ann", "503", "not an ordinary macOS login"}, // the name is another id's
		{"ghost", "504", "could not be looked up"},
	} {
		calls := fakeInvoker(t, c.name, c.uid, map[string]string{"ann": "501", "root": "0"})
		if err := provisionDesktopRunner(); err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		if len(*calls) != 0 {
			t.Fatalf("%+v: provisioned %v", c, *calls)
		}
		if s := desktopRunnerStep(); !strings.Contains(s, "set up no desktop runner") || !strings.Contains(s, c.why) {
			t.Fatalf("%+v: step %q", c, s)
		}
	}
}

// A refused runner, such as an unmapped login, is named; a failed face does
// not stop the runner, and the runner's refusal does not hide the face's.
func TestDarwinCleanSetupNamesARefusedRunnerBesideAFailedFace(t *testing.T) {
	fakeInvoker(t, "ann", "501", map[string]string{"ann": "501"})
	darwinProvisionRunner = func(verb, person string, purge, dry bool) error {
		return errors.New("the login ann is not mapped to a bus User")
	}
	err := provisionDesktopRunner()
	if err == nil || !strings.Contains(err.Error(), "ann's desktop runner was not set up: the login ann is not mapped") {
		t.Fatalf("err = %v", err)
	}
	l, _ := fakeDarwin(t)
	err = l.darwinAfterDaemon("/nonexistent/agent-busd", false)
	if err == nil || !strings.Contains(err.Error(), "agent-bus-ts") || !strings.Contains(err.Error(), "desktop runner was not set up") {
		t.Fatalf("err = %v", err)
	}
}

// T-98: a system-wide upgrade sets up the sudo login's desktop runner only
// when its job is missing, as an install does.
func TestDarwinUpgradeSetsUpOnlyAMissingDesktopRunner(t *testing.T) {
	calls := fakeInvoker(t, "ann", "501", map[string]string{"ann": "501"})
	home := t.TempDir()
	lookup := darwinLookupUser
	darwinLookupUser = func(n string) (*user.User, error) {
		u, err := lookup(n)
		if err == nil {
			u.HomeDir = home
		}
		return u, err
	}
	if err := ensureDesktopRunner(); err != nil || strings.Join(*calls, ";") != "install ann" {
		t.Fatalf("a missing runner: %v, calls %v", err, *calls)
	}
	*calls = nil
	job := filepath.Join(home, darwinRunnerPlist)
	if err := os.MkdirAll(filepath.Dir(job), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(job, []byte("<plist/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureDesktopRunner(); err != nil || len(*calls) != 0 {
		t.Fatalf("a present runner was set up again: %v, calls %v", err, *calls)
	}
}

// T-98: the system-wide upgrade command, after a good upgrade, sets up the
// verified sudo login's missing desktop runner; it sets up none for a login
// sudo does not vouch for, nor after a failed upgrade.
func TestDarwinUpgradeCommandSetsUpOnlyTheSudoLoginsMissingRunner(t *testing.T) {
	ok := func() error { return nil }
	calls := fakeInvoker(t, "ann", "501", map[string]string{"ann": "501"})
	if err := upgradeThenDesktopRunner(ok); err != nil || strings.Join(*calls, ";") != "install ann" {
		t.Fatalf("the sudo login's missing runner: %v, calls %v", err, *calls)
	}
	calls = fakeInvoker(t, "ann", "502", map[string]string{"ann": "501", "bob": "502"})
	if err := upgradeThenDesktopRunner(ok); err != nil || len(*calls) != 0 {
		t.Fatalf("a login sudo does not vouch for got a runner: %v, calls %v", err, *calls)
	}
	calls = fakeInvoker(t, "ann", "501", map[string]string{"ann": "501"})
	failed := errors.New("upgrade failed")
	if err := upgradeThenDesktopRunner(func() error { return failed }); err != failed || len(*calls) != 0 {
		t.Fatalf("a failed upgrade: %v, calls %v", err, *calls)
	}
}
