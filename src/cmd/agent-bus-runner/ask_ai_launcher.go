//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

// T-78: the person's own runner starts the bundled launcher (ab-claude,
// ab-codex or ab-opencode) in tmux, as the person, on their own profile.
// It is Ask AI's only start; a test replaces it.
var askAIStartLauncher = startLauncherAskAI

// How long the launcher has to connect its first bridge connection: it starts
// the runtime and, for Claude, the channel inside it.
const askAILauncherConnect = 30 * time.Second

// askAINativeClosed is the panel's answer to a Codex or OpenCode Ask AI start.
const askAINativeClosed = "Ask AI runs on Claude for now; Codex and OpenCode return once their sessions are closed to other agents."

func askAILauncherRuntime(selected string) (string, error) {
	switch selected {
	case "", "claude":
		return "claude", nil
	case "codex", "opencode":
		// Their session agent takes pushed messages from every same-owner
		// agent, so a session acting as the person stays closed for now.
		return "", &askai.Prerequisite{Hint: askAINativeClosed}
	}
	return "", &askai.Prerequisite{Hint: "Set AGENT_BUS_ASK_AI_RUNTIME on your user-account runner to claude, codex, or opencode."}
}

// askAIStatDir reports a directory's owner and mode, following links.
type askAIDirStat func(string) (owner int, mode fs.FileMode, err error)

func askAIStatDir(dir string) (int, fs.FileMode, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return -1, 0, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return -1, 0, errors.New("owner unknown")
	}
	return int(st.Uid), info.Mode(), nil
}

// askAIUnsafeDir names the first directory, from / down to dir, that a login
// other than the person or root could change, and why.
func askAIUnsafeDir(dir string, uid int, stat askAIDirStat) error {
	return askAIUnsafeDirFor(dir, uid, -1, stat)
}

// askAIUnsafeDirFor also accepts directories that also owns, when it is not -1.
func askAIUnsafeDirFor(dir string, uid, also int, stat askAIDirStat) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("%s is not an absolute directory", dir)
	}
	var chain []string
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		chain = append([]string{d}, chain...)
		if d == "/" {
			break
		}
	}
	for _, d := range chain {
		owner, mode, err := stat(d)
		switch {
		case err != nil:
			return fmt.Errorf("%s cannot be checked: %v", d, err)
		case !mode.IsDir():
			return fmt.Errorf("%s is not a directory", d)
		case owner != 0 && owner != uid && (also < 0 || owner != also):
			return fmt.Errorf("%s is owned by uid %d, not by you or root", d, owner)
		case mode.Perm()&0o022 != 0:
			return fmt.Errorf("%s is writable by group or others (mode %#o)", d, mode.Perm())
		}
	}
	return nil
}

// askAIProgram is one program a launch runs, resolved by the runner to its
// canonical file and checked: a regular file owned by root or the person,
// not writable by group or others, under a directory chain no other login can
// change, and executable by the person when it is run. The launch gets this
// canonical path and runs it as given, so no link or name is followed later.
func askAIProgram(path string, uid int, run bool, resolve func(string) (string, error), stat askAIDirStat) (string, error) {
	return askAIProgramFor(path, uid, -1, run, resolve, stat)
}

// askAIProgramFor also accepts a program, and its directories, that also
// owns, when it is not -1: on macOS the admin login that owns Homebrew.
func askAIProgramFor(path string, uid, also int, run bool, resolve func(string) (string, error), stat askAIDirStat) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s is not an absolute path", path)
	}
	canonical, err := resolve(path)
	if err != nil {
		return "", fmt.Errorf("%s cannot be resolved: %v", path, err)
	}
	owner, mode, err := stat(canonical)
	perm := mode.Perm()
	switch {
	case err != nil:
		err = fmt.Errorf("%s cannot be checked: %v", canonical, err)
	case !mode.IsRegular():
		err = fmt.Errorf("%s is not a regular file", canonical)
	case owner != 0 && owner != uid && (also < 0 || owner != also):
		err = fmt.Errorf("%s is owned by uid %d, not by you or root", canonical, owner)
	case perm&0o022 != 0:
		err = fmt.Errorf("%s is writable by group or others (mode %#o)", canonical, perm)
	case run && (owner == uid && perm&0o100 == 0 || owner != uid && perm&0o011 == 0):
		err = fmt.Errorf("%s is not executable by you", canonical)
	default:
		err = askAIUnsafeDirFor(filepath.Dir(canonical), uid, also, stat)
	}
	if err != nil {
		return "", err
	}
	return canonical, nil
}

