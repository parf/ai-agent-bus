//go:build linux || darwin

package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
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
// Until the session's end lands (lease, stop, sign-out), this start is opt-in:
// AGENT_BUS_ASK_AI_LAUNCHER=1 on the runner, exactly. s4b removes the switch.
func askAIUsesLauncher(getenv func(string) string) bool {
	return getenv("AGENT_BUS_ASK_AI_LAUNCHER") == "1"
}

// The two session starts; tests replace them.
var (
	askAIStartSandbox  = prepareRunnerAskAI
	askAIStartLauncher = startLauncherAskAI
)

// How long the launcher has to connect its first bridge connection: it starts
// the runtime and, for Claude, the channel inside it.
const askAILauncherConnect = 30 * time.Second

func askAILauncherRuntime(selected string) (string, error) {
	switch selected {
	case "", "claude":
		return "claude", nil
	case "codex", "opencode":
		return selected, nil
	}
	return "", &askai.Prerequisite{Hint: "Set AGENT_BUS_ASK_AI_RUNTIME on your user-account runner to claude, codex, or opencode."}
}

// The launcher installed with this runner: <dir>/launchers/ab-<runtime> in a
// release and in a checkout alike. It and every directory above it must be
// beyond any other login's reach.
func askAILauncherPath(runtime string, uid int, exe string, stat askAIDirStat) (string, error) {
	exe, err := filepath.EvalSymlinks(exe)
	if err == nil {
		var path string
		if path, err = resolveAskAIExecutable(filepath.Join(filepath.Dir(exe), "launchers", "ab-"+runtime)); err == nil {
			if err := askAIUnsafeDir(filepath.Dir(path), uid, stat); err != nil {
				return "", &askai.Prerequisite{Hint: "Ask AI refuses the launcher ab-" + runtime + ": " + err.Error()}
			}
			return path, nil
		}
	}
	return "", &askai.Prerequisite{Hint: "Install the AgentBus launchers alongside this user-account runner to enable Ask AI: ab-" + runtime + " was not found or is not protected from other writers."}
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
		case owner != 0 && owner != uid:
			return fmt.Errorf("%s is owned by uid %d, not by you or root", d, owner)
		case mode.Perm()&0o022 != 0:
			return fmt.Errorf("%s is writable by group or others (mode %#o)", d, mode.Perm())
		}
	}
	return nil
}

// askAITrustedPath keeps the PATH directories that resolve to a directory
// only the person or root can change: anything else would run another
// login's program as the person. It keeps the checked, resolved directory,
// so no link can be pointed elsewhere after the check.
func askAITrustedPath(dirs []string, uid int, resolve func(string) (string, error), stat askAIDirStat) []string {
	var kept []string
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		resolved, err := resolve(dir)
		if err != nil || slices.Contains(kept, resolved) {
			continue
		}
		if err := askAIUnsafeDir(resolved, uid, stat); err != nil {
			log.Printf("Ask AI leaves %s off the launcher's PATH: %v", dir, err)
			continue
		}
		kept = append(kept, resolved)
	}
	return kept
}

// The programs a launcher start runs by name: the launcher script's own
// tools, the launcher's, and the runtime.
var askAILauncherTools = []string{"readlink", "dirname", "id", "git", "ps", "lsof"}

// askAICheckTools finds each program as the launch will, the first
// executable in dirs, and refuses one whose file or directory chain another
// login could change: a trusted directory can still hold a link to anything.
func askAICheckTools(dirs, names []string, uid int, resolve func(string) (string, error), stat askAIDirStat) error {
	for _, name := range names {
		for _, dir := range dirs {
			candidate := filepath.Join(dir, name)
			resolved, err := resolve(candidate)
			if err != nil {
				continue
			}
			owner, mode, err := stat(resolved)
			if err != nil || !mode.IsRegular() || mode.Perm()&0o111 == 0 {
				continue
			}
			switch {
			case owner != 0 && owner != uid:
				err = fmt.Errorf("%s is owned by uid %d, not by you or root", resolved, owner)
			case mode.Perm()&0o022 != 0:
				err = fmt.Errorf("%s is writable by group or others (mode %#o)", resolved, mode.Perm())
			default:
				err = askAIUnsafeDir(filepath.Dir(resolved), uid, stat)
			}
			if err != nil {
				return fmt.Errorf("%s at %s: %v", name, candidate, err)
			}
			break
		}
	}
	return nil
}

// A release runs its compiled agent-bus-ts; a checkout runs the source with bun.
func askAILauncherNeedsBun(launcher string) bool {
	release := filepath.Dir(filepath.Dir(launcher))
	info, err := os.Stat(filepath.Join(release, "agent-bus-ts"))
	_, checkout := os.Stat(filepath.Join(release, "go.mod"))
	return err != nil || info.Mode().Perm()&0o111 == 0 || checkout == nil
}

// Process-manager variables that belong to the runner's own service.
var askAIRunnerOnlyEnv = []string{"NOTIFY_SOCKET", "LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES", "INVOCATION_ID",
	"JOURNAL_STREAM", "MANAGERPID", "WATCHDOG_PID", "WATCHDOG_USEC", "SYSTEMD_EXEC_PID"}

