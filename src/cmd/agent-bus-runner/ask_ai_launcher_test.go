//go:build linux || darwin

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

func TestAskAIOpenTakesTodaysPathUnlessTheLauncherSwitchIsExactlyOne(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	var took string
	sandbox, launcher := askAIStartSandbox, askAIStartLauncher
	t.Cleanup(func() { askAIStartSandbox, askAIStartLauncher = sandbox, launcher })
	askAIStartSandbox = func(context.Context, string, int) (*askai.Session, error) { took = "sandbox"; return nil, nil }
	askAIStartLauncher = func(_ context.Context, _, login string, _ int) (*askai.Session, error) {
		took = "launcher:" + login
		return nil, nil
	}
	for value, want := range map[string]string{"": "sandbox", "0": "sandbox", "true": "sandbox", "1 ": "sandbox", "yes": "sandbox", "1": "launcher:" + me.Username} {
		t.Setenv("AGENT_BUS_ASK_AI_LAUNCHER", value)
		took = ""
		if _, err := startRunnerAskAI(context.Background(), me.Username); err != nil {
			t.Fatal(err)
		}
		if took != want {
			t.Fatalf("AGENT_BUS_ASK_AI_LAUNCHER=%q took %q, want %q", value, took, want)
		}
	}
	os.Unsetenv("AGENT_BUS_ASK_AI_LAUNCHER")
	took = ""
	if _, err := startRunnerAskAI(context.Background(), me.Username); err != nil || took != "sandbox" {
		t.Fatalf("with the switch unset the start took %q (%v)", took, err)
	}
}

// A directory tree for the chain checks: every directory root-owned 0755
// unless the test says otherwise.
type fakeDirs map[string]struct {
	owner int
	mode  fs.FileMode
}

func (f fakeDirs) stat(dir string) (int, fs.FileMode, error) {
	if d, ok := f[dir]; ok {
		return d.owner, d.mode, nil
	}
	return 0, fs.ModeDir | 0o755, nil
}

func TestAskAIRefusesADirectoryAnotherLoginCanChange(t *testing.T) {
	const me = 1000
	dirs := fakeDirs{
		"/home/alice":            {me, fs.ModeDir | 0o700},
		"/home/alice/.local":     {me, fs.ModeDir | 0o755},
		"/home/alice/.local/bin": {me, fs.ModeDir | 0o755},
		"/srv/shared":            {0, fs.ModeDir | 0o775},
		"/srv/shared/bin":        {me, fs.ModeDir | 0o755},
		"/opt/world":             {0, fs.ModeDir | 0o757},
		"/home/bob":              {1001, fs.ModeDir | 0o755},
		"/home/bob/bin":          {1001, fs.ModeDir | 0o755},
	}
	if err := askAIUnsafeDir("/home/alice/.local/bin", me, dirs.stat); err != nil {
		t.Fatalf("the person's own directory was refused: %v", err)
	}
	for dir, want := range map[string]string{
		"/srv/shared/bin": "/srv/shared is writable by group or others",
		"/opt/world":      "/opt/world is writable by group or others",
		"/home/bob/bin":   "/home/bob is owned by uid 1001, not by you or root",
	} {
		if err := askAIUnsafeDir(dir, me, dirs.stat); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: refusal = %v, want it to name %q", dir, err, want)
		}
	}
	kept := askAITrustedPath([]string{"/home/alice/.local/bin", "/srv/shared/bin", "/opt/world", "/home/bob/bin", "/usr/bin", "/missing"}, me,
		func(dir string) (string, error) {
			if dir == "/missing" {
				return "", fs.ErrNotExist
			}
			return dir, nil
		}, dirs.stat)
	if want := []string{"/home/alice/.local/bin", "/usr/bin"}; !slices.Equal(kept, want) {
		t.Fatalf("launcher PATH = %q, want %q", kept, want)
	}
}

