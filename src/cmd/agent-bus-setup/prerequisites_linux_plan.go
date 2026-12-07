package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/execpath"
	"golang.org/x/sys/unix"
)

type linuxPrereqMode int

const (
	linuxRelease linuxPrereqMode = iota
	linuxCheckout
	linuxUpgrade
)

type linuxPrereqHost struct {
	bin, bunLock        string
	managerDirs         []string
	uid, gid            int
	distro, major, arch string
	checkDir            func(string, int) error
	run                 func(string, ...string) ([]byte, error)
	probe               func(setupInstallHost, string, ...string) ([]byte, error)
	download            func(string) (io.ReadCloser, error)
}

func systemLinuxPrereqs() linuxPrereqHost {
	distro, major := linuxDistro()
	return linuxPrereqHost{
		bin: filepath.Dir(askai.LinuxTmuxPath), managerDirs: []string{"/usr/bin", "/usr/sbin"},
		bunLock: "/run/agent-bus-setup-bun.lock",
		distro:  distro, major: major, arch: runtime.GOARCH,
		checkDir: func(path string, uid int) error { return askai.CheckProgramDir(path, uid, askai.StatProgram) },
		run:      runLinuxPackageManager, probe: setupInstallHost.runAskAIProbe, download: downloadLinuxBun,
	}
}

func linuxDistro() (id, major string) {
	info, _ := os.ReadFile("/etc/os-release")
	for _, line := range strings.Split(string(info), "\n") {
		key, value, _ := strings.Cut(line, "=")
		value = strings.Trim(value, `"'`)
		switch key {
		case "ID":
			id = value
		case "VERSION_ID":
			major, _, _ = strings.Cut(value, ".")
		}
	}
	return id, major
}

func runLinuxPackageManager(path string, args ...string) ([]byte, error) {
	cmd := exec.Command(path, args...)
	cmd.Dir = "/"
	cmd.Env = []string{
		"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "LC_ALL=C", "TERM=dumb",
		"DEBIAN_FRONTEND=noninteractive",
	}
	return cmd.CombinedOutput()
}

// Search only the supplied system directories. Verify the chain back from
// both the command location and its resolved executable before running it.
func (h linuxPrereqHost) program(name string, dirs []string) (string, error) {
	for _, dir := range dirs {
		path, err := execpath.FindTrustedFile(name, []string{dir}, nil, h.uid)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if err := h.checkDir(dir, h.uid); err != nil {
			return "", err
		}
		if err := h.checkDir(filepath.Dir(path), h.uid); err != nil {
			return "", err
		}
		return path, nil
	}
	return "", fs.ErrNotExist
}

func (h linuxPrereqHost) manager() (path, kind string, err error) {
	for _, name := range []string{"dnf", "apt-get"} {
		path, err := h.program(name, h.managerDirs)
		if err == nil {
			return path, name, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", "", err
		}
	}
	return "", "", errors.New("no trusted system dnf or apt-get; install the missing prerequisites with your distribution's package manager")
}

// Refresh apt's package lists before the first install. Bubblewrap, required
// packages and optional age share this state for one setup run.
func (h linuxPrereqHost) updateAPT(manager, kind string, updated *bool, installArgs []string) error {
	if kind != "apt-get" || *updated {
		return nil
	}
	if out, err := h.run(manager, "update"); err != nil {
		update := displayLinuxCommand(manager, "update")
		install := displayLinuxCommand(manager, installArgs...)
		return fmt.Errorf("%w\nAfter fixing the apt error, rerun setup or run as root: %s && %s",
			prerequisiteCommandError(update, out, err), update, install)
	}
	*updated = true
	return nil
}

func (h setupInstallHost) linuxTool(host linuxPrereqHost, name string) (string, error) {
	path, err := host.program(name, []string{host.bin})
	if err == nil && name == "tmux" {
		if _, err := h.asInstaller("/bin/sh", "-c", `test -x "$1"`, "setup", path); err != nil {
			return "", fmt.Errorf("%s is not executable by %s", path, h.login)
		}
	}
	return path, err
}

