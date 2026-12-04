package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/parf/ai-agent-bus/internal/askai"
)

const headlessLayout = "headless"
const desktopLayout = "desktop"

func setupLayoutFlag(fs *flag.FlagSet, goos string) *string {
	var layout string
	if goos == "linux" {
		fs.Func("layout", "installation layout: desktop or headless; omit to detect a graphical login", func(value string) error {
			if value != desktopLayout && value != headlessLayout {
				return fmt.Errorf("use %s or %s", desktopLayout, headlessLayout)
			}
			layout = value
			return nil
		})
	}
	return &layout
}

// setupPrerequisites is called only for a verified full bundle, before
// installing it. Package managers act as the installing login.
func setupPrerequisites(goos, layout string) error {
	host, err := newSetupInstallHost(os.Geteuid(), user.Lookup, os.Getenv("PATH"))
	if err != nil {
		return err
	}
	return host.prepare(goos, layout)
}

func newSetupInstallHost(euid int, lookup func(string) (*user.User, error), installPath string) (setupInstallHost, error) {
	account, err := lookup(installerLogin(euid))
	if err != nil {
		return setupInstallHost{}, fmt.Errorf("find the installing login: %w", err)
	}
	if !filepath.IsAbs(account.HomeDir) || account.HomeDir == "/" {
		return setupInstallHost{}, fmt.Errorf("the installing login %s has no usable home directory", account.Username)
	}
	path := append(filepath.SplitList(installPath), filepath.Join(account.HomeDir, ".local", "bin"),
		filepath.Join(account.HomeDir, ".bun", "bin"), "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin")
	var absolute []string
	for _, dir := range path {
		if filepath.IsAbs(dir) {
			absolute = append(absolute, dir)
		}
	}
	host := setupInstallHost{
		login: account.Username, home: account.HomeDir, loginUID: account.Uid,
		elevated: euid == 0, path: strings.Join(absolute, string(os.PathListSeparator)),
		kittyApp: "/Applications/kitty.app", tmuxPath: askai.LinuxTmuxPath, stdout: os.Stdout, warnings: os.Stderr,
	}
	host.exec = func(name string, args ...string) ([]byte, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir = host.home
		return cmd.CombinedOutput()
	}
	return host, nil
}

type setupInstallHost struct {
	login, home, loginUID string
	elevated              bool
	path, kittyApp        string
	tmuxPath              string
	stdout, warnings      io.Writer
	exec                  func(name string, args ...string) ([]byte, error)
}

func (h setupInstallHost) installerCommand(program string, args ...string) (string, []string) {
	const env = "/usr/bin/env"
	envArgs := []string{"-i", "HOME=" + h.home, "USER=" + h.login, "LOGNAME=" + h.login, "PATH=" + h.path,
		"/bin/sh", "-c", `exec "$@"`, "setup", program}
	envArgs = append(envArgs, args...)
	if h.elevated && h.loginUID != "0" {
		sudoArgs := []string{"-n", "-H", "-u", h.login, "--", env}
		return "/usr/bin/sudo", append(sudoArgs, envArgs...)
	}
	return env, envArgs
}

func (h setupInstallHost) asInstaller(program string, args ...string) ([]byte, error) {
	name, argv := h.installerCommand(program, args...)
	return h.exec(name, argv...)
}

func (h setupInstallHost) has(program string) bool {
	_, err := h.asInstaller("/bin/sh", "-c", `command -v "$1"`, "setup", program)
	return err == nil
}

func (h setupInstallHost) prepare(goos, layout string) error {
	if goos == "darwin" {
		fmt.Fprintf(h.stdout, "setup layout: %s\n", desktopLayout)
		return h.prepareMacDesktop()
	}
	if layout == "" {
		desktop, err := h.graphicalLogin()
		if err != nil {
			fmt.Fprintf(h.warnings, "couldn't detect a graphical login: %v; installing headless; use --layout=desktop to override\n", err)
		}
		layout = headlessLayout
		if desktop {
			layout = desktopLayout
		}
	}
	fmt.Fprintf(h.stdout, "setup layout: %s\n", layout)

	if err := h.checkLinuxTmux(); err != nil {
		return fmt.Errorf("%s setup %w", layout, err)
	}
	if !h.has("tar") {
		return fmt.Errorf("%s setup needs tar; %s", layout, h.linuxToolHint("tar"))
	}
	if layout == headlessLayout {
		return nil
	}
	if !h.has("kitty") {
		return fmt.Errorf("desktop setup needs kitty; %s", h.linuxToolHint("kitty"))
	}
	if !h.has("mdhouse") && !h.has("npm") {
		return fmt.Errorf("desktop setup needs npm to install mdhouse; %s", h.linuxToolHint("npm"))
	}
	return h.installMDHouse()
}

// checkLinuxTmux tests the same absolute path that Ask AI actually launches.
func (h setupInstallHost) checkLinuxTmux() error {
	if _, err := h.asInstaller("/bin/sh", "-c", `[ -f "$1" ] && [ -x "$1" ]`, "setup", h.tmuxPath); err != nil {
		return fmt.Errorf("needs tmux at %s; %s", h.tmuxPath, h.linuxToolHint("tmux"))
	}
	return nil
}