func TestAskAIRefusesAProgramTheLaunchWouldRunFromAnotherLoginsReach(t *testing.T) {
	const me = 1000
	exe := fs.FileMode(0o755)
	files := fakeDirs{
		"/usr/bin/readlink":      {0, exe},
		"/usr/bin/dirname":       {0, exe},
		"/home/alice/bin/claude": {me, exe},
		"/home/alice/bin/notes":  {me, 0o644},
		"/srv/bob/claude":        {1001, exe},
		"/srv/open/claude":       {me, exe},
		"/srv/open":              {0, fs.ModeDir | 0o777},
		"/home/alice/bin/codex":  {me, 0o775},
	}
	links := map[string]string{"/home/alice/bin/evil": "/srv/bob/claude", "/home/alice/bin/loose": "/srv/open/claude"}
	resolve := func(path string) (string, error) {
		if target, ok := links[path]; ok {
			return target, nil
		}
		if _, ok := files[path]; ok {
			return path, nil
		}
		return "", fs.ErrNotExist
	}
	path := []string{"/usr/bin", "/home/alice/bin"}
	if err := askAICheckTools(path, []string{"readlink", "dirname", "claude", "absent", "notes"}, me, resolve, files.stat); err != nil {
		t.Fatalf("the person's own programs were refused: %v", err)
	}
	for name, want := range map[string]string{
		"evil":  "evil at /home/alice/bin/evil: /srv/bob/claude is owned by uid 1001, not by you or root",
		"loose": "loose at /home/alice/bin/loose: /srv/open is writable by group or others",
		"codex": "codex at /home/alice/bin/codex: /home/alice/bin/codex is writable by group or others",
	} {
		if err := askAICheckTools(path, []string{name}, me, resolve, files.stat); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: refusal = %v, want %q", name, err, want)
		}
	}
}

func TestAskAIRefusesALauncherInADirectoryAnotherLoginCanChange(t *testing.T) {
	root := shortAskAIBase(t)
	if err := os.MkdirAll(filepath.Join(root, "release", "launchers"), 0o755); err != nil {
		t.Fatal(err)
	}
	exe, launcher := filepath.Join(root, "release", "agent-bus-runner"), filepath.Join(root, "release", "launchers", "ab-claude")
	for _, file := range []string{exe, launcher} {
		if err := os.WriteFile(file, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	trusted := fakeDirs{}
	if got, err := askAILauncherPath("claude", os.Geteuid(), exe, trusted.stat); err != nil || got != launcher {
		t.Fatalf("launcher = %q, %v", got, err)
	}
	unsafe := fakeDirs{filepath.Join(root, "release"): {os.Geteuid(), fs.ModeDir | 0o775}}
	want := filepath.Join(root, "release") + " is writable by group or others"
	if _, err := askAILauncherPath("claude", os.Geteuid(), exe, unsafe.stat); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("a launcher under a group-writable directory = %v, want a refusal naming %q", err, want)
	}
}

func TestAskAILauncherGetsThePersonsEnvironmentWithoutTheRunnersCredential(t *testing.T) {
	env := askAILauncherEnv([]string{
		"PATH=/usr/bin:/srv/shared/bin:/bin", "HOME=/elsewhere", "USER=other", "AGENT_BUS_TOKEN=runner-secret", "AGENT_BUS_ADDR=/run/agent-bus/bus.sock",
		"ASK_AI_PROPOSAL_AUTH=Bearer stale", "NOTIFY_SOCKET=/run/systemd/notify", "INVOCATION_ID=x", "CLAUDE_BIN=/srv/other/claude",
		"XDG_RUNTIME_DIR=/run/user/1000", "CLAUDE_CONFIG_DIR=/home/alice/.claude-work", "LANG=en_US.UTF-8",
	}, "/home/alice", "alice", 1000, func(dir string) (string, error) {
		// The person's tool directory is a link; PATH gets what it was checked as.
		if dir == "/home/alice/.local/bin" {
			return "/data/alice/bin", nil
		}
		return dir, nil
	}, fakeDirs{"/srv/shared": {0, fs.ModeDir | 0o775}}.stat)
	for _, gone := range []string{"AGENT_BUS_TOKEN", "AGENT_BUS_ADDR", "ASK_AI_PROPOSAL_AUTH", "NOTIFY_SOCKET", "INVOCATION_ID", "CLAUDE_BIN"} {
		if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, gone+"=") }) {
			t.Fatalf("%s reached the launcher: %q", gone, env)
		}
	}
	for _, kept := range []string{"XDG_RUNTIME_DIR=/run/user/1000", "CLAUDE_CONFIG_DIR=/home/alice/.claude-work", "LANG=en_US.UTF-8",
		"HOME=/home/alice", "USER=alice", "LOGNAME=alice", "TERM=xterm-256color",
		"PATH=/data/alice/bin:/home/alice/.bun/bin:/usr/bin:/bin"} {
		if !slices.Contains(env, kept) {
			t.Fatalf("%s missing from the launcher environment %q", kept, env)
		}
	}
	if got := askAIClaudeProfile(env, "/home/alice"); got != "/home/alice/.claude-work" {
		t.Fatalf("Claude profile = %q", got)
	}
	if got := askAIClaudeProfile(nil, "/home/alice"); got != "/home/alice/.claude" {
		t.Fatalf("default Claude profile = %q", got)
	}
}

