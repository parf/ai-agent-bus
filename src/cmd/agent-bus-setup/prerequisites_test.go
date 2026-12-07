package main

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type setupPrereqFixture struct {
	t                *testing.T
	host             setupInstallHost
	bin, tools, log  string
	output, warnings bytes.Buffer
	commands         [][]string
}

func newSetupPrereqFixture(t *testing.T) *setupPrereqFixture {
	t.Helper()
	root := t.TempDir()
	f := &setupPrereqFixture{t: t, bin: filepath.Join(root, "bin"), tools: filepath.Join(root, "missing"), log: filepath.Join(root, "commands")}
	home := filepath.Join(root, "home")
	for _, dir := range []string{f.bin, f.tools, home, filepath.Join(home, ".local/bin")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("SUDO_USER", "installer")
	host, err := newSetupInstallHost(0, func(name string) (*user.User, error) {
		if name != "installer" {
			return nil, fmt.Errorf("lookup ran for %q, want SUDO_USER installer", name)
		}
		return &user.User{Username: name, Uid: "1001", HomeDir: home}, nil
	}, f.bin)
	if err != nil {
		t.Fatal(err)
	}
	host.path = f.bin
	host.tmuxPath = filepath.Join(f.bin, "tmux")
	host.kittyApp = filepath.Join(root, "kitty.app")
	host.stdout, host.warnings = &f.output, &f.warnings
	host.exec = func(name string, args ...string) ([]byte, error) {
		f.commands = append(f.commands, append([]string{name}, args...))
		if len(args) < 6 || name != "/usr/bin/sudo" ||
			!slices.Equal(args[:6], []string{"-n", "-H", "-u", "installer", "--", "/usr/bin/env"}) {
			return nil, fmt.Errorf("command did not drop to SUDO_USER installer: %s %v", name, args)
		}
		// Simulate sudo after checking its actual argv. Everything after
		// env -i runs against the fixture PATH in the fixture home.
		cmd := exec.Command(args[5], args[6:]...)
		cmd.Dir = home
		return cmd.CombinedOutput()
	}
	// The login's own PATH is the fixture's, unless a test says otherwise.
	host.loginPath = func() (string, error) { return f.bin, nil }
	f.host = host
	f.available("bwrap")
	return f
}

func (f *setupPrereqFixture) script(dir, name, body string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0755); err != nil {
		f.t.Fatal(err)
	}
}

func (f *setupPrereqFixture) available(names ...string) {
	f.t.Helper()
	for _, name := range names {
		f.script(f.bin, name, "exit 0")
	}
}

func (f *setupPrereqFixture) desktopDependencies() {
	f.t.Helper()
	f.available("tmux", "age", "tar", "kitty", "dnf", "node")
	f.script(f.bin, "bun", "printf '1.4.5\\n'")
	f.script(f.bin, "npm", fmt.Sprintf(`printf 'npm %%s\n' "$*" >> %q
case "$*" in
  'prefix --global') printf '%%s\n' "$HOME/.local" ;;
  'install --global mdhouse') /bin/cp %q "$HOME/.local/bin/mdhouse" ;;
  *) exit 1 ;;
esac`, f.log, filepath.Join(f.tools, "mdhouse")))
	f.script(f.tools, "mdhouse", fmt.Sprintf(`printf 'mdhouse %%s\n' "$*" >> %q
test "$1" = --help`, f.log))
}

func (f *setupPrereqFixture) linuxPrereq() linuxPrereqHost {
	return linuxPrereqHost{
		bin: f.bin, managerDirs: []string{f.bin}, bunLock: filepath.Join(f.bin, "bun-install.lock"),
		uid: os.Geteuid(), gid: os.Getegid(),
		distro: "test", arch: "amd64",
		checkDir: func(string, int) error { return nil },
		run:      runLinuxPackageManager,
		probe:    setupInstallHost.asInstaller,
	}
}

func (f *setupPrereqFixture) prepareLinux(layout string, interactive bool) error {
	return f.host.prepareLinux(linuxRelease, layout, f.linuxPrereq(), bufio.NewReader(strings.NewReader("y\n")), interactive)
}

func (f *setupPrereqFixture) commandLog() string {
	f.t.Helper()
	data, err := os.ReadFile(f.log)
	if err != nil && !os.IsNotExist(err) {
		f.t.Fatal(err)
	}
	return string(data)
}