func (h setupInstallHost) checkMDHouseBun(path string) error {
	out, err := h.asInstaller(path, "--version")
	if err != nil || !supportedMDHouseBun(string(out)) {
		return fmt.Errorf("desktop setup needs Bun 1.4 or newer at %s to run mdhouse; update it (src/INSTALL.md)", path)
	}
	return nil
}

func displayLinuxCommand(cmd string, args ...string) string {
	words := append([]string{cmd}, args...)
	for i, word := range words {
		if strings.ContainsAny(word, " \t\r\n'\"\\$&;|<>()!*`?[]{}") {
			words[i] = "'" + strings.ReplaceAll(word, "'", "'\\''") + "'"
		}
	}
	return strings.Join(words, " ")
}

func linuxPrereqInteractive(stdin, stdout *os.File) bool {
	for _, file := range []*os.File{stdin, stdout} {
		if _, err := unix.IoctlGetWinsize(int(file.Fd()), unix.TIOCGWINSZ); err != nil {
			return false
		}
	}
	return true
}

func (h setupInstallHost) confirmLinuxPrereqs(in *bufio.Reader, interactive bool) error {
	if !interactive {
		return errors.New("Linux prerequisites are missing; run the steps above and rerun setup at a terminal")
	}
	fmt.Fprint(h.stdout, "Install these Linux prerequisites? [y/N] ")
	line, err := in.ReadString('\n')
	if errors.Is(err, io.EOF) {
		return errors.New("Linux prerequisites were declined before a complete answer; rerun setup after installing them")
	}
	if err != nil {
		return fmt.Errorf("read prerequisite confirmation: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return nil
	default:
		return errors.New("Linux prerequisites were declined; rerun setup after installing them")
	}
}

func (h linuxPrereqHost) missingPackageHint(manager string, tools []string, output, stillMissing string) string {
	if manager == "apt-get" {
		if strings.Contains(output, "Unable to locate package") || strings.Contains(output, "Failed to fetch") ||
			strings.Contains(output, "no installation candidate") {
			return "check the configured apt repositories, then rerun setup"
		}
		return ""
	}
	switch h.distro {
	case "rhel", "almalinux", "rocky", "centos", "ol":
	default:
		return ""
	}
	for _, name := range []string{"age", "kitty"} {
		if !slices.Contains(tools, name) {
			continue
		}
		for _, line := range strings.Split(output, "\n") {
			reason, packages, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "Error: "), ":")
			if strings.Contains(reason, "No match for argument") || strings.Contains(reason, "Unable to find a match") {
				if slices.Contains(strings.Fields(strings.ReplaceAll(packages, ",", " ")), name) {
					stillMissing = name
					break
				}
			}
		}
		if stillMissing == name {
			return fmt.Sprintf("%s needs EPEL on %s; configure EPEL separately (sudo dnf install epel-release), then rerun setup", name, h.distro)
		}
	}
	return ""
}

