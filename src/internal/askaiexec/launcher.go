package askaiexec

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
)

// An Ask AI session started through the bundled launcher (T-78): the person's
// own ab-claude, ab-codex or ab-opencode (never ab-agy, which has no Ask AI
// mode) in a detached tmux session, as the person, on their own profile, with
// their own access. The launcher serves the runner's bridge itself. This file builds on every OS so Linux tests run it.

// LauncherOptions names everything a launcher session runs with.
type LauncherOptions struct {
	// Command is the launcher by its canonical path and its fixed arguments,
	// executed as given: the release's agent-bus-ts or a checkout's bun.
	Command      []string
	SessionID    string   // Claude's session id, which the runner chooses; empty for Codex and OpenCode
	Env          []string // the launcher's whole environment, without the bridge and the bus address
	BusAddress   string   // the person's own account socket, found for them by the runner
	BridgeSocket string
	PostSocket   string // where the session posts in the panel; its variable offers the tool
	TmuxPath     string
	// TmuxSocket is the fixed name agent-bus cli attaches to: a link to the
	// socket of the server this start begins, one of its own each start.
	TmuxSocket  string
	TmuxSession string
	// BusName is the session's bus name, set only for a runtime that takes one
	// (askai.SessionName); the tmux session has the same name.
	BusName string
	WorkDir string // the person's own directory, where the runtime starts
	// Retire is Reset's: a live server the link records is stopped, not refused.
	Retire bool
}

// The pane's command holds no value: a command line is world-readable, so
// the environment travels as the tmux server's own (launcherEnv). It is
// always several arguments, which tmux executes directly, never through a
// shell; /usr/bin/env gets no assignments.
func launcherCommand(opts LauncherOptions) []string {
	argv := append([]string{"/usr/bin/env"}, opts.Command...)
	if opts.SessionID != "" {
		argv = append(argv, "--session-id", opts.SessionID)
	}
	return argv
}