func TestSetupLayoutFlagIsLinuxOnly(t *testing.T) {
	linux := flag.NewFlagSet("linux", flag.ContinueOnError)
	layout := setupLayoutFlag(linux, "linux")
	if err := linux.Parse([]string{"--layout=desktop"}); err != nil || *layout != "desktop" {
		t.Fatalf("Linux --layout did not select desktop: %q, %v", *layout, err)
	}
	bad := flag.NewFlagSet("bad", flag.ContinueOnError)
	setupLayoutFlag(bad, "linux")
	if err := bad.Parse([]string{"--layout=auto"}); err == nil {
		t.Fatal("Linux accepted an unsupported explicit layout")
	}
	darwin := flag.NewFlagSet("darwin", flag.ContinueOnError)
	setupLayoutFlag(darwin, "darwin")
	if darwin.Lookup("layout") != nil {
		t.Fatal("macOS must not offer a layout option")
	}
}

func TestLinuxSetupDetectsInstallersGraphicalLoginUnderSudo(t *testing.T) {
	f := newSetupPrereqFixture(t)
	f.desktopDependencies()
	f.script(f.bin, "loginctl", `case "$1" in
  list-sessions) printf 'x1 1000 visitor seat0 tty1\nx2 1001 installer seat0 tty2\n' ;;
  show-session)
    test "$7" = x2
    printf 'Name=installer\nActive=yes\nType=wayland\n' ;;
  *) exit 1 ;;
esac`)
	if err := f.prepareLinux("", true); err != nil {
		t.Fatal(err)
	}
	if got := f.commandLog(); got != "npm prefix --global\nnpm install --global mdhouse\nmdhouse --help\n" {
		t.Fatalf("desktop install commands under SUDO_USER installer: %q", got)
	}
	found := false
	for _, call := range f.commands {
		if slices.Contains(call, filepath.Join(f.bin, "npm")) && slices.Contains(call, "mdhouse") {
			found = len(call) > 4 && call[0] == "/usr/bin/sudo" && call[3] == "-u" && call[4] == "installer"
		}
	}
	if !found {
		t.Fatal("root setup did not dispatch npm install as SUDO_USER installer")
	}
}

func TestSetupInvokerIgnoresSudoUserWithoutRoot(t *testing.T) {
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SUDO_USER", "fixture-sudo-installer")
	if got := installerLogin(1001); got != account.Username {
		t.Fatalf("unprivileged setup picked %q from SUDO_USER, want %q", got, account.Username)
	}
}

func TestLinuxSetupHeadlessWithoutKittyOrMDHouse(t *testing.T) {
	for _, tc := range []struct {
		name, layout, sessions, wantWarning string
	}{
		{"non graphical login", "", `printf 'x2 1001 installer seat0 pts/1\n'`, ""},
		{"override", "headless", "exit 9", ""},
		{"logind unavailable", "", "printf 'no logind\n' >&2; exit 1", "couldn't detect a graphical login: loginctl list-sessions: no logind: exit status 1; installing headless; use --layout=desktop to override"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSetupPrereqFixture(t)
			f.available("tmux", "age", "tar")
			f.script(f.bin, "loginctl", "if [ \"$1\" = list-sessions ]; then "+tc.sessions+"; else printf 'Name=installer\\nActive=yes\\nType=tty\\n'; fi")
			if err := f.prepareLinux(tc.layout, false); err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(f.warnings.String()); got != tc.wantWarning {
				t.Fatalf("headless warning: %q, want %q", got, tc.wantWarning)
			}
			if got := f.commandLog(); got != "" {
				t.Fatalf("headless called desktop installers: %q", got)
			}
			if tc.layout != "" {
				for _, call := range f.commands {
					if slices.Contains(call, "loginctl") {
						t.Fatal("explicit layout override still queried logind")
					}
				}
			}
		})
	}
}

func TestLinuxSetupNamesMissingPrerequisitesBeforeInstall(t *testing.T) {
	for _, tc := range []struct{ layout, missing, hint string }{
		{"headless", "tmux", "dnf -y install tmux"},
		{"headless", "tar", "needs tar to unpack the release"},
		{"desktop", "tmux", "dnf -y install tmux"},
		{"desktop", "tar", "needs tar to unpack the release"},
		{"desktop", "kitty", "dnf -y install kitty"},
		{"desktop", "npm", "dnf -y install npm"},
		{"desktop", "bun", "bun-v1.4.5/bun-linux-x64.zip"},
	} {
		t.Run(tc.layout+"/"+tc.missing, func(t *testing.T) {
			f := newSetupPrereqFixture(t)
			f.desktopDependencies()
			if err := os.Remove(filepath.Join(f.bin, tc.missing)); err != nil {
				t.Fatal(err)
			}
			err := f.prepareLinux(tc.layout, false)
			if err == nil || !strings.Contains(err.Error()+f.output.String(), tc.hint) {
				t.Fatalf("missing %s: got %v and %q, want %q", tc.missing, err, f.output.String(), tc.hint)
			}
			if got := f.commandLog(); got != "" {
				t.Fatalf("prerequisite refusal ran npm: %q", got)
			}
		})
	}
}