// askAIHomebrewOwner is the login a macOS tmux under a Homebrew prefix may
// also belong to: the owner of that prefix's bin directory, as MacTmux
// accepts it (docs/platforms/macos.md). Elsewhere there is none: -1.
func askAIHomebrewOwner(goos, tmux string, stat askAIDirStat) int {
	if goos != "darwin" {
		return -1
	}
	for _, prefix := range []string{"/opt/homebrew", "/usr/local"} {
		if strings.HasPrefix(tmux, prefix+"/") {
			if owner, mode, err := stat(prefix + "/bin"); err == nil && mode.IsDir() {
				return owner
			}
		}
	}
	return -1
}

// askAIFirst is the first candidate that exists, for the runner to resolve:
// a name the runner looks up itself, never one the launch looks up later.
func askAIFirst(candidates []string, lookPath func(string) (string, error)) string {
	for _, candidate := range candidates {
		if found, err := lookPath(candidate); err == nil && filepath.IsAbs(found) {
			return found
		}
	}
	return ""
}

// askAILaunch is what a launcher start runs: the launcher command, by
// canonical paths, and the runtime the launcher runs as given. A release runs
// its compiled agent-bus-ts; a checkout runs launcher.ts with bun. The ab-*
// scripts stay the person's own terminal entry; a launch never runs them.
type askAILaunch struct {
	command     []string
	runtime     string // the runtime's canonical path
	interpreter string // for a script, its interpreter's canonical path
}

const askAIHeadSize = 256

// askAIHead reads the start of a runtime file, where a script names its interpreter.
func askAIHead(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	head := make([]byte, askAIHeadSize)
	n, err := f.Read(head)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return head[:n], nil
}

// askAIInterpreter is the interpreter a runtime script names on its first
// line, as "#!/absolute/path" or "#!/usr/bin/env NAME": the runner finds NAME
// on its own PATH, then resolves and checks it as it does the runtime, so the
// launch runs it by canonical path under its fixed PATH. A native program has
// none; any other first line is refused.
func askAIInterpreter(script string, uid int, head func(string) ([]byte, error), lookPath func(string) (string, error),
	resolve func(string) (string, error), stat askAIDirStat) (string, error) {
	start, err := head(script)
	if err != nil {
		return "", fmt.Errorf("%s cannot be read: %v", script, err)
	}
	if !bytes.HasPrefix(start, []byte("#!")) {
		return "", nil
	}
	line, _, found := bytes.Cut(start[2:], []byte("\n"))
	fields := strings.Fields(string(line))
	var named string
	switch {
	case !found && len(start) == askAIHeadSize:
		err = fmt.Errorf("%s has a first line too long to name an interpreter", script)
	case len(fields) == 1 && filepath.IsAbs(fields[0]) && fields[0] != "/usr/bin/env":
		named = fields[0]
	case len(fields) == 2 && fields[0] == "/usr/bin/env" && fields[1] != "" && !strings.ContainsAny(fields[1], "-=/"):
		if named, err = lookPath(fields[1]); err == nil && !filepath.IsAbs(named) {
			err = fmt.Errorf("%s is not on an absolute PATH directory", fields[1])
		}
	default:
		err = fmt.Errorf("%s starts with %q: Ask AI runs a script only under #!/absolute/path or #!/usr/bin/env NAME", script, "#!"+string(line))
	}
	if err != nil {
		return "", err
	}
	return askAIProgram(named, uid, true, resolve, stat)
}

