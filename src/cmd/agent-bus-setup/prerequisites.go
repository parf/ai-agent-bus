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
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
)

const headlessLayout = "headless"
const desktopLayout = "desktop"

// loginBasePath is the PATH a login starts from before path_helper and its
// own rc files add the rest.
const loginBasePath = "/usr/bin:/bin:/usr/sbin:/sbin"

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

// A verified macOS bundle uses Homebrew as the installing login.
func setupMacPrerequisites() error {
	host, err := newSetupInstallHost(os.Geteuid(), user.Lookup, os.Getenv("PATH"))
	if err != nil {
		return err
	}
	return host.prepareMacDesktop()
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
	host.zsh, host.loginPathTimeout = "/bin/zsh", 10*time.Second
	host.loginPath = host.zshLoginPath
	return host, nil
}

// zshLoginPath asks the login's zsh, as a login and interactive shell, for its
// PATH; a marker line keeps rc-file output out of the answer. An rc file that
// never exits is killed after loginPathTimeout. zsh only adds to the PATH it
// inherits, so the probe starts from loginBasePath, never setup's widened
// search path, which would always hold the folder asked about (J218).
func (h setupInstallHost) zshLoginPath() (string, error) {
	const marker = "agent-bus-login-path="
	probe := h
	probe.path = loginBasePath
	out, err := probe.runBoundedProbe(h.loginPathTimeout, h.zsh, "-lic", `printf '\n%s%s\n' "$1" "$PATH"`, "zsh", marker)
	if err != nil {
		return "", prerequisiteCommandError("zsh PATH", out, err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if path, ok := strings.CutPrefix(line, marker); ok {
			return path, nil
		}
	}
	return "", fmt.Errorf("zsh printed no PATH")
}

type setupInstallHost struct {
	login, home, loginUID string
	elevated              bool
	path, kittyApp        string
	tmuxPath              string
	stdout, warnings      io.Writer
	exec                  func(name string, args ...string) ([]byte, error)
	// loginPath is the PATH the login's own zsh gets, rc files included.
	loginPath func() (string, error)
	// zsh and loginPathTimeout bound that probe: /bin/zsh, 10 s.
	zsh              string
	loginPathTimeout time.Duration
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

func (h setupInstallHost) linuxLayout(layout string) string {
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

	return layout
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

func (h setupInstallHost) prepareMacDesktop() error {
	fmt.Fprintf(h.stdout, "setup layout: %s\n", desktopLayout)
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
		if err := h.verifyMDHouse("mdhouse"); err != nil {
			return err
		}
		h.reportFoundMDHouse()
		return nil
	}
	command, err := h.planMDHouse("npm", true)
	if err != nil {
		return err
	}
	if err := h.packageCommand(command.tool, command.args...); err != nil {
		return err
	}
	if err := h.verifyMDHouse(command.resulting); err != nil {
		return err
	}
	fmt.Fprintf(h.stdout, "mdhouse is installed at %s\n", command.resulting)
	return nil
}

// reportFoundMDHouse says where setup found mdhouse, and warns when the login's
// own shell will not find it there: setup also searches ~/.local/bin, ~/.bun/bin
// and Homebrew, which the login's PATH may lack (J218).
func (h setupInstallHost) reportFoundMDHouse() {
	out, err := h.asInstaller("/bin/sh", "-c", `command -v "$1"`, "setup", "mdhouse")
	found := strings.TrimSpace(string(out))
	if err != nil || !filepath.IsAbs(found) {
		return
	}
	fmt.Fprintf(h.stdout, "mdhouse is at %s\n", found)
	dir := filepath.Dir(found)
	path, err := h.loginPath()
	if err != nil {
		fmt.Fprintf(h.stdout, "could not read %s's PATH (%v); if `mdhouse` isn't found, run %s\n", h.login, err, found)
		return
	}
	for _, entry := range filepath.SplitList(path) {
		if filepath.Clean(entry) == dir {
			return
		}
	}
	fmt.Fprintf(h.warnings, "warning: %s is not on %s's PATH, so `mdhouse` alone is not found; add to ~/.zshrc: export PATH=\"%s:$PATH\" (or run %s)\n", dir, h.login, dir, found)
}

type mdhouseCommand struct {
	tool, resulting string
	args            []string
}

func (h setupInstallHost) planMDHouse(npm string, haveNpm bool) (mdhouseCommand, error) {
	prefix := filepath.Join(h.home, ".local")
	var args []string
	if haveNpm {
		out, err := h.asInstaller(npm, "prefix", "--global")
		if err != nil {
			return mdhouseCommand{}, prerequisiteCommandError("npm prefix --global", out, err)
		}
		reported := strings.TrimSpace(string(out))
		if !filepath.IsAbs(reported) {
			return mdhouseCommand{}, fmt.Errorf("npm reported an invalid global prefix %q", reported)
		}
		if _, err := h.asInstaller("/bin/sh", "-c", `test -d "$1" && test -w "$1"`, "setup", reported); err == nil {
			prefix = reported
			args = []string{"install", "--global", "mdhouse"}
		}
	}
	if args == nil {
		args = []string{"install", "--global", "mdhouse", "--prefix=" + prefix}
	}
	return mdhouseCommand{tool: npm, args: args, resulting: filepath.Join(prefix, "bin", "mdhouse")}, nil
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