func (h setupInstallHost) prepareLinux(mode linuxPrereqMode, layout string, host linuxPrereqHost, input *bufio.Reader, interactive bool) error {
	if mode == linuxRelease {
		layout = h.linuxLayout(layout)
		if !h.has("tar") {
			return fmt.Errorf("%s setup needs tar to unpack the release; install tar using your distribution's package manager (src/INSTALL.md)", layout)
		}
	}
	desktop := mode == linuxRelease && layout == desktopLayout
	wantMDHouse := desktop && !h.has("mdhouse")
	if desktop && h.loginUID == "0" {
		return errors.New("desktop setup needs a non-root installing login for mdhouse")
	}
	h.path = host.bin + string(os.PathListSeparator) + h.path
	tools := []string{"tmux"}
	if desktop {
		tools = append(tools, "kitty")
	}
	if wantMDHouse {
		tools = append(tools, "node", "npm")
	}

	var missing []string
	npm := filepath.Join(host.bin, "npm")
	for _, name := range tools {
		path, err := h.linuxTool(host, name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			missing = append(missing, name)
		case err != nil:
			return fmt.Errorf("check %s: %w", name, err)
		case name == "npm":
			npm = path
		}
	}
	var bun bunAsset
	bunPath := filepath.Join(host.bin, "bun")
	if desktop || mode == linuxCheckout {
		_, err := host.program("bun", []string{host.bin})
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if _, err := os.Lstat(bunPath); err == nil || !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%s already exists but is unusable; repair or move it before running setup", bunPath)
			}
			bun, err = linuxBunAsset(host.arch)
			if err != nil {
				return err
			}
		case err != nil:
			return fmt.Errorf("check bun: %w", err)
		case desktop:
			if err := h.checkMDHouseBun(bunPath); err != nil {
				return err
			}
		}
	}
	var mdhouse mdhouseCommand
	if wantMDHouse {
		var err error
		mdhouse, err = h.planMDHouse(npm, interactive && !slices.Contains(missing, "npm"))
		if err != nil {
			return err
		}
	}

	_, ageErr := h.linuxTool(host, "age")
	offerAge := errors.Is(ageErr, fs.ErrNotExist)
	if ageErr != nil && !offerAge {
		fmt.Fprintf(h.warnings, "warning: age for runner backup and restore is unusable: %v\n", ageErr)
	}

	var manager, kind string
	if len(missing) > 0 || offerAge {
		var err error
		manager, kind, err = host.manager()
		if err != nil {
			if len(missing) > 0 {
				return fmt.Errorf("%w: %s", err, strings.Join(missing, ", "))
			}
			fmt.Fprintf(h.warnings, "warning: optional age is missing; install age for runner backup and restore: %v\n", err)
			offerAge = false
		}
	}
	var pkgArgs []string
	if kind == "apt-get" {
		fmt.Fprintf(h.stdout, "Before installing Linux prerequisites, run as root: %s\n", displayLinuxCommand(manager, "update"))
	}
	if len(missing) > 0 {
		pkgArgs = []string{"-y", "install"}
		for _, name := range missing {
			switch {
			case name == "node":
				name = "nodejs"
			case name == "npm" && kind == "dnf" && (host.major == "10" || host.distro == "fedora"):
				name = "nodejs-npm"
			}
			pkgArgs = append(pkgArgs, name)
		}
		missingPaths := make([]string, 0, len(missing))
		for _, name := range missing {
			missingPaths = append(missingPaths, filepath.Join(host.bin, name))
		}
		fmt.Fprintf(h.stdout, "Missing Linux tools %s; run as root:\n", strings.Join(missingPaths, ", "))
		fmt.Fprintln(h.stdout, "  "+displayLinuxCommand(manager, pkgArgs...))
	}
	ageArgs := []string{"-y", "install", "age"}
	if offerAge {
		fmt.Fprintf(h.stdout, "Optional age for runner backup and restore; run as root: %s\n", displayLinuxCommand(manager, ageArgs...))
	}
	if bun.url != "" {
		fmt.Fprintf(h.stdout, "  Download %s, verify SHA-256 %s and install its bun as root:root 0755 at %s\n", bun.url, bun.sha, bunPath)
	}
	if wantMDHouse {
		fmt.Fprintf(h.stdout, "  As %s: %s\n", h.login, displayLinuxCommand(mdhouse.tool, mdhouse.args...))
	}
	required := len(missing) > 0 || bun.url != "" || wantMDHouse
	if required || offerAge {
		if err := h.confirmLinuxPrereqs(input, interactive); err != nil {
			if offerAge {
				fmt.Fprintf(h.warnings, "warning: age is missing; for runner backup and restore, run as root: %s\n", displayLinuxCommand(manager, ageArgs...))
				offerAge = false
			}
			if required {
				return err
			}
		}
	}

	var installed []string
	defer func() {
		if len(installed) != 0 {
			fmt.Fprintf(h.stdout, "Installed Linux prerequisites: %s\n", strings.Join(installed, ", "))
		}
	}()
	aptUpdated := false
	installedBwrap, err := h.ensureLinuxBubblewrap(host, &aptUpdated)
	if err != nil {
		return err
	}
	if installedBwrap {
		installed = append(installed, "bubblewrap")
	}
	if len(missing) != 0 {
		if err := host.updateAPT(manager, kind, &aptUpdated, pkgArgs); err != nil {
			return err
		}
		verified, err := h.installLinuxPackages(host, manager, kind, pkgArgs, missing)
		installed = append(installed, verified...)
		if err != nil {
			return err
		}
	}
	if bun.url != "" {
		if err := host.installLinuxBun(bun, bunPath); err != nil {
			return err
		}
		if _, err := host.program("bun", []string{host.bin}); err != nil {
			return fmt.Errorf("check installed Bun at %s: %w", bunPath, err)
		}
		if desktop {
			if err := h.checkMDHouseBun(bunPath); err != nil {
				return err
			}
		}
		installed = append(installed, "bun "+pinnedBunVersion)
	}
	if wantMDHouse {
		if err := h.packageCommand(mdhouse.tool, mdhouse.args...); err != nil {
			return err
		}
		if err := h.verifyMDHouse(mdhouse.resulting); err != nil {
			return err
		}
		installed = append(installed, "mdhouse at "+mdhouse.resulting)
	} else if desktop {
		if err := h.verifyMDHouse("mdhouse"); err != nil {
			return err
		}
	}
	if offerAge {
		if err := host.updateAPT(manager, kind, &aptUpdated, ageArgs); err != nil {
			return err
		}
		verified, err := h.installLinuxPackages(host, manager, kind, ageArgs, []string{"age"})
		installed = append(installed, verified...)
		if err != nil {
			fmt.Fprintf(h.warnings, "warning: age for runner backup and restore remains unavailable: %v\n", err)
		}
	}
	return nil
}

