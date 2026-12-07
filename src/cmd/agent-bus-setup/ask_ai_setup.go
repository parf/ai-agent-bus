//go:build linux || darwin

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/execpath"
)

// provisionAskAIRunner first proves the login's identity on the account
// socket, then uses the same install as --runner install --user-runner.
func provisionAskAIRunner(owner, login string, socketStatus func() (askAIAccount, error), install func(*ownerClient) error) error {
	if !askai.LoginName("linux", login) || login == "root" {
		return fmt.Errorf("installer %q is not an eligible non-root Ask AI login", login)
	}
	if owner != login {
		return fmt.Errorf("Ask AI needs the installer %q and node Owner %q to be the same unqualified name", login, owner)
	}
	account, err := socketStatus()
	if err != nil {
		return fmt.Errorf("cannot verify the account socket for %s: %w", login, err)
	}
	if account.you != login {
		return fmt.Errorf("the account socket for %s answers as %q; map it to the same-named Bus User", login, account.you)
	}
	// The trusted account socket and the daemon Owner's socket share the
	// listener directory. Carry that address through without rediscovery.
	ownerSocket := api.UserSocket(filepath.Dir(account.socket), setupDaemonAccount())
	return install(newOwnerClientAt(ownerSocket))
}

type askAIAccount struct {
	you, socket string
}

func (h setupInstallHost) askAIAccountStatus(uid int) (askAIAccount, error) {
	dirs := api.SocketDirs("linux", func(string) string { return "" }, uid)
	socket, err := api.AccountSocket(dirs, h.login, uid)
	if err != nil {
		return askAIAccount{}, fmt.Errorf("check the daemon's account map for this login: %w", err)
	}
	cli, err := askai.CheckProgram(filepath.Join(installBin, "agent-bus"), uid, true, filepath.EvalSymlinks, askai.StatProgram)
	if err != nil {
		return askAIAccount{}, err
	}
	return askAIAccountStatusAt(socket, func(socket string) ([]byte, error) {
		return h.runAskAIProbe(cli, "--addr="+socket, "status")
	})
}

func askAIAccountStatusAt(socket string, statusAt func(string) ([]byte, error)) (askAIAccount, error) {
	out, err := statusAt(socket)
	if err != nil {
		return askAIAccount{}, fmt.Errorf("agent-bus status on %s: %w", socket, err)
	}
	var status struct{ You string }
	if err := json.Unmarshal(out, &status); err != nil {
		return askAIAccount{}, fmt.Errorf("invalid status on %s: %w", socket, err)
	}
	return askAIAccount{you: status.You, socket: socket}, nil
}

// runAskAIProbe uses the same clean, non-root environment as the T-74 checks.
func (h setupInstallHost) runAskAIProbe(program string, args ...string) ([]byte, error) {
	return h.runBoundedProbe(10*time.Second, program, args...)
}

// runBoundedProbe runs a read-only probe as the installing login and kills it
// after timeout, so a login file that never exits cannot hang setup.
func (h setupInstallHost) runBoundedProbe(timeout time.Duration, program string, args ...string) ([]byte, error) {
	name, argv := h.installerCommand(program, args...)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, argv...)
	cmd.Dir = h.home
	cmd.WaitDelay = 200 * time.Millisecond
	return cmd.Output()
}

func (h setupInstallHost) askAILookPath(name string) (string, error) {
	out, err := h.runAskAIProbe("/bin/sh", "-c", `command -v "$1"`, "setup", name)
	return strings.TrimSpace(string(out)), err
}

