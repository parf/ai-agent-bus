package askaiexec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// An Ask AI session started through the bundled launcher (T-78): the person's
// own ab-claude, ab-codex or ab-opencode in a detached tmux session, as the
// person, on their own profile, with no sandbox. The launcher serves the
// runner's bridge itself. This file builds on every OS so Linux tests run it.

// LauncherOptions names everything a launcher session runs with.
type LauncherOptions struct {
	Launcher     string   // the bundled ab-claude, ab-codex or ab-opencode
	SessionID    string   // Claude's session id, which the runner chooses; empty for Codex and OpenCode
	Env          []string // the launcher's whole environment, without the bridge and the bus address
	BusAddress   string   // the person's own account socket, found for them by the runner
	BridgeSocket string
	TmuxPath     string
	TmuxSocket   string
	TmuxSession  string
	WorkDir      string // the person's own directory, where the runtime starts
}

// The pane's command holds no value: a command line is world-readable, so
// the environment travels as the tmux server's own (launcherEnv).
func launcherCommand(opts LauncherOptions) []string {
	argv := []string{opts.Launcher}
	if opts.SessionID != "" {
		argv = append(argv, "--session-id", opts.SessionID)
	}
	return argv
}

// launcherEnv is the exec environment of the session's own tmux server, which
// its pane inherits.
func launcherEnv(opts LauncherOptions) []string {
	return append(slices.Clip(opts.Env), "AGENT_BUS_ASK_AI_BRIDGE="+opts.BridgeSocket, "AGENT_BUS_ADDR="+opts.BusAddress)
}

// checkLauncher refuses a root runner before anything starts: the session
// would hold root's whole access, not a person's.
func checkLauncher(opts LauncherOptions, euid int) error {
	if euid == 0 {
		return errors.New("Ask AI never starts a session as root")
	}
	if opts.SessionID != "" && !claudeSessionID.MatchString(opts.SessionID) {
		return errors.New("invalid Ask AI Claude session ID")
	}
	if !sessionName.MatchString(opts.TmuxSession) {
		return errors.New("invalid Ask AI tmux session name")
	}
	for _, value := range []struct{ label, path string }{
		{"launcher", opts.Launcher}, {"tmux executable", opts.TmuxPath}, {"bridge socket", opts.BridgeSocket},
		{"tmux socket", opts.TmuxSocket}, {"working directory", opts.WorkDir}, {"bus socket", opts.BusAddress},
	} {
		// tmux reads a trailing ";" in an argument as a command separator.
		if !filepath.IsAbs(value.path) || filepath.Clean(value.path) != value.path || strings.ContainsAny(value.path, "\r\n\x00=;") {
			return fmt.Errorf("Ask AI %s requires an absolute, clean path", value.label)
		}
	}
	for _, kv := range opts.Env {
		if !strings.Contains(kv, "=") || strings.ContainsAny(kv, "\x00") || strings.HasPrefix(kv, "AGENT_BUS_") {
			return fmt.Errorf("Ask AI launcher environment entry refused: %q", strings.SplitN(kv, "=", 2)[0])
		}
	}
	if err := userDirectory("tmux socket directory", filepath.Dir(opts.TmuxSocket), 0022); err != nil {
		return err
	}
	if opts.TmuxSocket == opts.BridgeSocket {
		return errors.New("Ask AI tmux and bridge sockets must differ")
	}
	if info, err := os.Lstat(opts.BridgeSocket); err != nil || info.Mode()&os.ModeSocket == 0 {
		return errors.New("Ask AI bridge path must name an existing Unix socket")
	}
	return nil
}

// LaunchLauncher starts the launcher in its tmux session; the process ends
// when the tmux session does, and Close kills it.
func LaunchLauncher(ctx context.Context, opts LauncherOptions) (*Process, error) {
	return launchLauncher(ctx, opts, os.Geteuid())
}

func launchLauncher(ctx context.Context, opts LauncherOptions, euid int) (*Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkLauncher(opts, euid); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	connection := tmuxSession{program: opts.TmuxPath, socket: opts.TmuxSocket, work: opts.WorkDir}
	start, stop := context.WithTimeout(ctx, startupWait)
	defer stop()
	// A fresh server on the session's own socket, so the launcher's
	// environment is the server's. Only that socket is ever named.
	_, _ = connection.run(start, "kill-server")
	argv := append([]string{"new-session", "-d", "-P", "-F", "#{session_id}", "-s", opts.TmuxSession, "-c", opts.WorkDir},
		launcherCommand(opts)...)
	out, err := connection.runEnv(start, launcherEnv(opts), argv...)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("starting the detached Ask AI tmux session: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	connection.id = strings.TrimSpace(string(out))
	if !tmuxID.MatchString(connection.id) {
		cancel()
		return nil, errors.New("tmux did not return a valid Ask AI session ID")
	}
	process := &Process{done: make(chan struct{}), cancel: cancel}
	go func() {
		connection.wait(ctx)
		process.finish(connection.close())
	}()
	return process, nil
}