func askAILaunchFor(exe, runtime, home string, uid int, lookPath func(string) (string, error), resolve func(string) (string, error), stat askAIDirStat,
	head func(string) ([]byte, error)) (askAILaunch, error) {
	refuse := func(what string, err error) (askAILaunch, error) {
		return askAILaunch{}, &askai.Prerequisite{Hint: "Ask AI refuses " + what + ": " + err.Error()}
	}
	exe, err := askAIProgram(exe, uid, true, resolve, stat)
	if err != nil {
		return refuse("this runner's own installation", err)
	}
	dir := filepath.Dir(exe)
	var launch askAILaunch
	_, _, checkout := stat(filepath.Join(dir, "go.mod"))
	if ts, terr := askAIProgram(filepath.Join(dir, "agent-bus-ts"), uid, true, resolve, stat); terr == nil && checkout != nil {
		launch.command = []string{ts, "launcher", runtime}
	} else {
		script, err := askAIProgram(filepath.Join(dir, "launchers", "launcher.ts"), uid, false, resolve, stat)
		if err != nil {
			return refuse("the launcher", err)
		}
		bunPath := askAIFirst([]string{filepath.Join(home, ".bun", "bin", "bun"), "bun"}, lookPath)
		if bunPath == "" {
			return askAILaunch{}, &askai.Prerequisite{Hint: "Install bun to run the Ask AI launcher from this checkout."}
		}
		bun, err := askAIProgram(bunPath, uid, true, resolve, stat)
		if err != nil {
			return refuse("bun", err)
		}
		launch.command = []string{bun, script, runtime}
	}
	found := askAIFirst([]string{filepath.Join(home, ".local", "bin", runtime), runtime}, lookPath)
	name := askAILauncherName(runtime)
	if found == "" {
		return askAILaunch{}, &askai.Prerequisite{Hint: "Install " + name + " (" + runtime + ") on your user-account runner to use Ask AI.", Runtime: name}
	}
	if launch.runtime, err = askAIProgram(found, uid, true, resolve, stat); err != nil {
		return refuse(name, err)
	}
	if launch.interpreter, err = askAIInterpreter(launch.runtime, uid, head, lookPath, resolve, stat); err != nil {
		return refuse(name+"'s interpreter", err)
	}
	return launch, nil
}

// Process-manager variables that belong to the runner's own service.
var askAIRunnerOnlyEnv = []string{"NOTIFY_SOCKET", "LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES", "INVOCATION_ID",
	"JOURNAL_STREAM", "MANAGERPID", "WATCHDOG_PID", "WATCHDOG_USEC", "SYSTEMD_EXEC_PID"}

// Variables that switch on the launcher's desktop styling (kitty, Konsole and
// its D-Bus helpers) or point it at another tmux: an Ask AI launch has none.
var askAIStylingEnv = []string{"KITTY_WINDOW_ID", "KITTY_LISTEN_ON", "KITTY_PID", "KONSOLE_DBUS_SERVICE", "KONSOLE_DBUS_SESSION",
	"KONSOLE_DBUS_WINDOW", "KONSOLE_VERSION", "TMUX", "TMUX_PANE"}

// askAIFixedPath is the launch's whole PATH: system directories root keeps.
// Everything else a launch runs is given to it by canonical path.
func askAIFixedPath(goos string) string {
	if goos == "darwin" {
		return "/usr/bin:/bin:/usr/sbin:/sbin"
	}
	return "/usr/bin:/bin"
}