// launcherEnv is the exec environment of the session's own tmux server, which
// its pane inherits.
func launcherEnv(opts LauncherOptions) []string {
	env := append(slices.Clip(opts.Env), "AGENT_BUS_ASK_AI_BRIDGE="+opts.BridgeSocket, "AGENT_BUS_ADDR="+opts.BusAddress)
	if opts.BusName != "" {
		env = append(env, "AGENT_BUS_NAME="+opts.BusName)
	}
	if opts.PostSocket != "" {
		env = append(env, "AGENT_BUS_ASK_AI_POSTS="+opts.PostSocket)
	}
	return env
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
	if !sessionName.MatchString(opts.TmuxSession) || opts.BusName != "" && opts.BusName != opts.TmuxSession {
		return errors.New("invalid Ask AI tmux session name")
	}
	if len(opts.Command) < 2 {
		return errors.New("Ask AI requires the launcher command with its arguments")
	}
	for _, arg := range opts.Command[1:] {
		if arg == "" || strings.ContainsAny(arg, "\r\n\x00;") {
			return fmt.Errorf("Ask AI launcher argument refused: %q", arg)
		}
	}
	for _, value := range []struct{ label, path string }{
		{"launcher", opts.Command[0]}, {"tmux executable", opts.TmuxPath}, {"bridge socket", opts.BridgeSocket},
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
	if err := userDirectory("tmux socket directory", filepath.Dir(opts.TmuxSocket), 0077); err != nil {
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
	start, stop := context.WithTimeout(ctx, startupWait)
	defer stop()
	// The server the link records may still be live: it is not this start's,
	// so it is refused, unless Reset retires it. A dead one's socket goes.
	dir := filepath.Dir(opts.TmuxSocket)
	previous, err := askai.RecordedSocket(opts.TmuxSocket)
	if err != nil {
		return nil, err
	}
	if previous != "" {
		old := tmuxSession{program: opts.TmuxPath, socket: previous, work: opts.WorkDir}
		live, err := old.serverWithin(start, time.Second)
		if err != nil {
			return nil, err
		}
		if live && !opts.Retire {
			return nil, ErrSessionRunning
		}
		if live {
			if err := old.closeServer(); err != nil {
				return nil, err
			}
		}
		if previous != opts.TmuxSocket {
			_ = os.Remove(previous)
		}
	}
	// A server of its own on a socket of its own, so the launcher's
	// environment is that server's and no other server shares it.
	var name [4]byte
	rand.Read(name[:])
	own := filepath.Join(dir, fmt.Sprintf("tmux-%x.sock", name))
	ctx, cancel := context.WithCancel(ctx)
	connection := tmuxSession{program: opts.TmuxPath, socket: own, work: opts.WorkDir}
	// A launcher that exits leaves its pane, and what it last said, to be
	// seen: remain-on-exit is set in the same command list, before tmux
	// can reap the launcher.
	argv := append([]string{"set-option", "-g", "remain-on-exit", "on", ";",
		"new-session", "-d", "-P", "-F", "#{session_id} #{session_name}", "-s", askai.TmuxSessionName(opts.TmuxSession), "-c", opts.WorkDir},
		launcherCommand(opts)...)
	out, err := connection.runEnv(start, launcherEnv(opts), argv...)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("starting the detached Ask AI tmux session: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	id, named, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	connection.id = id
	if !tmuxID.MatchString(connection.id) {
		cancel()
		return nil, errors.New("tmux did not return a valid Ask AI session ID")
	}
	// A session tmux renamed could never be found again by its name: stop
	// it and say so, rather than leave a session nobody can reach (J216).
	if want := askai.TmuxSessionName(opts.TmuxSession); named != want {
		_ = connection.closeServer()
		cancel()
		return nil, fmt.Errorf("tmux %s named the Ask AI session %q, not %q, so it could not be found again; Ask AI needs a tmux that keeps the name it is given", opts.TmuxPath, named, want)
	}
	// The first session of a server this start began is $0; any other joined
	// a server that appeared meanwhile, with an environment not set here.
	if connection.id != "$0" {
		_ = connection.close()
		cancel()
		return nil, ErrSessionRunning
	}
	// Record the server under the fixed name, atomically.
	link := filepath.Join(dir, fmt.Sprintf(".tmux-link-%x", name))
	beforeRecord(opts)
	err = os.Symlink(own, link)
	if err == nil {
		err = os.Rename(link, opts.TmuxSocket)
	}
	if err != nil {
		_ = os.Remove(link)
		cancel()
		// A server that did not stop keeps its socket, which the error names.
		if cerr := connection.closeServer(); cerr != nil {
			return nil, fmt.Errorf("recording the Ask AI tmux socket: %w; its server on %s is still running: %v", err, own, cerr)
		}
		_ = os.Remove(own)
		return nil, fmt.Errorf("recording the Ask AI tmux socket: %w", err)
	}
	process := &Process{done: make(chan struct{}), cancel: cancel, socket: own}
	go func() {
		// A launcher that exited on its own is kept on its server, which
		// the record still names, for the person to see; Close ends it.
		if connection.wait(ctx) && ctx.Err() == nil {
			process.kept = func() error {
				err := connection.closeServer()
				if err == nil {
					if target, rerr := os.Readlink(opts.TmuxSocket); rerr == nil && target == own {
						_ = os.Remove(opts.TmuxSocket)
					}
					_ = os.Remove(own)
				}
				return err
			}
			process.finish(nil)
			return
		}
		err := connection.closeServer()
		// A server that did not stop keeps its socket and the record naming
		// it, so a later start refuses it and Reset retires it. Otherwise only
		// this start's own socket goes, and the record only while it names it.
		if err == nil {
			if target, rerr := os.Readlink(opts.TmuxSocket); rerr == nil && target == own {
				_ = os.Remove(opts.TmuxSocket)
			}
			_ = os.Remove(own)
		}
		process.finish(err)
	}()
	return process, nil
}

// beforeRecord lets a test change the directory between the start and its record.
var beforeRecord = func(LauncherOptions) {}

// ErrSessionRunning: the Ask AI tmux socket already has a live server.
var ErrSessionRunning = errors.New("an Ask AI session is already running; Start again ends it")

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

// userDirectory refuses anything but a real private directory of the runner's own.
func userDirectory(label, path string, deny fs.FileMode) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("reading Ask AI %s: %w", label, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || info.Mode().Perm()&deny != 0 || !ok || int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("Ask AI %s must be a real private directory owned by the runner user: %s", label, path)
	}
	return nil
}
