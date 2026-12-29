//go:build linux || darwin

package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// T-78: the person's own runner starts the bundled launcher (ab-claude,
// ab-codex or ab-opencode; never ab-agy, which has no Ask AI mode) in tmux,
// as the person, on their own profile.
// It is Ask AI's only start; a test replaces it.
var askAIStartLauncher = startLauncherAskAI

// How long the launcher has to connect its first bridge connection: it starts
// the runtime and, for Claude, the channel inside it.
var askAILauncherConnect = 30 * time.Second

// askAILauncherReady is askai.FirstReadyWithin; a test shortens it.
var askAILauncherReady = askai.FirstReadyWithin

// askAILaunch is what a launcher start runs: the launcher command, by
// canonical paths, and the runtime the launcher runs as given. A release runs
// its compiled agent-bus-ts; a checkout runs launcher.ts with bun. The ab-*
// scripts stay the person's own terminal entry; a launch never runs them.
type askAILaunch struct {
	command     []string
	person      []string // checked person-mode MCP command
	runtime     string   // the runtime's canonical path
	interpreter string   // for a script, its interpreter's canonical path
}

func askAILaunchFor(exe, runtime, home string, uid int, lookPath func(string) (string, error), resolve func(string) (string, error), stat askai.ProgramStat,
	head func(string) ([]byte, error)) (askAILaunch, error) {
	refuse := func(what string, err error) (askAILaunch, error) {
		return askAILaunch{}, &askai.Prerequisite{Hint: "Ask AI refuses " + what + ": " + err.Error()}
	}
	exe, err := askai.CheckProgram(exe, uid, true, resolve, stat)
	if err != nil {
		return refuse("this runner's own installation", err)
	}
	dir := filepath.Dir(exe)
	var launch askAILaunch
	// A checkout uses Bun for the person-mode MCP. A release ships the
	// same face compiled. Neither command receives credentials in argv.
	goLauncher := runtime == "claude"
	_, _, checkout := stat(filepath.Join(dir, "go.mod"))
	if checkout != nil {
		ts, err := askai.CheckProgram(filepath.Join(dir, "agent-bus-ts"), uid, true, resolve, stat)
		if err != nil {
			return refuse("the MCP binary", err)
		}
		launch.command = []string{ts, "launcher", runtime}
		launch.person = []string{ts, "mcp"}
	} else {
		file := "launchers/launcher.ts"
		if goLauncher {
			file = "mcp/server.ts"
		}
		script, err := askai.CheckProgram(filepath.Join(dir, file), uid, false, resolve, stat)
		if err != nil {
			return refuse("the "+file, err)
		}
		bunPath := askai.FirstProgram([]string{filepath.Join(home, ".bun", "bin", "bun"), "bun"}, lookPath)
		if bunPath == "" {
			return askAILaunch{}, &askai.Prerequisite{Hint: "Install bun to run the Ask AI MCP from this checkout."}
		}
		bun, err := askai.CheckProgram(bunPath, uid, true, resolve, stat)
		if err != nil {
			return refuse("bun", err)
		}
		launch.command = []string{bun, script, runtime}
		launch.person = []string{bun, script}
	}
	if goLauncher {
		cli, err := askAICLIFor(exe, uid, resolve, stat)
		if err != nil {
			return askAILaunch{}, err
		}
		launch.command = []string{cli, "launcher", runtime}
	} else {
		launch.person = nil
	}
	found := askai.FirstProgram(askAIRuntimeCandidates(runtime, home), lookPath)
	name := askAILauncherName(runtime)
	if found == "" {
		return askAILaunch{}, &askai.Prerequisite{Hint: "Install " + name + " (" + runtime + ") on your user-account runner to use Ask AI.", Runtime: name}
	}
	checkInterpreter := askai.ScriptInterpreter
	if runtime == "claude" {
		launch.runtime, err = askai.CheckHomebrewProgram(found, uid, false, resolve, stat)
		checkInterpreter = askai.ClaudeInterpreter
	} else {
		launch.runtime, err = askai.CheckProgram(found, uid, true, resolve, stat)
	}
	if err != nil {
		return refuse(name, err)
	}
	if launch.interpreter, err = checkInterpreter(launch.runtime, uid, head, lookPath, resolve, stat); err != nil {
		return refuse(name+"'s interpreter", err)
	}
	return launch, nil
}