// The launcher's environment: the runner's, as the person, without the
// runner's own bus credential and address, an outer Ask AI session's
// proposal pair, a runtime path it did not set, desktop styling, or its
// service manager's variables; PATH is the fixed system one.
func askAILauncherEnv(environ []string, home, login, goos string) []string {
	var env []string
	for _, kv := range environ {
		key, _, ok := strings.Cut(kv, "=")
		if !ok || strings.HasPrefix(key, "AGENT_BUS_") || strings.HasPrefix(key, "ASK_AI_") || strings.HasSuffix(key, "_BIN") || strings.HasSuffix(key, "_INTERPRETER") ||
			slices.Contains(askAIRunnerOnlyEnv, key) || slices.Contains(askAIStylingEnv, key) ||
			key == "HOME" || key == "USER" || key == "LOGNAME" || key == "PATH" || strings.ContainsRune(kv, 0) {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "HOME="+home, "USER="+login, "LOGNAME="+login, "PATH="+askAIFixedPath(goos))
	if !slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "TERM=") }) {
		env = append(env, "TERM=xterm-256color")
	}
	return env
}

// The person's Claude profile, where the session's transcript lands.
func askAIClaudeProfile(environ []string, home string) string {
	for _, kv := range environ {
		if dir, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok && filepath.IsAbs(dir) {
			return filepath.Clean(dir)
		}
	}
	return filepath.Join(home, ".claude")
}

func startLauncherAskAI(ctx context.Context, home, login string, uid int) (*askai.Session, error) {
	runtime, err := askAILauncherRuntime(os.Getenv("AGENT_BUS_ASK_AI_RUNTIME"))
	if err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	launch, err := askAILaunchFor(exe, runtime, home, uid, exec.LookPath, filepath.EvalSymlinks, askAIStatDir, askAIHead)
	if err != nil {
		return nil, err
	}
	place, err := askAILauncherPlace(uid)
	if err != nil {
		return nil, err
	}
	// The person's own account socket, as their own client finds it on this
	// system; the launcher gets its address, never the runner's credential.
	bus, err := api.AccountSocket(api.SocketDirs(goruntime.GOOS, os.Getenv, uid), login, uid)
	if err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI could not find your own bus socket: " + err.Error()}
	}
	tmux, err := askAIProgramFor(place.tmux, uid, askAIHomebrewOwner(goruntime.GOOS, place.tmux, askAIStatDir), true, filepath.EvalSymlinks, askAIStatDir)
	if err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI refuses tmux: " + err.Error()}
	}
	place.tmux = tmux
	cli, err := askAICLIFor(exe, uid, filepath.EvalSymlinks, askAIStatDir)
	if err != nil {
		return nil, err
	}
	environ := os.Environ()
	return launchLauncherAskAI(ctx, uid, place, runtime, askAILauncherOptions(ctx, launch, runtime, environ, home, login, bus, place.tmux, cli),
		askAIClaudeProfile(environ, home), func(ctx context.Context, opts askaiexec.LauncherOptions) (askAIProcess, error) {
			proc, err := askaiexec.LaunchLauncher(ctx, opts)
			if err != nil {
				return nil, err
			}
			return proc, nil
		}, askAIPeerUID, askAIRunAs)
}

// askAIRun runs a short check as the person, with the launch's environment.
type askAIRun func(ctx context.Context, argv, env []string, dir string) ([]byte, error)

// A check that ran out of time is killed; a child it left holding the output
// open is given askAIRunWaitDelay, not the rest of its life.
func askAIRunAs(ctx context.Context, argv, env []string, dir string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env, cmd.Dir = env, dir
	cmd.WaitDelay = askAIRunWaitDelay
	return cmd.Output()
}

const askAIRunWaitDelay = 200 * time.Millisecond

// askAISignInWait bounds Claude's sign-in check; tests shorten it.
var askAISignInWait = 10 * time.Second

// askAISignInRequired is what a signed-out Claude start says.
const askAISignInRequired = "Sign in to Claude: run `ab-claude` once in a terminal on your runner host, then reopen Ask AI."

// askAISignInSlow is what a start says when the check does not answer in
// time: the person may well be signed in.
func askAISignInSlow(wait time.Duration) string {
	return fmt.Sprintf("Claude's sign-in check did not answer in %s; try again.", wait)
}