func TestMacSetupRefusesWithoutHomebrew(t *testing.T) {
	f := newSetupPrereqFixture(t)
	if err := f.host.prepareMacDesktop(); err == nil || !strings.Contains(err.Error(), "install it from https://brew.sh") {
		t.Fatalf("missing Homebrew: %v", err)
	}
}

func TestMacSetupInstallsOnlyMissingPrerequisites(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing=%v", existing), func(t *testing.T) {
			f := newSetupPrereqFixture(t)
			f.desktopDependencies()
			for _, program := range []string{"tmux", "age", "kitty", "npm", "bun"} {
				path := filepath.Join(f.bin, program)
				if program == "age" {
					f.available(program)
				}
				if err := os.Rename(path, filepath.Join(f.tools, program)); err != nil {
					t.Fatal(err)
				}
				if existing && program != "kitty" {
					data, err := os.ReadFile(filepath.Join(f.tools, program))
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, data, 0755); err != nil {
						t.Fatal(err)
					}
				}
			}
			if existing {
				if err := os.Mkdir(f.host.kittyApp, 0700); err != nil {
					t.Fatal(err)
				}
			}
			f.script(f.bin, "brew", fmt.Sprintf(`printf 'brew %%s\n' "$*" >> %q
test "$1" = install
shift
if [ "$1" = --cask ]; then shift; fi
for tool do
  case "$tool" in node) tool=npm ;; oven-sh/bun/bun) tool=bun ;; esac
  /bin/cp %q/"$tool" %q/"$tool"
done`, f.log, f.tools, f.bin))
			if err := f.host.prepareMacDesktop(); err != nil {
				t.Fatal(err)
			}
			want := "npm prefix --global\nnpm install --global mdhouse\nmdhouse --help\n"
			if !existing {
				want = "brew install tmux age\nbrew install --cask kitty\nbrew install node oven-sh/bun/bun\n" + want
			}
			if got := f.commandLog(); got != want {
				t.Fatalf("macOS setup commands: %q, want %q", got, want)
			}
		})
	}
}

func TestMacSetupKeepsWorkingMDHouseWithoutNPM(t *testing.T) {
	f := newSetupPrereqFixture(t)
	f.desktopDependencies()
	f.available("brew", "age")
	data, err := os.ReadFile(filepath.Join(f.tools, "mdhouse"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.bin, "mdhouse"), data, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.bin, "npm")); err != nil {
		t.Fatal(err)
	}
	if err := f.host.prepareMacDesktop(); err != nil {
		t.Fatal(err)
	}
	if got := f.commandLog(); got != "mdhouse --help\n" {
		t.Fatalf("existing mdhouse should be kept: %q", got)
	}
}

// J218: setup searches more folders than the login's PATH, so a found mdhouse
// is named, and a warning names its folder when the login's shell lacks it.
func TestMacSetupSaysWhereItFoundMDHouse(t *testing.T) {
	for _, tc := range []struct {
		name      string
		installed bool
		onPath    bool
		unread    bool
		wantOut   string
		wantWarn  string
		wantCalls string
	}{
		{"found on PATH", true, true, false, "mdhouse is at BIN/mdhouse", "", "mdhouse --help\n"},
		{"PATH unreadable", true, false, true, "could not read installer's PATH (timed out); if `mdhouse` isn't found, run BIN/mdhouse", "", "mdhouse --help\n"},
		{"found off PATH", true, false, false, "mdhouse is at BIN/mdhouse",
			`warning: BIN is not on installer's PATH, so ` + "`mdhouse`" + ` alone is not found; add to ~/.zshrc: export PATH="BIN:$PATH" (or run BIN/mdhouse)`, "mdhouse --help\n"},
		{"missing", false, false, false, "mdhouse is installed at", "", "npm prefix --global\nnpm install --global mdhouse\nmdhouse --help\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSetupPrereqFixture(t)
			f.desktopDependencies()
			f.available("brew", "age")
			if err := os.Mkdir(f.host.kittyApp, 0700); err != nil {
				t.Fatal(err)
			}
			if tc.installed {
				data, err := os.ReadFile(filepath.Join(f.tools, "mdhouse"))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(f.bin, "mdhouse"), data, 0755); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.onPath {
				f.host.loginPath = func() (string, error) { return "/usr/bin:/bin", nil }
			}
			if tc.unread {
				f.host.loginPath = func() (string, error) { return "", errors.New("timed out") }
			}
			if err := f.host.prepareMacDesktop(); err != nil {
				t.Fatal(err)
			}
			out := strings.ReplaceAll(f.output.String(), f.bin, "BIN")
			if !strings.Contains(out, tc.wantOut) {
				t.Fatalf("output %q, want %q", out, tc.wantOut)
			}
			if got := strings.TrimSpace(strings.ReplaceAll(f.warnings.String(), f.bin, "BIN")); got != tc.wantWarn {
				t.Fatalf("warning %q, want %q", got, tc.wantWarn)
			}
			if got := f.commandLog(); got != tc.wantCalls {
				t.Fatalf("commands %q, want %q", got, tc.wantCalls)
			}
		})
	}
}

