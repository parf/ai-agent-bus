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
	"strconv"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/askai"
)

// provisionAskAIRunner first proves the login's identity on the account
// socket, then uses the same install as --runner install --user-runner.
func provisionAskAIRunner(owner, login string, socketStatus func() (string, error), install func() error) error {
	if !askai.LoginName("linux", login) || login == "root" {
		return fmt.Errorf("installer %q is not an eligible non-root Ask AI login", login)
	}
	if owner != login {
		return fmt.Errorf("Ask AI needs the installer %q and node Owner %q to be the same unqualified name", login, owner)
	}
	you, err := socketStatus()
	if err != nil {
		return fmt.Errorf("cannot verify the account socket for %s: %w", login, err)
	}
	if you != login {
		return fmt.Errorf("the account socket for %s answers as %q; map it to the same-named Bus User", login, you)
	}
	return install()
}

func (h setupInstallHost) askAIAccountStatus(programs string, uid int) (string, error) {
	dirs := api.SocketDirs("linux", func(string) string { return "" }, uid)
	socket, err := api.AccountSocket(dirs, h.login, uid)
	if err != nil {
		return "", fmt.Errorf("check the daemon's account map for this login: %w", err)
	}
	cli, err := askai.CheckProgram(filepath.Join(programs, "agent-bus"), uid, true, filepath.EvalSymlinks, askai.StatProgram)
	if err != nil {
		return "", err
	}
	out, err := h.runAskAIProbe(cli, "--addr="+socket, "status")
	if err != nil {
		return "", fmt.Errorf("agent-bus status on %s: %w", socket, err)
	}
	var status struct{ You string }
	if err := json.Unmarshal(out, &status); err != nil {
		return "", fmt.Errorf("invalid status on %s: %w", socket, err)
	}
	return status.You, nil
}

// runAskAIProbe uses the same clean, non-root environment as the T-74 checks.
func (h setupInstallHost) runAskAIProbe(program string, args ...string) ([]byte, error) {
	name, argv := h.installerCommand(program, args...)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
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
		return errors.New("sign in to Claude: run ab-claude once in a terminal on the runner host")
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
	fmt.Fprintln(w, "Ask AI ready")
}

func setupNodeAskAI(owner string, host setupInstallHost, programs string, faceErr error, provision bool) error {
	uid, err := strconv.Atoi(host.loginUID)
	if err != nil {
		return fmt.Errorf("invalid UID for the installing login %s", host.login)
	}
	if err := provisionAskAIRunner(owner, host.login, func() (string, error) {
		return host.askAIAccountStatus(programs, uid)
	}, func() error {
		if !provision {
			ops := hostUserOps{bus: newOwnerClient(), self: filepath.Join(programs, "agent-bus-setup")}
			u, err := namedUserRunner(ops.bus, host.login)
			if err != nil {
				return err
			}
			if err := ops.userctl(u, "is-active", "--quiet", userUnit); err != nil {
				return fmt.Errorf("the user-account runner for %s is not active", host.login)
			}
			return nil
		}
		if err := userRunnerVerbFrom("install", host.login, false, false, programs); err != nil {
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
	if err := checkAskAIChannelExecutable(programs, uid, filepath.EvalSymlinks, askai.StatProgram); err != nil {
		return err
	}
	unit, err := os.ReadFile(adminMCPUnitPath)
	if err != nil {
		return fmt.Errorf("read the admin MCP unit: %w", err)
	}
	return askAIAdminEndpoint(adminMCPSettings(unit))
}