// A short private base in the checkout's tmp/: a test's own temporary
// directory can make the bridge path longer than a Unix socket allows.
func shortAskAIBase(t *testing.T) string {
	t.Helper()
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if info, err := os.Stat(filepath.Join(root, ".git")); err == nil && info.IsDir() {
			break
		}
		if parent := filepath.Dir(root); parent != root {
			root = parent
			continue
		}
		t.Fatal("could not find the checkout for the bridge's scratch directory")
	}
	if err := os.MkdirAll(filepath.Join(root, "tmp"), 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(filepath.Join(root, "tmp"), "aai-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return base
}

type fakeLauncherProcess struct {
	done   chan struct{}
	once   sync.Once
	closed atomic.Bool
}

func (p *fakeLauncherProcess) Done() <-chan struct{} { return p.done }
func (p *fakeLauncherProcess) Close() error {
	p.once.Do(func() { p.closed.Store(true); close(p.done) })
	return nil
}

// A channel's end of the bridge: dial, say ready, and report whether the runner kept it.
func dialBridge(t *testing.T, path string) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	t.Cleanup(func() { conn.Close() })
	return conn, bufio.NewReader(conn)
}

func sayReady(t *testing.T, conn net.Conn) {
	t.Helper()
	if err := json.NewEncoder(conn).Encode(map[string]string{"kind": "ready"}); err != nil {
		t.Fatal(err)
	}
}

// refused: the runner closed the connection. A connection it kept only times out.
func refused(r *bufio.Reader) bool {
	_, err := r.ReadByte()
	var timeout net.Error
	return err != nil && !(errors.As(err, &timeout) && timeout.Timeout())
}

func waitAskAIState(t *testing.T, c *askai.Controller, want string) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		got := c.Dispatch(context.Background(), askai.Request{Action: askai.Status})
		if got.State == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Ask AI state = %+v, want %q", got, want)
		}
	}
}