// J218: the login's zsh PATH comes from its rc files; one that never exits is
// killed after loginPathTimeout, and its noise is not taken for the PATH.
func TestZshLoginPathProbeIsBounded(t *testing.T) {
	dir := t.TempDir()
	zsh := filepath.Join(dir, "zsh")
	h := setupInstallHost{login: "installer", home: dir, loginUID: "1001", path: "/usr/bin:/bin", zsh: zsh, loginPathTimeout: 300 * time.Millisecond}
	write := func(body string) {
		if err := os.WriteFile(zsh, []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	write(`echo rc-noise; printf '\nagent-bus-login-path=/a:/b\n'`)
	if got, err := h.zshLoginPath(); err != nil || got != "/a:/b" {
		t.Fatalf("login PATH %q %v, want /a:/b", got, err)
	}
	// The probe starts from the login's base PATH, never setup's search path:
	// a folder only setup searches must not come back as the login's (J218).
	h.path = "/usr/bin:/bin:" + filepath.Join(dir, "setup-only")
	write(`printf '\nagent-bus-login-path=%s\n' "$PATH"`)
	if got, err := h.zshLoginPath(); err != nil || got != loginBasePath {
		t.Fatalf("login PATH %q %v, want the base %q without setup's search folders", got, err, loginBasePath)
	}
	if _, err := os.Stat("/bin/zsh"); err == nil {
		h.zsh = "/bin/zsh"
		got, err := h.zshLoginPath()
		if err != nil || strings.Contains(got, "setup-only") {
			t.Fatalf("real zsh login PATH %q %v holds setup's search folder", got, err)
		}
		h.zsh = zsh
	}
	write("exec /bin/sleep 30")
	start := time.Now()
	if _, err := h.zshLoginPath(); err == nil {
		t.Fatal("a probe that never exits returned a PATH")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the probe ran %v; it must stop at its timeout", took)
	}
}

func TestLinuxDesktopUsesUserPrefixForReadOnlyGlobalNPM(t *testing.T) {
	f := newSetupPrereqFixture(t)
	f.desktopDependencies()
	f.script(f.bin, "npm", fmt.Sprintf(`printf 'npm %%s\n' "$*" >> %q
case "$*" in
  'prefix --global') printf '%%s\n' "$HOME/missing-prefix" ;;
  'install --global mdhouse --prefix='"$HOME/.local") /bin/cp %q "$HOME/.local/bin/mdhouse" ;;
  *) exit 1 ;;
esac`, f.log, filepath.Join(f.tools, "mdhouse")))
	if err := f.prepareLinux(desktopLayout, true); err != nil {
		t.Fatal(err)
	}
	want := "npm prefix --global\nnpm install --global mdhouse --prefix=" + f.host.home + "/.local\nmdhouse --help\n"
	if got := f.commandLog(); got != want {
		t.Fatalf("npm commands for unavailable global prefix: %q, want %q", got, want)
	}
}

func TestMacAndLinuxDesktopRefuseOldBun(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			f := newSetupPrereqFixture(t)
			f.desktopDependencies()
			f.available("brew", "age")
			f.script(f.bin, "bun", "printf '1.3.9\\n'")
			var err error
			if goos == "linux" {
				err = f.prepareLinux(desktopLayout, true)
			} else {
				err = f.host.prepareMacDesktop()
			}
			if err == nil || !strings.Contains(err.Error(), "Bun 1.4 or newer") {
				t.Fatalf("old Bun: %v", err)
			}
			if f.commandLog() != "" {
				t.Fatal("an old Bun must be refused before installing mdhouse")
			}
		})
	}
}

func TestDownloaderNamesMissingTarBeforeDownload(t *testing.T) {
	f := newSetupPrereqFixture(t)
	f.script(f.bin, "uname", `case "$1" in -s) printf 'Linux\n';; -m) printf 'x86_64\n';; *) exit 1;; esac`)
	f.available("sort", "sha256sum", "dnf")
	f.script(f.bin, "curl", fmt.Sprintf("printf 'download\\n' >> %q; exit 1", f.log))
	cmd := exec.Command("/bin/sh", "../../../install.sh")
	cmd.Env = []string{"PATH=" + f.bin, "HOME=" + f.host.home}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !bytes.Contains(out, []byte("needs tar; run sudo dnf install tar")) {
		t.Fatalf("tar absence: %v: %s", err, out)
	}
	if f.commandLog() != "" {
		t.Fatal("installer downloaded before checking tar")
	}
}