func (h setupInstallHost) ensureLinuxBubblewrap(host linuxPrereqHost, aptUpdated *bool) (bool, error) {
	path, err := host.program("bwrap", []string{host.bin})
	missing := errors.Is(err, fs.ErrNotExist)
	if missing {
		manager, kind, err := host.manager()
		if err != nil {
			return false, fmt.Errorf("bubblewrap is required at %s: %w", filepath.Join(host.bin, "bwrap"), err)
		}
		args := []string{"-y", "install", "bubblewrap"}
		if err := host.updateAPT(manager, kind, aptUpdated, args); err != nil {
			return false, err
		}
		command := displayLinuxCommand(manager, args...)
		fmt.Fprintf(h.stdout, "Installing bubblewrap: %s\n", command)
		if out, err := host.run(manager, args...); err != nil {
			return false, prerequisiteCommandError(command, out, err)
		}
		path, err = host.program("bwrap", []string{host.bin})
		if err != nil {
			return false, fmt.Errorf("%s did not provide usable bubblewrap at %s: %w", command, filepath.Join(host.bin, "bwrap"), err)
		}
	} else if err != nil {
		return false, fmt.Errorf("check bubblewrap: %w", err)
	}
	// Require an actual user namespace even when setup was started from a root
	// shell. Use the installing login when setup was invoked through sudo.
	args := []string{"--unshare-all", "--unshare-user", "--die-with-parent", "--ro-bind", "/", "/", "--chdir", "/", "--", "/usr/bin/true"}
	if out, err := host.probe(h, path, args...); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) != 0 {
			out = exit.Stderr
		}
		cause := prerequisiteCommandError(displayLinuxCommand(path, args...), out, err)
		return false, fmt.Errorf("bubblewrap cannot create a Linux sandbox as %s: %w", h.login, cause)
	}
	return missing, nil
}

func (h setupInstallHost) installLinuxPackages(host linuxPrereqHost, manager, kind string, args, tools []string) ([]string, error) {
	out, err := host.run(manager, args...)
	if err != nil {
		refusal := prerequisiteCommandError(displayLinuxCommand(manager, args...), out, err)
		if hint := host.missingPackageHint(kind, tools, string(out), ""); hint != "" {
			return nil, fmt.Errorf("%w; %s", refusal, hint)
		}
		return nil, refusal
	}

	var verified []string
	for _, name := range tools {
		if _, err := h.linuxTool(host, name); err != nil {
			refusal := fmt.Errorf("%s did not provide usable %s at %s: %w", kind, name, filepath.Join(host.bin, name), err)
			if hint := host.missingPackageHint(kind, tools, "", name); hint != "" {
				return verified, fmt.Errorf("%w; %s", refusal, hint)
			}
			return verified, refusal
		}
		verified = append(verified, name)
	}
	return verified, nil
}
