package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func linuxPrereqAnswer(reply string) *bufio.Reader {
	return bufio.NewReader(strings.NewReader(reply + "\n"))
}

func TestLinuxSetupBubblewrap(t *testing.T) {
	const probeArgs = "--unshare-all --unshare-user --die-with-parent --ro-bind / / --chdir / -- /usr/bin/true"
	for _, tc := range []struct {
		name, manager, installFailure, probeFailure string
		missing                                     bool
		mode                                        linuxPrereqMode
	}{
		{name: "present and working", manager: "dnf"},
		{name: "present and working with apt", manager: "apt-get"},
		{name: "missing then installed with dnf", manager: "dnf", missing: true},
		{name: "missing then installed with apt", manager: "apt-get", missing: true},
		{name: "non-TTY checkout with offline image prerequisites", manager: "apt-get", mode: linuxCheckout},
		{name: "non-TTY checkout refreshes apt before installing", manager: "apt-get", missing: true, mode: linuxCheckout},
		{name: "install fails", manager: "apt-get", missing: true, installFailure: "package unavailable"},
		{name: "present but broken", manager: "dnf", probeFailure: "creating a new namespace failed: Operation not permitted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSetupPrereqFixture(t)
			f.available("tmux", "tar", tc.manager)
			layout := headlessLayout
			if tc.mode == linuxCheckout {
				// INSTALL-linux.md's sudo --exec path already built with Bun.
				layout = ""
				f.available("bun")
			} else {
				f.available("age")
			}
			bwrap := filepath.Join(f.bin, "bwrap")
			f.script(f.bin, "bwrap", fmt.Sprintf(`printf 'bwrap %%s\n' "$*" >> %q
test "$*" = %q`, f.log, probeArgs))
			if tc.probeFailure != "" {
				f.script(f.bin, "bwrap", fmt.Sprintf("printf 'bwrap %%s\\n' \"$*\" >> %q\nprintf '%%s\\n' %q >&2\nexit 1", f.log, tc.probeFailure))
			}
			var wantLog string
			if tc.missing {
				if err := os.Rename(bwrap, filepath.Join(f.tools, "bwrap")); err != nil {
					t.Fatal(err)
				}
				wantLog = tc.manager + " -y install bubblewrap\n"
				if tc.manager == "apt-get" {
					wantLog = "apt-get update\n" + wantLog
				}
			}
			host := f.linuxPrereq()
			var calls string
			updated, installed := false, false
			host.run = func(path string, args ...string) ([]byte, error) {
				if !tc.missing || path != filepath.Join(f.bin, tc.manager) {
					t.Fatalf("unexpected package command %q %q", path, args)
				}
				calls += tc.manager + " " + strings.Join(args, " ") + "\n"
				if err := os.WriteFile(f.log, []byte(calls), 0600); err != nil {
					t.Fatal(err)
				}
				if tc.manager == "apt-get" && slices.Equal(args, []string{"update"}) && !updated && !installed {
					updated = true
					return nil, nil
				}
				if installed || !slices.Equal(args, []string{"-y", "install", "bubblewrap"}) {
					t.Fatalf("unexpected package command %q %q", path, args)
				}
				installed = true
				if tc.manager == "apt-get" && !updated {
					return []byte("E: Unable to locate package bubblewrap\n"), errors.New("exit status 100")
				}
				if tc.installFailure != "" {
					return []byte(tc.installFailure), errors.New("exit status 1")
				}
				return nil, os.Rename(filepath.Join(f.tools, "bwrap"), bwrap)
			}

			err := f.host.prepareLinux(tc.mode, layout, host, bufio.NewReader(strings.NewReader("")), false)
			if tc.mode == linuxCheckout && (!strings.Contains(f.warnings.String(), "warning: age is missing") ||
				strings.Contains(f.output.String(), "[y/N]")) {
				t.Fatalf("the non-TTY checkout should skip optional age: %q, %q", f.warnings.String(), f.output.String())
			}
			if tc.installFailure != "" {
				want := filepath.Join(f.bin, tc.manager) + " -y install bubblewrap: " + tc.installFailure
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("install refusal = %v, want %q", err, want)
				}
			} else {
				wantLog += "bwrap " + probeArgs + "\n"
				if tc.probeFailure == "" {
					if err != nil {
						t.Fatalf("working bubblewrap blocked setup: %v", err)
					}
				} else if err == nil || !strings.Contains(err.Error(), "bubblewrap cannot create a Linux sandbox as installer") || !strings.Contains(err.Error(), tc.probeFailure) {
					t.Fatalf("broken bubblewrap refusal = %v, want %q for installer", err, tc.probeFailure)
				}
			}
			if got := f.commandLog(); got != wantLog {
				t.Fatalf("package and probe calls = %q, want %q", got, wantLog)
			}
			wantInstalled := tc.missing && tc.installFailure == ""
			if got := strings.Contains(f.output.String(), "Installed Linux prerequisites: bubblewrap\n"); got != wantInstalled {
				t.Fatalf("installed summary = %v, want %v, output %q", got, wantInstalled, f.output.String())
			}
		})
	}
}