func TestAskAILauncherBridgeKeepsOneConnectionLive(t *testing.T) {
	base := shortAskAIBase(t)
	uid := os.Geteuid()
	place := askAIPlace{base: base, job: "ch-", bridge: "c.sock", tmux: "/nonexistent/tmux", workdir: base}
	var got askaiexec.LauncherOptions
	proc := &fakeLauncherProcess{done: make(chan struct{})}
	launch := func(_ context.Context, opts askaiexec.LauncherOptions) (askAIProcess, error) {
		got = opts
		go func() {
			conn, err := net.Dial("unix", opts.BridgeSocket)
			if err == nil {
				_ = json.NewEncoder(conn).Encode(map[string]string{"kind": "ready"})
				<-proc.done
				conn.Close()
			}
		}()
		return proc, nil
	}
	peer := func(*net.UnixConn) (int, error) { return uid, nil }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var started *askai.Session
	controller := askai.NewController(ctx, time.Hour, func(ctx context.Context) (*askai.Session, error) {
		s, err := launchLauncherAskAI(ctx, uid, place, "claude", askaiexec.LauncherOptions{Launcher: "/opt/ab-claude", WorkDir: base}, base, launch, peer)
		started = s
		return s, err
	}, nil)
	defer controller.Close()
	controller.Dispatch(ctx, askai.Request{Action: askai.Open})
	waitAskAIState(t, controller, askai.Ready)
	if started == nil || got.SessionID == "" || got.TmuxSession != askai.TmuxSession || !strings.HasPrefix(got.BridgeSocket, base+"/") || got.WorkDir != base {
		t.Fatalf("launcher options = %+v", got)
	}

	// While the launcher's connection is live, a second of the person's own is
	// refused: the runner closes it, and the test only reads it.
	if _, secondRows := dialBridge(t, got.BridgeSocket); !refused(secondRows) {
		t.Fatal("a second connection was served while one is live")
	}
	waitAskAIState(t, controller, askai.Ready)
	if proc.closed.Load() {
		t.Fatal("the launcher was stopped by a refused connection")
	}
	controller.Close()
	if !proc.closed.Load() {
		t.Fatal("closing the session left the launcher running")
	}
	// The bridge is closed with the session: its accept loop ends, so the session does.
	select {
	case <-started.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the session's bridge kept accepting after the session closed")
	}
	if _, err := os.Stat(filepath.Dir(got.BridgeSocket)); !os.IsNotExist(err) {
		t.Fatalf("the bridge directory outlived the session: %v", err)
	}
}

func TestAskAILauncherBridgeChecksEveryConnectionAndTakesTheChannelBack(t *testing.T) {
	base := shortAskAIBase(t)
	uid := os.Geteuid()
	place := askAIPlace{base: base, job: "ch-", bridge: "c.sock", tmux: "/nonexistent/tmux", workdir: base}
	proc := &fakeLauncherProcess{done: make(chan struct{})}
	first := make(chan net.Conn, 1)
	var bridge string
	// Peers in the order they connect: the launcher, another login, the person's restarted channel.
	var order atomic.Int32
	peers := []int{uid, uid + 1, uid}
	peer := func(*net.UnixConn) (int, error) {
		if n := int(order.Add(1)) - 1; n < len(peers) {
			return peers[n], nil
		}
		return uid, nil
	}
	launch := func(_ context.Context, opts askaiexec.LauncherOptions) (askAIProcess, error) {
		bridge = opts.BridgeSocket
		go func() {
			conn, err := net.Dial("unix", opts.BridgeSocket)
			if err == nil {
				_ = json.NewEncoder(conn).Encode(map[string]string{"kind": "ready"})
				first <- conn
			}
		}()
		return proc, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	controller := askai.NewController(ctx, time.Hour, func(ctx context.Context) (*askai.Session, error) {
		return launchLauncherAskAI(ctx, uid, place, "codex", askaiexec.LauncherOptions{Launcher: "/opt/ab-codex", WorkDir: base}, base, launch, peer)
	}, nil)
	defer controller.Close()
	controller.Dispatch(ctx, askai.Request{Action: askai.Open})
	waitAskAIState(t, controller, askai.Ready)
	// The channel process restarts: its connection ends and a new one comes.
	(<-first).Close()
	waitAskAIState(t, controller, askai.Starting)
	// Every connection is checked: another login's is refused even with none live.
	if _, foreignRows := dialBridge(t, bridge); !refused(foreignRows) {
		t.Fatal("a connection from another login was served")
	}
	again, rows := dialBridge(t, bridge)
	sayReady(t, again)
	waitAskAIState(t, controller, askai.Ready)
	_ = again.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if _, err := rows.ReadByte(); err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("the reconnected channel was closed: %v", err)
	}
}