func inspectClaude(home string, uid int, look func(string) (string, error),
	resolve func(string) (string, error), stat askai.ProgramStat, head func(string) ([]byte, error)) ([]string, error) {
	found := askai.FirstProgram([]string{filepath.Join(home, ".local", "bin", "claude"), "claude"}, look)
	if found == "" {
		return nil, errors.New("install Claude Code (claude) as the installing login")
	}
	claude, err := askai.CheckProgram(found, uid, true, resolve, stat)
	if err != nil {
		return nil, fmt.Errorf("Ask AI refuses Claude Code: %w", err)
	}
	interpreter, err := askai.ScriptInterpreter(claude, uid, head, look, resolve, stat)
	if err != nil {
		return nil, fmt.Errorf("Ask AI refuses Claude Code's interpreter: %w", err)
	}
	argv := []string{claude, "auth", "status", "--json"}
	if interpreter != "" {
		argv = append([]string{interpreter}, argv...)
	}
	return argv, nil
}

const claudeManagedPolicy = "/etc/claude-code/managed-settings.json"

// checkClaudeChannel reads the managed files documented for Claude channels.
// A nonempty server policy overrides the local file, including omitted keys.
func checkClaudeChannel(local, remote string, read func(string) ([]byte, error)) error {
	for _, path := range []string{remote, local} {
		raw, err := read(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("cannot check Claude's channel policy at %s: %w", path, err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			return fmt.Errorf("cannot read Claude's managed channel policy at %s", path)
		}
		if path == remote && len(fields) == 0 {
			continue
		}
		var policy struct {
			ChannelsEnabled       bool
			AllowedChannelPlugins []struct{ Marketplace, Plugin string }
		}
		if err := json.Unmarshal(raw, &policy); err != nil {
			return fmt.Errorf("cannot read Claude's managed channel policy at %s", path)
		}
		for _, item := range policy.AllowedChannelPlugins {
			if policy.ChannelsEnabled && item.Marketplace == "agent-bus-local" && item.Plugin == "agent-bus" {
				return nil
			}
		}
		return fmt.Errorf("Claude's managed policy at %s needs channelsEnabled and the allowedChannelPlugins grant for agent-bus@agent-bus-local (docs/06-launchers.md#allowlist-warning)", path)
	}
	return errors.New("Claude's managed allowedChannelPlugins grant for agent-bus@agent-bus-local is missing (docs/06-launchers.md#allowlist-warning)")
}

// The user's cached policy is read as that user; setup does not open paths in
// a person's home with root's privileges.
func (h setupInstallHost) readClaudePolicy(path string) ([]byte, error) {
	if path == claudeManagedPolicy {
		return os.ReadFile(path)
	}
	if _, err := h.runAskAIProbe("/usr/bin/test", "-e", path); err != nil {
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	return h.runAskAIProbe("/usr/bin/head", "-c", "1048576", path)
}

func checkClaudeLogin(argv []string, run func(string, ...string) ([]byte, error)) error {
	out, err := run(argv[0], argv[1:]...)
	var status struct{ LoggedIn bool }
	if err != nil || json.Unmarshal(out, &status) != nil || !status.LoggedIn {
		return errors.New("sign in to Claude: run agent-bus cli in a terminal on the runner host and finish signing in")
	}
	return nil
}

func (h setupInstallHost) askAIPreflight(uid int) error {
	if _, err := askai.CheckProgram(h.tmuxPath, uid, true, filepath.EvalSymlinks, askai.StatProgram); err != nil {
		return fmt.Errorf("Ask AI refuses tmux: %w", err)
	}
	head := func(path string) ([]byte, error) {
		return h.runAskAIProbe("/usr/bin/head", "-c", strconv.Itoa(askai.ProgramHeadSize), path)
	}
	argv, err := inspectClaude(h.home, uid, h.askAILookPath, filepath.EvalSymlinks, askai.StatProgram, head)
	if err != nil {
		return err
	}
	if err := checkClaudeLogin(argv, h.runAskAIProbe); err != nil {
		return err
	}
	return checkClaudeChannel(claudeManagedPolicy, filepath.Join(h.home, ".claude", "remote-settings.json"), h.readClaudePolicy)
}

func askAIAdminEndpoint(addr, tlsDir string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port != "6782" || (host != "127.0.0.1" && host != "0.0.0.0") || tlsDir != "" {
		return errors.New("Ask AI needs the admin MCP to answer plain HTTP on 127.0.0.1:6782")
	}
	return nil
}

func checkAskAIChannelExecutable(programs string, uid int, resolve func(string) (string, error), stat askai.ProgramStat) error {
	runner, err := askai.CheckProgram(filepath.Join(programs, "agent-bus-runner"), uid, true, resolve, stat)
	if err != nil {
		return fmt.Errorf("Ask AI refuses this runner's installation: %w", err)
	}
	dir := filepath.Dir(runner)
	if _, _, err := stat(filepath.Join(dir, "go.mod")); err == nil {
		if _, err := askai.CheckProgram(filepath.Join(dir, "launchers", "launcher.ts"), uid, false, resolve, stat); err != nil {
			return fmt.Errorf("Ask AI refuses the launcher: %w", err)
		}
		if _, err := askai.CheckProgram("/usr/bin/bun", uid, true, resolve, stat); err != nil {
			return fmt.Errorf("the checkout's Claude channel needs /usr/bin/bun: %w", err)
		}
		return nil
	}
	for _, name := range []string{"agent-bus-ts", "agent-bus-mcp"} {
		if _, err := askai.CheckProgram(filepath.Join(dir, name), uid, true, resolve, stat); err != nil {
			return fmt.Errorf("the release's Ask AI channel needs %s beside the runner: %w", name, err)
		}
	}
	return nil
}

func reportAskAI(w io.Writer, err error) {
	if err != nil {
		fmt.Fprintf(w, "Ask AI not ready: %v\n", err)
		return
	}
	fmt.Fprintln(w, "Ask AI ready (not checked: TLS rule for remote access, managed-settings drop-ins)")
}

// sharedRunnerProgram pins every link in the release layout whose stable
// command name may be written into a unit or run as another account.
func sharedRunnerProgram(name, release string, resolve, readlink func(string) (string, error), stat askai.ProgramStat,
	dirs execpath.ProgramDirectoryPolicy) error {
	link := filepath.Join(installBin, name)
	target, err := readlink(link)
	if want := filepath.Join(installRoot, "current", name); err != nil || target != want {
		return fmt.Errorf("%s must be the installed release link to %s", link, want)
	}
	current := filepath.Join(installRoot, "current")
	if target, err := readlink(current); err != nil || target != filepath.Join("releases", release) {
		return fmt.Errorf("%s must link directly to the selected release", current)
	}
	for _, dir := range []string{installBin, installRoot} {
		if real, err := resolve(dir); err != nil || real != dir {
			return fmt.Errorf("shared runner installation requires a canonical directory at %s", dir)
		}
		if err := dirs.CheckStrict(dir, 0, -1, stat); err != nil {
			return err
		}
		if err := sharedRunnerReachable(dir, stat); err != nil {
			return err
		}
	}
	real, err := askai.CheckProgram(link, 0, true, resolve, stat)
	if err != nil {
		return err
	}
	want := filepath.Join(installRoot, "releases", release, name)
	if real != want {
		return fmt.Errorf("%s must resolve to the selected release program %s", link, want)
	}
	return sharedRunnerReachable(real, stat)
}

func sharedRunnerReachable(path string, stat askai.ProgramStat) error {
	for ; ; path = filepath.Dir(path) {
		_, mode, err := stat(path)
		if err != nil || mode.Perm()&0o001 == 0 {
			return fmt.Errorf("%s must be accessible to every runner account", path)
		}
		if path == "/" {
			return nil
		}
	}
}

func askAIExecGuidance(login string) string {
	quoted := "'" + strings.ReplaceAll(login, "'", "'\\''") + "'"
	if login == "" {
		quoted = `"$USER"`
	}
	return fmt.Sprintf("--exec skips automatic user-runner installation: the shared unit requires a root-owned release; after installing one, run sudo %s --runner install --user-runner --for %s",
		filepath.Join(installBin, "agent-bus-setup"), quoted)
}

func setupAskAIRunnerForLayout(explicitExe bool, login string, install func() error) error {
	if explicitExe {
		return errors.New(askAIExecGuidance(login))
	}
	return install()
}

func askAISetupStep(explicitExe bool, login string) string {
	if explicitExe {
		return askAIExecGuidance(login)
	}
	return "would verify the installing login's own account socket, install its user-account runner and report Ask AI readiness"
}

// setupNodeAskAI readies the installer's own runner: an install sets it up,
// an upgrade (provision false) leaves an active one and sets up a missing or
// stopped one, under the same conditions. Where the node Owner's runner could
// not be started, the reason ends with the command that starts it; setup
// never starts it from another login.
func setupNodeAskAI(owner string, host setupInstallHost, faceErr error, provision, explicitExe bool) error {
	err := setupAskAIRunnerForLayout(explicitExe, host.login, func() error {
		return setupReleaseAskAI(owner, host, faceErr, provision)
	})
	switch {
	case err == nil || explicitExe || owner == "":
	case owner == host.login:
		return fmt.Errorf("%w; to start it: %s", err, userRunnerInstallLine(owner))
	default:
		// Another admin's setup starts nothing for the Owner; it names how they do.
		return fmt.Errorf("%w; the Owner starts theirs as %s: %s", err, owner, userRunnerInstallLine(owner))
	}
	return err
}

// userRunnerInstallLine is the single command that sets up a login's runner.
func userRunnerInstallLine(login string) string {
	return fmt.Sprintf("sudo %s --runner install --user-runner --for '%s'", filepath.Join(installBin, "agent-bus-setup"), strings.ReplaceAll(login, "'", "'\\''"))
}

func setupReleaseAskAI(owner string, host setupInstallHost, faceErr error, provision bool) error {
	uid, err := strconv.Atoi(host.loginUID)
	if err != nil {
		return fmt.Errorf("invalid UID for the installing login %s", host.login)
	}
	if err := provisionAskAIRunner(owner, host.login, func() (askAIAccount, error) {
		return host.askAIAccountStatus(uid)
	}, func(bus *ownerClient) error {
		active := func() bool {
			ops := hostUserOps{bus: bus, self: filepath.Join(installBin, "agent-bus-setup")}
			u, err := namedUserRunner(ops.bus, host.login)
			return err == nil && ops.userctl(u, "is-active", "--quiet", userUnit) == nil
		}
		if keepUserRunner(provision, active) {
			return nil
		}
		release, err := currentReleaseID()
		if err != nil {
			return err
		}
		for _, name := range []string{"agent-bus-runner", "agent-bus-setup"} {
			if err := sharedRunnerProgram(name, release, filepath.EvalSymlinks, os.Readlink, askai.StatProgram,
				execpath.ProgramDirectoryPolicy{GOOS: runtime.GOOS}); err != nil {
				return fmt.Errorf("the shared user-runner installation requires a root-owned release: %w", err)
			}
		}
		if err := userRunnerVerbOn("install", host.login, false, false, bus); err != nil {
			return fmt.Errorf("install %s's user-account runner: %w", host.login, err)
		}
		fmt.Fprintf(host.stdout, "Ask AI user-account runner for %s is installed and enabled\n", host.login)
		return nil
	}); err != nil {
		return err
	}
	if faceErr != nil {
		return faceErr
	}
	if err := host.askAIPreflight(uid); err != nil {
		return err
	}
	if err := checkAskAIChannelExecutable(installBin, uid, filepath.EvalSymlinks, askai.StatProgram); err != nil {
		return err
	}
	unit, err := os.ReadFile(adminMCPUnitPath)
	if err != nil {
		return fmt.Errorf("read the admin MCP unit: %w", err)
	}
	return askAIAdminEndpoint(adminMCPSettings(unit))
}

// keepUserRunner: an upgrade (provision false) keeps an active runner as it
// is; an install, or an upgrade finding none active, sets one up.
func keepUserRunner(provision bool, active func() bool) bool {
	return !provision && active()
}