// askAIRuntimeCandidates are where a runtime is looked for, in order:
// ~/.local/bin, OpenCode's own installer directory ~/.opencode/bin, then the
// runner's PATH. Whatever is found passes the same program check.
func askAIRuntimeCandidates(runtime, home string) []string {
	candidates := []string{filepath.Join(home, ".local", "bin", runtime)}
	if runtime == "opencode" {
		candidates = append(candidates, filepath.Join(home, ".opencode", "bin", "opencode"))
	}
	return append(candidates, runtime)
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
// variables, a runtime path it did not set, desktop styling, or its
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

func startLauncherAskAI(ctx context.Context, home, login string, uid int, choice askai.RuntimeChoice) (*askai.Session, error) {
	runtime := string(choice)
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	launch, err := askAILaunchFor(exe, runtime, home, uid, exec.LookPath, filepath.EvalSymlinks, askai.StatProgram, askai.ReadProgramHead)
	if err != nil {
		return nil, err
	}
	place, err := askAILauncherPlace(uid)
	if err != nil {
		return nil, err
	}
	// The person's own account socket, as their own client finds it on this
	// system; the launcher gets its address, never the runner's credential.
	bus, err := askAIAccountSocket(goruntime.GOOS, os.Getenv, login, uid, os.Lstat, api.AccountSocket)
	if err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI could not find your own bus socket: " + err.Error()}
	}
	tmux, err := askai.CheckHomebrewProgram(place.tmux, uid, true, filepath.EvalSymlinks, askai.StatProgram)
	if err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI refuses tmux: " + err.Error()}
	}
	place.tmux = tmux
	cli, err := askAICLIFor(exe, uid, filepath.EvalSymlinks, askai.StatProgram)
	if err != nil {
		return nil, err
	}
	environ := os.Environ()
	opts := askAILauncherOptions(ctx, launch, runtime, environ, home, login, bus, place.tmux, cli)
	// Ask AI's own working directory, not the home folder: one private
	// directory each runtime is told to trust (askai.WorkDir).
	work, err := askAIWorkDir(home, uid)
	if err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI could not make its working directory: " + err.Error()}
	}
	opts.WorkDir = work
	// The session's bus name, which its tmux session shares (askai.SessionName).
	if err := nameAskAISession(&opts, login, askAIRealm); err != nil {
		return nil, err
	}
	askAITmuxName = opts.TmuxSession
	// The guides tell the runtime about agent-bus; a start never waits on them.
	if err := askai.WriteGuides(work, askai.ReleaseRoot(exe)); err != nil {
		log.Printf("Ask AI guides: %v", err)
	}
	return launchLauncherAskAI(ctx, uid, place, runtime, opts,
		func(ctx context.Context, opts askaiexec.LauncherOptions) (askAIProcess, error) {
			proc, err := askaiexec.LaunchLauncher(ctx, opts)
			if err != nil {
				return nil, err
			}
			return proc, nil
		}, askAIPeerUID, askAIRunAs)
}

func userInstallAskAI(goos string, getenv func(string) string) bool {
	return goos == "darwin" && getenv("AGENT_BUS_USER_INSTALL") == "1"
}