// askAIClaudeSignIn asks the runtime the launch names, as the launch will run
// it, whether the person is signed in to Claude, and refuses the start if not.
func askAIClaudeSignIn(ctx context.Context, env []string, dir string, run askAIRun) error {
	var claude, interpreter string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "CLAUDE_BIN="); ok {
			claude = v
		} else if v, ok := strings.CutPrefix(kv, "CLAUDE_INTERPRETER="); ok {
			interpreter = v
		}
	}
	argv := []string{claude, "auth", "status", "--json"}
	if interpreter != "" {
		argv = append([]string{interpreter}, argv...)
	}
	// A launch that names no Claude runs nothing here, and is refused.
	refuse := &askai.Prerequisite{Hint: askAISignInRequired, Login: "Sign-in required", Runtime: "Claude Code"}
	ctx, cancel := context.WithTimeout(ctx, askAISignInWait)
	defer cancel()
	out, err := run(ctx, argv, env, dir)
	var status struct {
		LoggedIn bool `json:"loggedIn"`
	}
	// A check whose child still held its output past the wait delay did not
	// answer either, even when the check itself exited.
	if err != nil && (errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, exec.ErrWaitDelay)) {
		return &askai.Prerequisite{Hint: askAISignInSlow(askAISignInWait), Runtime: "Claude Code"}
	}
	if err != nil || json.Unmarshal(out, &status) != nil || !status.LoggedIn {
		return refuse
	}
	return nil
}

// askAICLIFor is this installation's own agent-bus CLI, beside the runner in
// a checkout and in a release's program directory alike, resolved and checked
// as every other program a launch runs. The fixed PATH has no copy of it, so
// the launcher fetches the person's token, and the session runs the CLI, by
// this canonical path (ASK_AI_CLI).
func askAICLIFor(exe string, uid int, resolve func(string) (string, error), stat askAIDirStat) (string, error) {
	runner, err := resolve(exe)
	if err != nil {
		return "", &askai.Prerequisite{Hint: "Ask AI refuses this runner's own installation: " + err.Error()}
	}
	cli, err := askAIProgram(filepath.Join(filepath.Dir(runner), "agent-bus"), uid, true, resolve, stat)
	if err != nil {
		return "", &askai.Prerequisite{Hint: "Ask AI refuses the agent-bus CLI: " + err.Error()}
	}
	return cli, nil
}

// The launch as the runner hands it over: the launcher runs the runtime as
// given (launchers/ask-ai.ts), and only Reset's start retires a surviving server.
func askAILauncherOptions(ctx context.Context, launch askAILaunch, runtime string, environ []string, home, login, bus, tmux, cli string) askaiexec.LauncherOptions {
	env := append(askAILauncherEnv(environ, home, login, goruntime.GOOS), strings.ToUpper(runtime)+"_BIN="+launch.runtime, "ASK_AI_CLI="+cli)
	if launch.interpreter != "" {
		env = append(env, strings.ToUpper(runtime)+"_INTERPRETER="+launch.interpreter)
	}
	return askaiexec.LauncherOptions{Command: launch.command, Env: env, BusAddress: bus, WorkDir: home, TmuxPath: tmux, Retire: askai.Resetting(ctx)}
}

// The launcher's tmux session as the runner holds it.
type askAIProcess interface {
	Done() <-chan struct{}
	Close() error
	Socket() string
}