func TestLinuxPrerequisitesRequireTerminalConsent(t *testing.T) {
	for _, test := range []struct {
		name, response, reason string
		interactive            bool
	}{
		{"piped yes", "y\n", "run the steps above", false},
		{"default no", "\n", "were declined", true},
		{"empty EOF", "", "were declined", true},
		{"partial y at EOF", "y", "were declined", true},
		{"partial yes at EOF", "yes", "were declined", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newSetupPrereqFixture(t)
			f.available("tar", "age")
			f.script(f.bin, "apt-get", fmt.Sprintf("touch %q", f.log))
			input := bufio.NewReader(strings.NewReader(test.response))
			err := f.host.prepareLinux(linuxRelease, headlessLayout, f.linuxPrereq(), input, test.interactive)
			if _, err := os.Stat(f.log); !os.IsNotExist(err) {
				t.Fatalf("unapproved install reached apt-get: %v", err)
			}
			if err == nil || !strings.Contains(err.Error(), test.reason) {
				t.Fatalf("unapproved install: got %v, want %q", err, test.reason)
			}
			out := f.output.String()
			cmd := filepath.Join(f.bin, "apt-get") + " -y install tmux"
			if !strings.Contains(out, cmd) || strings.Contains(out, "[y/N]") != test.interactive {
				t.Fatalf("did not show the plan before asking or refusing: %q", out)
			}
		})
	}
}

func TestLinuxPrerequisiteTTYRejectsNonTTYCharacterDevice(t *testing.T) {
	input, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if linuxPrereqInteractive(input, input) {
		t.Fatal("a non-TTY character device was allowed to approve an install")
	}
}

func TestLinuxPrerequisiteTTYRejectsRedirectedOutput(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux PTY fixture")
	}
	tty, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("PTY unavailable: %v", err)
	}
	defer tty.Close()
	if !linuxPrereqInteractive(tty, tty) {
		t.Fatal("fixture PTY must count as a visible terminal")
	}
	log, err := os.Create(filepath.Join(t.TempDir(), "setup.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	if linuxPrereqInteractive(tty, log) {
		t.Fatal("redirected stdout hid the approval prompt")
	}
}

func TestLinuxUpgradeWarnsWhenOptionalAgeIsMissing(t *testing.T) {
	for _, test := range []struct {
		name, response string
		interactive    bool
	}{
		{"non-TTY", "y\n", false},
		{"declined", "n\n", true},
		{"partial approval", "yes", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newSetupPrereqFixture(t)
			f.available("tmux")
			f.script(f.bin, "apt-get", fmt.Sprintf("touch %q", f.log))
			input := bufio.NewReader(strings.NewReader(test.response))
			if err := f.host.prepareLinux(linuxUpgrade, "", f.linuxPrereq(), input, test.interactive); err != nil {
				t.Fatalf("missing optional age blocked upgrade: %v", err)
			}
			cmd := filepath.Join(f.bin, "apt-get") + " -y install age"
			if warning := f.warnings.String(); !strings.Contains(warning, "warning: age is missing") || !strings.Contains(warning, cmd) {
				t.Fatalf("missing age warning must name %q, got %q", cmd, warning)
			}
			if _, err := os.Stat(f.log); !os.IsNotExist(err) {
				t.Fatalf("unapproved age install reached apt-get: %v", err)
			}
			if strings.Contains(f.output.String(), "[y/N]") != test.interactive {
				t.Fatalf("wrong prompt for optional age: %q", f.output.String())
			}
		})
	}
}