func askAIAccountSocket(goos string, getenv func(string) string, login string, uid int,
	lstat func(string) (os.FileInfo, error), discover func([]api.SocketDir, string, int) (string, error)) (string, error) {
	if !userInstallAskAI(goos, getenv) {
		return discover(api.SocketDirs(goos, getenv, uid), login, uid)
	}
	xdg := getenv("XDG_RUNTIME_DIR")
	dir := filepath.Join(xdg, "agent-bus")
	if !filepath.IsAbs(xdg) || filepath.Clean(xdg) != xdg || getenv("AGENT_BUS_ADDR") != filepath.Join(dir, "bus.sock") {
		return "", errors.New("the user install's socket directory is missing or does not match the runner's address")
	}
	path := api.UserSocket(dir, login)
	info, err := lstat(path)
	if err != nil {
		return "", err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || info.Mode()&os.ModeSocket == 0 || stat.Uid != uint32(uid) {
		return "", fmt.Errorf("%s is not a socket owned by the login", path)
	}
	// Restrict discovery to the private candidate even if it disappears.
	return discover([]api.SocketDir{{Path: dir}}, login, uid)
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

// askAISignInRequired is what a signed-out Claude start says while its
// session waits at Claude's own sign-in screen, for askAISignInWindow.
const askAISignInRequired = "Sign in to Claude: run `agent-bus cli` in a terminal on your runner host and finish signing in there; Ask AI goes on by itself."

// askAISignInWindow is how long a signed-out session waits for the person to
// sign in inside it; tests shorten it.
var askAISignInWindow = 10 * time.Minute

// askAISignInSlow is what a start says when the check does not answer in
// time: the person may well be signed in.
func askAISignInSlow(wait time.Duration) string {
	return fmt.Sprintf("Claude's sign-in check did not answer in %s; try again, or run `agent-bus cli` in a terminal to see why.", wait)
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
	refuse := &askai.Prerequisite{Hint: askAISignInRequired, Login: askai.SignInRequired, Runtime: "Claude Code"}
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
func askAICLIFor(exe string, uid int, resolve func(string) (string, error), stat askai.ProgramStat) (string, error) {
	runner, err := resolve(exe)
	if err != nil {
		return "", &askai.Prerequisite{Hint: "Ask AI refuses this runner's own installation: " + err.Error()}
	}
	cli, err := askai.CheckProgram(filepath.Join(filepath.Dir(runner), "agent-bus"), uid, true, resolve, stat)
	if err != nil {
		return "", &askai.Prerequisite{Hint: "Ask AI refuses the agent-bus CLI: " + err.Error()}
	}
	return cli, nil
}

// The launch as the runner hands it over: the launcher runs the runtime as
// given (launchers/ask-ai.ts), and only Reset's start retires a surviving server.
func askAILauncherOptions(ctx context.Context, launch askAILaunch, runtime string, environ []string, home, login, bus, tmux, cli string) askaiexec.LauncherOptions {
	env := append(askAILauncherEnv(environ, home, login, goruntime.GOOS), strings.ToUpper(runtime)+"_BIN="+launch.runtime, "ASK_AI_CLI="+cli)
	if goruntime.GOOS == "darwin" && slices.Contains(environ, "AGENT_BUS_USER_INSTALL=1") {
		env = append(env, "ASK_AI_NO_SYSTEM_ADMIN_MCP=1")
	}
	if launch.person != nil {
		env = append(env, "ASK_AI_MCP="+launch.person[0], "ASK_AI_MCP_ENTRY="+launch.person[1])
	}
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
func launchLauncherAskAI(ctx context.Context, uid int, place askAIPlace, runtime string, opts askaiexec.LauncherOptions,
	launch func(context.Context, askaiexec.LauncherOptions) (askAIProcess, error), peerUID func(*net.UnixConn) (int, error), run askAIRun) (*askai.Session, error) {
	// Codex and OpenCode say a missing sign-in over the bridge; Claude's
	// bridge is its channel, which a signed-out Claude never opens.
	// A signed-out Claude still starts: its own sign-in screen is where the
	// person signs in, attached with `agent-bus cli`, and the start waits.
	connect, ready := askAILauncherConnect, askAILauncherReady
	var signIn *askai.Prerequisite
	if runtime == "claude" {
		if err := askAIClaudeSignIn(ctx, opts.Env, opts.WorkDir, run); err != nil {
			if !errors.As(err, &signIn) || signIn.Login == "" {
				return nil, err
			}
			connect, ready = askAISignInWindow, askAISignInWindow
		}
	}
	// Claude's first-run questions are answered in its config before it
	// starts; Codex is told per run (the launcher's -c). A runtime still not
	// trusting the work directory would wait at its prompt in the hidden
	// terminal, so it is refused before any tmux instead.
	if runtime == "claude" {
		if err := askAIClaudeReady(opts.Env, opts.WorkDir); err != nil {
			return nil, err
		}
	}
	if err := askAITrustCheck(runtime, opts.Env, opts.WorkDir); err != nil {
		return nil, err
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
	// The post socket is this start's own too: a client left over from an
	// ended session has no way to the next one.
	postPath := filepath.Join(job, "p.sock") // no longer than any bridge's name
	// Each start's own tmux socket sits beside the fixed name (askaiexec).
	own := filepath.Join(parent, "tmux-00000000.sock")
	if place.maxSocket > 0 && max(len(path), len(postPath), len(tmuxSocket), len(own)) > place.maxSocket {
		return nil, &askai.Prerequisite{Hint: "Ask AI cannot bind its sockets: the path " + path + " is longer than this system allows."}
	}
	listener, err := listenAskAI(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if !handedOff {
			_ = listener.Close()
		}
	}()
	posts, err := listenAskAI(postPath)
	if err != nil {
		return nil, err
	}
	defer func() {
		if !handedOff {
			_ = posts.Close()
		}
	}()
	sessionID := ""
	if runtime == "claude" {
		var id [16]byte
		rand.Read(id[:])
		id[6] = id[6]&0x0f | 0x40
		id[8] = id[8]&0x3f | 0x80
		sessionID = fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	}
	opts.SessionID, opts.BridgeSocket, opts.PostSocket, opts.TmuxSocket = sessionID, path, postPath, tmuxSocket
	// The session outlives a start that fails, so the person can see why: its
	// server ends by Close (the session's Stop) or by Start again, never by
	// the start's own context.
	proc, err := launch(context.WithoutCancel(ctx), opts)
	if err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI could not start your session: " + err.Error()}
	}
	keep := false // a session that did not connect stays, so the person can see why
	defer func() {
		if !handedOff && !keep {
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
		_ = posts.Close()
	}()
	if err := listener.SetDeadline(time.Now().Add(connect)); err != nil {
		return nil, err
	}
	name := askAILauncherName(runtime)
	// The session's own server, which the attach command names.
	serverSocket := proc.Socket()
	if serverSocket == "" {
		serverSocket = tmuxSocket
	}
	see := " See it with: " + askai.AttachCommand(place.tmux, serverSocket, opts.TmuxSession) + " — then select Start again."
	if signIn != nil {
		askai.StartNote(ctx, &askai.Prerequisite{Hint: signIn.Hint + " Or attach yourself: " + askai.AttachCommand(place.tmux, serverSocket, opts.TmuxSession), Login: signIn.Login, Runtime: signIn.Runtime})
	}
	conn, err := acceptAskAIBridge(listener, uid, peerUID)
	if err != nil {
		// Left running: whatever holds it, such as a question on its screen, is there to see.
		keep = ctx.Err() == nil // a cancelled start's session is not the person's to see
		return nil, &askai.Prerequisite{Hint: fmt.Sprintf("Your %s session did not connect to Ask AI within %s.%s", name, connect, see), Runtime: name}
	}
	if err := listener.SetDeadline(time.Time{}); err != nil {
		conn.Close()
		return nil, err
	}
	// The runner speaks to its own server, never to whatever the fixed name records later.
	var stop sync.Once
	accept := func(from *net.UnixListener) func() (net.Conn, error) {
		return func() (net.Conn, error) {
			conn, err := acceptAskAIBridge(from, uid, peerUID)
			if err != nil {
				return nil, err
			}
			return conn, nil
		}
	}
	session := askai.Runtime{
		Accept:      accept(listener),
		AcceptPost:  accept(posts),
		Reconnect:   askAILauncherConnect,
		ReadyWithin: ready,
		NotReady:    &askai.Prerequisite{Hint: fmt.Sprintf("Your %s session connected but did not get ready for Ask AI within %s; it was stopped. Select Start again, and if it happens again, attach while it starts: %s", name, askAILauncherReady, askai.AttachCommand(place.tmux, serverSocket, opts.TmuxSession)), Runtime: name},
		Stop: func() error {
			var err error
			stop.Do(func() {
				_ = listener.Close()
				_ = posts.Close()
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
		session.Compact = func(ctx context.Context) error { return compactAskAITerminal(ctx, place.tmux, serverSocket) }
		session.Interrupt = func(ctx context.Context) error { return interruptAskAITerminal(ctx, place.tmux, serverSocket) }
	} else {
		session.Name = name
	}
	handedOff = true
	return askai.NewSession(conn, session), nil
}

// listenAskAI binds one of a start's sockets, for the person alone.
func listenAskAI(path string) (*net.UnixListener, error) {
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	listener.SetUnlinkOnClose(false)
	if err := os.Chmod(path, 0600); err != nil {
		_ = listener.Close()
		return nil, err
	}
	return listener, nil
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

// nameAskAISession gives every runtime the person's one Ask AI name, which its
// tmux session shares (T-96): a Codex or OpenCode session holds it as the
// person's presence and still acts as the person. The name is a bus name of
// at most 64 characters, login and realm included.
func nameAskAISession(opts *askaiexec.LauncherOptions, login, realm string) error {
	name := askai.SessionName(login, realm)
	if _, err := protocol.ParseName(name); err != nil {
		return &askai.Prerequisite{Hint: "Ask AI cannot name your session: " + err.Error() + ". A shorter login or realm fits."}
	}
	opts.TmuxSession, opts.BusName = name, name
	return nil
}