// launchLauncherAskAI binds the bridge, starts the launcher, and keeps the
// bridge for the session's life: every connection is checked as the person's
// own, a restarted channel reconnects, and a second live one is refused.
func launchLauncherAskAI(ctx context.Context, uid int, place askAIPlace, runtime string, opts askaiexec.LauncherOptions, claudeProfile string,
	launch func(context.Context, askaiexec.LauncherOptions) (askAIProcess, error), peerUID func(*net.UnixConn) (int, error), run askAIRun) (*askai.Session, error) {
	// Codex and OpenCode say a missing sign-in over the bridge; Claude's
	// bridge is its channel, which a signed-out Claude never opens.
	if runtime == "claude" {
		if err := askAIClaudeSignIn(ctx, opts.Env, opts.WorkDir, run); err != nil {
			return nil, err
		}
	}
	tmuxSocket := askai.TmuxSocketIn(place.base)
	parent := filepath.Dir(tmuxSocket)
	if err := makeAskAIDir(parent, uid, 0077); err != nil {
		return nil, err
	}
	job, err := os.MkdirTemp(parent, place.job)
	if err != nil {
		return nil, err
	}
	handedOff := false
	defer func() {
		if !handedOff {
			_ = os.RemoveAll(job)
		}
	}()
	path := filepath.Join(job, place.bridge)
	if err := checkAskAIBridgePath(path, place.base); err != nil {
		return nil, err
	}
	// Each start's own tmux socket sits beside the fixed name (askaiexec).
	own := filepath.Join(parent, "tmux-00000000.sock")
	if place.maxSocket > 0 && max(len(path), len(tmuxSocket), len(own)) > place.maxSocket {
		return nil, &askai.Prerequisite{Hint: "Ask AI cannot bind its sockets: the path " + path + " is longer than this system allows."}
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	listener.SetUnlinkOnClose(false)
	defer func() {
		if !handedOff {
			_ = listener.Close()
		}
	}()
	if err := os.Chmod(path, 0600); err != nil {
		return nil, err
	}
	sessionID := ""
	if runtime == "claude" {
		var id [16]byte
		rand.Read(id[:])
		id[6] = id[6]&0x0f | 0x40
		id[8] = id[8]&0x3f | 0x80
		sessionID = fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	}
	opts.SessionID, opts.BridgeSocket, opts.TmuxSocket, opts.TmuxSession = sessionID, path, tmuxSocket, askai.TmuxSession
	proc, err := launch(ctx, opts)
	if err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI could not start your session: " + err.Error()}
	}
	defer func() {
		if !handedOff {
			_ = proc.Close()
		}
	}()
	// The session's end, the launcher's exit and the runner's shutdown all close the bridge.
	go func() {
		select {
		case <-proc.Done():
		case <-ctx.Done():
		}
		_ = listener.Close()
	}()
	if err := listener.SetDeadline(time.Now().Add(askAILauncherConnect)); err != nil {
		return nil, err
	}
	name := askAILauncherName(runtime)
	conn, err := acceptAskAIBridge(listener, uid, peerUID)
	if err != nil {
		return nil, &askai.Prerequisite{Hint: "Your " + name + " session did not connect to Ask AI. Run ab-" + runtime + " once in a terminal to see why.", Runtime: name}
	}
	if err := listener.SetDeadline(time.Time{}); err != nil {
		conn.Close()
		return nil, err
	}
	// The runner speaks to its own server, never to whatever the fixed name records later.
	serverSocket := proc.Socket()
	if serverSocket == "" {
		serverSocket = tmuxSocket
	}
	var stop sync.Once
	session := askai.Runtime{
		Accept: func() (net.Conn, error) {
			conn, err := acceptAskAIBridge(listener, uid, peerUID)
			if err != nil {
				return nil, err
			}
			return conn, nil
		},
		Reconnect: askAILauncherConnect,
		Stop: func() error {
			var err error
			stop.Do(func() {
				_ = listener.Close()
				// A server that did not stop keeps its socket and record (askaiexec).
				if err = proc.Close(); err != nil {
					log.Printf("Ask AI: stopping the %s session: %v", runtime, err)
				}
				_ = os.RemoveAll(job)
			})
			return err
		},
		Attached: func(ctx context.Context) bool { return askAITerminalAttached(ctx, place.tmux, serverSocket) },
	}
	if runtime == "claude" {
		session.Preview = askai.ClaudePreview(claudeProfile, opts.WorkDir, sessionID)
		session.Compact = func(ctx context.Context) error { return compactAskAITerminal(ctx, place.tmux, serverSocket) }
	} else {
		session.Name = name
	}
	handedOff = true
	return askai.NewSession(conn, session), nil
}

func askAILauncherName(runtime string) string {
	switch runtime {
	case "codex":
		return "Codex"
	case "opencode":
		return "OpenCode"
	}
	return "Claude Code"
}