func TestLinuxPrerequisitesNeverFindManagerOnPATH(t *testing.T) {
	f := newSetupPrereqFixture(t)
	f.available("age", "tar")
	f.script(f.tools, "dnf", fmt.Sprintf("touch %q", f.log))
	t.Setenv("PATH", f.tools)
	err := f.host.prepareLinux(linuxRelease, headlessLayout, f.linuxPrereq(), linuxPrereqAnswer("y"), true)
	if err == nil || !strings.Contains(err.Error(), "no trusted system dnf or apt-get") {
		t.Fatalf("PATH-injected dnf was not refused: %v", err)
	}
	if _, err := os.Stat(f.log); !os.IsNotExist(err) {
		t.Fatalf("PATH-injected dnf ran: %v", err)
	}
}

func TestLinuxPrerequisitesInstallOnceWithCleanEnv(t *testing.T) {
	f := newSetupPrereqFixture(t)
	f.available("tar")
	f.script(f.tools, "tmux", "exit 0")
	f.script(f.tools, "age", "exit 0")
	if err := os.Rename(filepath.Join(f.bin, "bwrap"), filepath.Join(f.tools, "bwrap")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_BUS_TOKEN", "fixture-secret")
	t.Setenv("APT_CONFIG", filepath.Join(f.tools, "injected-apt.conf"))
	f.script(f.bin, "apt-get", fmt.Sprintf(`
test "${AGENT_BUS_TOKEN-unset}" = unset
test "${APT_CONFIG-unset}" = unset
test "$HOME" = /root
test "$LC_ALL" = C
test "$PATH" = /usr/sbin:/usr/bin:/sbin:/bin
printf 'apt-get %%s\n' "$*" >> %q
cache=%q
case "$*" in
  update) : > "$cache"; exit 0 ;;
  '-y install bubblewrap') tool=bwrap ;;
  '-y install tmux') tool=tmux ;;
  '-y install age') tool=age ;;
  *) exit 1 ;;
esac
if [ ! -f "$cache" ]; then
  printf 'E: Unable to locate package %%s\n' "$3" >&2
  exit 100
fi
/bin/cp %q/"$tool" %q/"$tool"`, f.log, filepath.Join(f.tools, "apt-lists"), f.tools, f.bin))
	if err := f.host.prepareLinux(linuxRelease, headlessLayout, f.linuxPrereq(), linuxPrereqAnswer("yes"), true); err != nil {
		t.Fatal(err)
	}
	out := f.output.String()
	if strings.Count(out, "[y/N]") != 1 || !strings.Contains(out, "Installed Linux prerequisites: bubblewrap, tmux, age\n") {
		t.Fatalf("want one prompt and a list of the verified tools, got %q", out)
	}
	if got := f.commandLog(); got != "apt-get update\napt-get -y install bubblewrap\napt-get -y install tmux\napt-get -y install age\n" {
		t.Fatalf("apt-get calls: %q", got)
	}
}

func TestLinuxPrerequisitesRefuseToolStillMissingAfterInstall(t *testing.T) {
	f := newSetupPrereqFixture(t)
	f.available("age", "dnf")
	err := f.host.prepareLinux(linuxUpgrade, "", f.linuxPrereq(), linuxPrereqAnswer("y"), true)
	want := "dnf did not provide usable tmux at " + filepath.Join(f.bin, "tmux")
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("successful manager exit hid a missing executable: got %v, want %q", err, want)
	}
}

func TestLinuxPrerequisitesSelectBunOnlyForDesktopAndCheckout(t *testing.T) {
	for _, test := range []struct {
		name   string
		mode   linuxPrereqMode
		layout string
		want   bool
	}{
		{"headless release", linuxRelease, headlessLayout, false},
		{"desktop release", linuxRelease, desktopLayout, true},
		{"checkout", linuxCheckout, "", true},
		{"upgrade", linuxUpgrade, "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newSetupPrereqFixture(t)
			f.available("tmux", "age", "tar", "kitty", "mdhouse")
			err := f.host.prepareLinux(test.mode, test.layout, f.linuxPrereq(), nil, false)
			out := f.output.String()
			if !test.want {
				if err != nil || strings.Contains(out, "/bun") {
					t.Fatalf("unexpected Bun prerequisite: %v, output %q", err, out)
				}
				return
			}
			if err == nil || !strings.Contains(out, "bun-v1.4.5/bun-linux-x64.zip") || !strings.Contains(out, filepath.Join(f.bin, "bun")) {
				t.Fatalf("missing pinned Bun download in installation plan: %v, output %q", err, out)
			}
		})
	}
}