// logind's active X11 and Wayland sessions name the account, independently
// of the terminal or SSH session setup was started in.
func (h setupInstallHost) graphicalLogin() (bool, error) {
	out, err := h.asInstaller("loginctl", "list-sessions", "--no-legend", "--no-pager")
	if err != nil {
		return false, prerequisiteCommandError("loginctl list-sessions", out, err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[2] != h.login {
			continue
		}
		out, err := h.asInstaller("loginctl", "show-session", "--no-pager", "--property=Name", "--property=Active", "--property=Type", "--", fields[0])
		if err != nil {
			return false, prerequisiteCommandError("loginctl show-session", out, err)
		}
		properties := map[string]string{}
		for _, line := range strings.Split(string(out), "\n") {
			if name, value, ok := strings.Cut(line, "="); ok {
				properties[name] = value
			}
		}
		if properties["Name"] == h.login && properties["Active"] == "yes" &&
			(properties["Type"] == "x11" || properties["Type"] == "wayland") {
			return true, nil
		}
	}
	return false, nil
}

func (h setupInstallHost) linuxToolHint(program string) string {
	switch {
	case h.has("dnf"):
		return "run sudo dnf install " + program + " (src/INSTALL.md)"
	case h.has("apt"):
		return "run sudo apt install " + program + " (src/INSTALL.md)"
	}
	return "install " + program + " with your distribution's package manager (src/INSTALL.md)"
}

func (h setupInstallHost) prepareMacDesktop() error {
	if !h.has("brew") {
		return fmt.Errorf("macOS setup needs Homebrew; install it from https://brew.sh (src/INSTALL.md)")
	}
	if h.loginUID == "0" {
		return fmt.Errorf("desktop setup needs a non-root installing login for Homebrew and npm")
	}
	var tools []string
	for _, program := range []string{"tmux", "age"} {
		if !h.has(program) {
			tools = append(tools, program)
		}
	}
	if len(tools) != 0 {
		if err := h.packageCommand("brew", append([]string{"install"}, tools...)...); err != nil {
			return err
		}
	}
	if app, err := os.Stat(h.kittyApp); (err != nil || !app.IsDir()) && !h.has("kitty") {
		if err := h.packageCommand("brew", "install", "--cask", "kitty"); err != nil {
			return err
		}
	}
	tools = nil
	if !h.has("mdhouse") && !h.has("npm") {
		tools = append(tools, "node")
	}
	if !h.has("bun") {
		tools = append(tools, "oven-sh/bun/bun")
	}
	if len(tools) != 0 {
		if err := h.packageCommand("brew", append([]string{"install"}, tools...)...); err != nil {
			return err
		}
	}
	return h.installMDHouse()
}

func (h setupInstallHost) installMDHouse() error {
	if h.loginUID == "0" {
		return fmt.Errorf("desktop setup needs a non-root installing login for npm")
	}
	out, err := h.asInstaller("bun", "--version")
	if err != nil || !supportedMDHouseBun(string(out)) {
		return fmt.Errorf("desktop setup needs Bun 1.4 or newer to run mdhouse; install or update Bun (src/INSTALL.md)")
	}
	if h.has("mdhouse") {
		return h.verifyMDHouse("mdhouse")
	}
	out, err = h.asInstaller("npm", "prefix", "--global")
	if err != nil {
		return prerequisiteCommandError("npm prefix --global", out, err)
	}
	prefix := strings.TrimSpace(string(out))
	if !filepath.IsAbs(prefix) {
		return fmt.Errorf("npm reported an invalid global prefix %q", prefix)
	}
	args := []string{"install", "--global", "mdhouse"}
	if _, err := h.asInstaller("/bin/sh", "-c", `test -d "$1" && test -w "$1"`, "setup", prefix); err != nil {
		prefix = filepath.Join(h.home, ".local")
		args = append(args, "--prefix="+prefix)
	}
	if err := h.packageCommand("npm", args...); err != nil {
		return err
	}
	executable := filepath.Join(prefix, "bin", "mdhouse")
	if err := h.verifyMDHouse(executable); err != nil {
		return err
	}
	fmt.Fprintf(h.stdout, "mdhouse is installed at %s\n", executable)
	return nil
}

func (h setupInstallHost) verifyMDHouse(executable string) error {
	out, err := h.asInstaller(executable, "--help")
	if err != nil {
		return prerequisiteCommandError("mdhouse --help", out, err)
	}
	return nil
}

func supportedMDHouseBun(version string) bool {
	fields := strings.SplitN(strings.TrimSpace(version), ".", 3)
	if len(fields) < 3 {
		return false
	}
	major, e1 := strconv.Atoi(fields[0])
	minor, e2 := strconv.Atoi(fields[1])
	return e1 == nil && e2 == nil && (major > 1 || (major == 1 && minor >= 4))
}

func (h setupInstallHost) packageCommand(name string, args ...string) error {
	out, err := h.asInstaller(name, args...)
	if err != nil {
		return prerequisiteCommandError(strings.Join(append([]string{name}, args...), " "), out, err)
	}
	if len(out) != 0 {
		fmt.Fprint(h.stdout, string(out))
	}
	return nil
}

func prerequisiteCommandError(command string, output []byte, err error) error {
	if reason := strings.TrimSpace(string(output)); reason != "" {
		return fmt.Errorf("%s: %s: %w", command, reason, err)
	}
	return fmt.Errorf("%s: %w", command, err)
}