// The launcher's environment: the runner's, as the person, without the
// runner's own bus credential and address, an outer Ask AI session's
// proposal pair, or its service manager's variables. The person's usual tool
// directories lead PATH, since a service's PATH lacks them.
func askAILauncherEnv(environ []string, home, login string, uid int, resolve func(string) (string, error), stat askAIDirStat) []string {
	var env []string
	path := ""
	for _, kv := range environ {
		key, value, ok := strings.Cut(kv, "=")
		if !ok || strings.HasPrefix(key, "AGENT_BUS_") || key == "CLAUDE_BIN" || key == "CODEX_BIN" || key == "OPENCODE_BIN" || strings.HasPrefix(key, "ASK_AI_") || slices.Contains(askAIRunnerOnlyEnv, key) ||
			key == "HOME" || key == "USER" || key == "LOGNAME" || strings.ContainsRune(kv, 0) {
			continue
		}
		if key == "PATH" {
			path = value
			continue
		}
		env = append(env, kv)
	}
	dirs := filepath.SplitList(path)
	if len(dirs) == 0 {
		dirs = []string{"/usr/local/bin", "/usr/bin", "/bin"}
	}
	for _, dir := range []string{filepath.Join(home, ".bun", "bin"), filepath.Join(home, ".local", "bin")} {
		if !slices.Contains(dirs, dir) {
			dirs = append([]string{dir}, dirs...)
		}
	}
	dirs = askAITrustedPath(dirs, uid, resolve, stat)
	env = append(env, "HOME="+home, "USER="+login, "LOGNAME="+login, "PATH="+strings.Join(dirs, string(filepath.ListSeparator)))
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
	launcher, err := askAILauncherPath(runtime, uid, exe, askAIStatDir)
	if err != nil {
		return nil, err
	}
	place, err := askAILauncherPlace(uid, home)
	if err != nil {
		return nil, err
	}
	// The person's own account socket, as their own client finds it on this
	// system; the launcher gets its address, never the runner's credential.
	bus, err := api.AccountSocket(api.SocketDirs(goruntime.GOOS, os.Getenv, uid), login, uid)
	if err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI could not find your own bus socket: " + err.Error()}
	}
	environ := os.Environ()
	env := askAILauncherEnv(environ, home, login, uid, filepath.EvalSymlinks, askAIStatDir)
	var path []string
	for _, kv := range env {
		if value, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = filepath.SplitList(value)
		}
	}
	tools := slices.Clip(askAILauncherTools)
	if askAILauncherNeedsBun(launcher) {
		tools = append(tools, "bun")
	}
	// OpenCode's launcher prefers the person's own wrapper wherever PATH is.
	runtimeDirs := path
	if runtime == "opencode" {
		runtimeDirs = append([]string{filepath.Join(home, ".local", "bin")}, path...)
	}
	err = askAICheckTools(path, tools, uid, filepath.EvalSymlinks, askAIStatDir)
	if err == nil {
		err = askAICheckTools(runtimeDirs, []string{runtime}, uid, filepath.EvalSymlinks, askAIStatDir)
	}
	if err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI refuses a program the launch would run: " + err.Error()}
	}
	return launchLauncherAskAI(ctx, uid, place, runtime, askaiexec.LauncherOptions{
		Launcher: launcher, Env: env, BusAddress: bus, WorkDir: home, TmuxPath: place.tmux,
	}, askAIClaudeProfile(environ, home), func(ctx context.Context, opts askaiexec.LauncherOptions) (askAIProcess, error) {
		proc, err := askaiexec.LaunchLauncher(ctx, opts)
		if err != nil {
			return nil, err
		}
		return proc, nil
	}, askAIPeerUID)
}

// The launcher's tmux session as the runner holds it.
type askAIProcess interface {
	Done() <-chan struct{}
	Close() error
}

// launchLauncherAskAI binds the bridge, starts the launcher, and keeps the
// bridge for the session's life: every connection is checked as the person's
// own, a restarted channel reconnects, and a second live one is refused.
func launchLauncherAskAI(ctx context.Context, uid int, place askAIPlace, runtime string, opts askaiexec.LauncherOptions, claudeProfile string,
	launch func(context.Context, askaiexec.LauncherOptions) (askAIProcess, error), peerUID func(*net.UnixConn) (int, error)) (*askai.Session, error) {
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
	if place.maxSocket > 0 && max(len(path), len(tmuxSocket)) > place.maxSocket {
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
		Stop: func() {
			stop.Do(func() {
				_ = listener.Close()
				_ = proc.Close()
				_ = os.RemoveAll(job)
			})
		},
		Attached: func(ctx context.Context) bool { return askAITerminalAttached(ctx, place.tmux, tmuxSocket) },
	}
	if runtime == "claude" {
		session.Preview = askai.ClaudePreview(claudeProfile, opts.WorkDir, sessionID)
		session.Compact = func(ctx context.Context) error { return compactAskAITerminal(ctx, place.tmux, tmuxSocket) }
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