func TestLinuxDesktopPlansNodeAndNPMOnlyForMissingMDHouse(t *testing.T) {
	for _, test := range []struct {
		name, manager, distro, version, wantNPM string
	}{
		{"dnf on AlmaLinux 10", "dnf", "almalinux", "10", "nodejs-npm"},
		{"apt on Debian", "apt-get", "debian", "13", "npm"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newSetupPrereqFixture(t)
			f.available("tmux", "age", "tar", "kitty", test.manager)
			f.script(f.bin, "bun", "printf '1.4.5\n'")
			h := f.linuxPrereq()
			h.distro, h.major = test.distro, test.version
			err := f.host.prepareLinux(linuxRelease, desktopLayout, h, nil, false)
			out := &f.output
			plan := filepath.Join(f.bin, test.manager) + " -y install nodejs " + test.wantNPM + "\n"
			if err == nil || !strings.Contains(out.String(), plan) || !strings.Contains(out.String(), "As installer: ") {
				t.Fatalf("missing mdhouse dependency plan %q: %v, output %q", plan, err, out)
			}
			out.Reset()
			f.available("mdhouse")
			if err := f.host.prepareLinux(linuxRelease, desktopLayout, h, nil, false); err != nil {
				t.Fatalf("a working mdhouse should skip node/npm installation: %v, output %q", err, out)
			}
		})
	}
}

func TestLinuxPrerequisitesNameEPELWithoutEnablingIt(t *testing.T) {
	for _, distro := range []string{"almalinux", "rhel", "fedora"} {
		t.Run(distro, func(t *testing.T) {
			f := newSetupPrereqFixture(t)
			f.available("tmux", "tar", "dnf")
			h := f.linuxPrereq()
			h.distro = distro
			var calls [][]string
			h.run = func(path string, args ...string) ([]byte, error) {
				calls = append(calls, append([]string{path}, args...))
				return []byte("No match for argument: age\n"), errors.New("exit status 1")
			}
			err := f.host.prepareLinux(linuxRelease, headlessLayout, h, linuxPrereqAnswer("y"), true)
			want := []string{filepath.Join(f.bin, "dnf"), "-y", "install", "age"}
			if len(calls) != 1 || !slices.Equal(calls[0], want) {
				t.Fatalf("expected only the approved package install %q; ran %q", want, calls)
			}
			warning := f.warnings.String()
			if err != nil || !strings.Contains(warning, "age for runner backup and restore remains unavailable") ||
				strings.Contains(warning, "sudo dnf install epel-release") != (distro != "fedora") {
				t.Fatalf("%s gave the wrong missing-age warning: %v, %q", distro, err, warning)
			}
		})
	}
}

func TestLinuxPrerequisitesRefuseWhenAptUpdateFails(t *testing.T) {
	for _, tc := range []struct{ tool, pkg string }{
		{"bwrap", "bubblewrap"}, {"tmux", "tmux"}, {"age", "age"},
	} {
		t.Run(tc.pkg, func(t *testing.T) {
			f := newSetupPrereqFixture(t)
			f.available("tmux", "age", "apt-get")
			if err := os.Remove(filepath.Join(f.bin, tc.tool)); err != nil {
				t.Fatal(err)
			}
			host := f.linuxPrereq()
			manager := filepath.Join(f.bin, "apt-get")
			calls := 0
			host.run = func(path string, args ...string) ([]byte, error) {
				calls++
				if calls != 1 || path != manager || !slices.Equal(args, []string{"update"}) {
					t.Fatalf("only the update may run: got %q %q", path, args)
				}
				return []byte("E: Failed to fetch package lists\n"), errors.New("exit status 100")
			}
			err := f.host.prepareLinux(linuxUpgrade, "", host, linuxPrereqAnswer("y"), true)
			commands := manager + " update && " + manager + " -y install " + tc.pkg
			if err == nil || !strings.Contains(err.Error(), commands) || !strings.Contains(err.Error(), "Failed to fetch package lists") {
				t.Fatalf("apt update failure = %v, want failure and %q", err, commands)
			}
			if calls != 1 || strings.Contains(f.output.String(), "Installed Linux prerequisites:") {
				t.Fatalf("update calls = %d, setup output = %q", calls, f.output.String())
			}
		})
	}
}
