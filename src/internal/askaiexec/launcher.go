package askaiexec

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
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
// the environment travels as the tmux server's own (launcherEnv). It is
// always several arguments, which tmux executes directly, never through a
// shell; /usr/bin/env gets no assignments.
func launcherCommand(opts LauncherOptions) []string {
	argv := []string{"/usr/bin/env", opts.Launcher}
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
	// environment is the server's. A server already there is not this
	// start's: it is refused, never stopped or reused.
	if live, err := connection.serverWithin(start, time.Second); err != nil {
		cancel()
		return nil, err
	} else if live {
		cancel()
		return nil, ErrSessionRunning
	}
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
	// The first session of a server this start began is $0; any other joined
	// a server that appeared meanwhile, with an environment not set here.
	if connection.id != "$0" {
		_ = connection.close()
		cancel()
		return nil, ErrSessionRunning
	}
	process := &Process{done: make(chan struct{}), cancel: cancel}
	go func() {
		connection.wait(ctx)
		process.finish(connection.closeServer())
	}()
	return process, nil
}

// ErrSessionRunning: the Ask AI tmux socket already has a live server.
var ErrSessionRunning = errors.New("an Ask AI session is already running; Reset ends it")

// serverWithin reports whether a server answers on the socket, waiting up to
// wait for one that is shutting down to go.
func (s tmuxSession) serverWithin(ctx context.Context, wait time.Duration) (bool, error) {
	until := time.Now().Add(wait)
	for {
		out, err := s.run(ctx, "list-sessions")
		// A server that is shutting down answers this until it is gone.
		leaving := err != nil && strings.Contains(string(out), "server exited unexpectedly")
		if err != nil && !leaving && !noServer(out) {
			return false, fmt.Errorf("checking the Ask AI tmux socket: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		if leaving && time.Now().After(until) {
			return false, errors.New("the Ask AI tmux server on its socket did not finish shutting down")
		}
		if err != nil && !leaving || err == nil && time.Now().After(until) {
			return err == nil, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func noServer(out []byte) bool {
	text := string(out)
	return strings.Contains(text, "no server running") || strings.Contains(text, "failed to connect to server") ||
		strings.Contains(text, "error connecting to")
}

// closeServer stops the server this start began, and waits until it is gone
// so the next start finds the socket free.
func (s tmuxSession) closeServer() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if out, err := s.run(ctx, "kill-server"); err != nil && !noServer(out) {
		return fmt.Errorf("stopping the Ask AI tmux server: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if live, err := s.serverWithin(ctx, 2*time.Second); err != nil || live {
		return fmt.Errorf("the Ask AI tmux server did not stop: %v", err)
	}
	return nil
}
