//go:build linux || darwin

package askaiexec

import (
	"context"
	"errors"
	"github.com/parf/ai-agent-bus/internal/askai"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLauncherCommandCarriesNoValueAndTheEnvironmentCarriesTheBridge(t *testing.T) {
	opts := LauncherOptions{Command: []string{"/opt/agent-bus/agent-bus-ts", "launcher", "codex"}, Env: []string{"HOME=/home/pat", "OPENAI_API_KEY=sk-secret"},
		BridgeSocket: "/run/user/1000/b.sock", BusAddress: "/run/agent-bus/user-pat.sock"}
	if got := launcherCommand(opts); !slices.Equal(got, []string{"/usr/bin/env", "/opt/agent-bus/agent-bus-ts", "launcher", "codex"}) {
		t.Fatalf("Codex launcher command = %q", got)
	}
	opts.Command, opts.SessionID = []string{"/opt/agent-bus/agent-bus-ts", "launcher", "claude"}, "72300000-0000-4000-8000-000000000005"
	if got := launcherCommand(opts); !slices.Equal(got, []string{"/usr/bin/env", "/opt/agent-bus/agent-bus-ts", "launcher", "claude", "--session-id", opts.SessionID}) {
		t.Fatalf("Claude launcher command = %q", got)
	}
	want := []string{"HOME=/home/pat", "OPENAI_API_KEY=sk-secret", "AGENT_BUS_ASK_AI_BRIDGE=/run/user/1000/b.sock", "AGENT_BUS_ADDR=/run/agent-bus/user-pat.sock"}
	if got := launcherEnv(opts); !slices.Equal(got, want) {
		t.Fatalf("launcher environment = %q, want %q", got, want)
	}
	// A Claude session gets its bus name from the runner, the tmux session's
	// own; any other AGENT_BUS_ entry is still refused.
	name := "#bus/ask-ai-pat@parf.us"
	opts.TmuxPath, opts.TmuxSocket, opts.WorkDir, opts.TmuxSession, opts.BusName = "/usr/bin/tmux", "/run/user/1000/t.sock", "/home/pat/w", name, name
	// The check goes on to the directories, which this test does not make.
	if err := checkLauncher(opts, 1000); err != nil && (strings.Contains(err.Error(), "environment") || strings.Contains(err.Error(), "session name")) {
		t.Fatalf("a Claude session with its bus name was refused: %v", err)
	}
	if got := launcherEnv(opts); got[len(got)-1] != "AGENT_BUS_NAME="+name {
		t.Fatalf("launcher environment = %q, want its bus name", got)
	}
	opts.PostSocket = "/run/user/1000/post.sock"
	if got := launcherEnv(opts); got[len(got)-1] != "AGENT_BUS_ASK_AI_POSTS="+opts.PostSocket {
		t.Fatalf("launcher environment = %q, want its post socket", got)
	}
	opts.Env = append(opts.Env, "AGENT_BUS_NAME=#other")
	if err := checkLauncher(opts, 1000); err == nil || !strings.Contains(err.Error(), "environment entry refused") {
		t.Fatalf("an AGENT_BUS_NAME in the passed environment was accepted: %v", err)
	}
}

// A stand-in launcher: it writes its arguments, environment and directory,
// then waits like a session.
const fakeLauncher = `#!/bin/sh
{ printf '%s\n' "$@"; echo ---; env; echo ---; pwd; } > "$REPORT.tmp" && mv "$REPORT.tmp" "$REPORT"
sleep 30
`

func TestLauncherSessionRunsThePersonsLauncherInTmuxAndNeverAsRoot(t *testing.T) {
	tmux := launcherTmux(t)
	dir := testScratch(t)
	home, run := filepath.Join(dir, "home"), filepath.Join(dir, "run")
	for _, path := range []string{home, run} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// A path with a space: tmux must run it directly, not through a shell.
	if err := os.Mkdir(filepath.Join(dir, "the launchers"), 0700); err != nil {
		t.Fatal(err)
	}
	launcher, report := filepath.Join(dir, "the launchers", "ab-claude"), filepath.Join(dir, "report")
	if err := os.WriteFile(launcher, []byte(fakeLauncher), 0700); err != nil {
		t.Fatal(err)
	}
	bridge := filepath.Join(run, "b.sock")
	listener, err := net.Listen("unix", bridge)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("AGENT_BUS_TOKEN", "runner-only")
	const session = "72300000-0000-4000-8000-000000000005"
	const secret = "PROVIDER_KEY=sk-never-in-argv"
	opts := LauncherOptions{Command: []string{launcher, "launcher", "claude"}, SessionID: session, Env: []string{"HOME=" + home, "PATH=/usr/bin:/bin", "REPORT=" + report, secret},
		BusAddress: filepath.Join(run, "user-pat.sock"), BridgeSocket: bridge, TmuxPath: tmux, TmuxSocket: filepath.Join(run, "tmux.sock"),
		TmuxSession: "launcher-test", WorkDir: home}
	hasOn := func(socket, name string) bool {
		return exec.Command(tmux, "-f", "/dev/null", "-S", socket, "has-session", "-t", askai.TmuxTarget(name)).Run() == nil
	}
	has := func() bool { return hasOn(opts.TmuxSocket, opts.TmuxSession) }
	// The person's own tmux server, which a session start must never touch.
	other := filepath.Join(run, "default.sock")
	if out, err := exec.Command(tmux, "-f", "/dev/null", "-S", other, "new-session", "-d", "-s", "mine", "sleep", "30").CombinedOutput(); err != nil {
		t.Fatalf("starting the stand-in default server: %v (%s)", err, out)
	}
	t.Cleanup(func() { exec.Command(tmux, "-S", other, "kill-server").Run() })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	for _, refusal := range []struct {
		name, want string
		euid       int
		change     func(*LauncherOptions)
	}{
		{"a root runner", "never starts a session as root", 0, func(*LauncherOptions) {}},
		{"the runner's bus credential", "environment entry refused", os.Geteuid(), func(o *LauncherOptions) { o.Env = append(slices.Clip(o.Env), "AGENT_BUS_TOKEN=x") }},
		{"a session ID that is not one", "session ID", os.Geteuid(), func(o *LauncherOptions) { o.SessionID = "--dangerously-skip-permissions" }},
		{"a relative launcher", "launcher requires an absolute", os.Geteuid(), func(o *LauncherOptions) { o.Command = []string{"agent-bus-ts", "launcher", "claude"} }},
		{"a path tmux would split", "launcher requires an absolute", os.Geteuid(), func(o *LauncherOptions) { o.Command = []string{launcher + ";", "launcher", "claude"} }},
		{"an argument tmux would split", "launcher argument refused", os.Geteuid(), func(o *LauncherOptions) { o.Command = []string{launcher, "launcher;", "claude"} }},
	} {
		refused := opts
		refusal.change(&refused)
		process, err := launchLauncher(ctx, refused, refusal.euid)
		if err == nil {
			process.Close()
		}
		if err == nil || !strings.Contains(err.Error(), refusal.want) {
			t.Errorf("a launcher session with %s was not refused for that reason (%q): %v", refusal.name, refusal.want, err)
		}
		if has() {
			t.Fatalf("a launcher session with %s still started tmux", refusal.name)
		}
	}
	if _, err := os.Stat(report); err == nil {
		t.Fatal("a refused start still ran the launcher")
	}

	// A server already live on the Ask AI socket, with a client attached, is
	// not this start's: it is refused, and that server and client stay.
	if out, err := exec.Command(tmux, "-f", "/dev/null", "-S", opts.TmuxSocket, "new-session", "-d", "-s", "theirs", "sleep", "30").CombinedOutput(); err != nil {
		t.Fatalf("starting the existing server: %v (%s)", err, out)
	}
	attachedClients := func() string {
		out, _ := exec.Command(tmux, "-f", "/dev/null", "-S", opts.TmuxSocket, "list-clients", "-t", "theirs", "-F", "x").Output()
		return strings.TrimSpace(string(out))
	}
	// A client on a terminal of its own, as a person's attached terminal is.
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("SKIP the attached-client fixture: python3 is not installed")
	}
	client := exec.Command(python, "-c", "import pty, sys; pty.spawn(sys.argv[1:])", tmux, "-f", "/dev/null", "-S", opts.TmuxSocket, "attach", "-t", "theirs")
	client.Env = []string{"PATH=/usr/bin:/bin", "TERM=xterm-256color", "HOME=" + home}
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Process.Kill(); client.Wait() })
	for deadline := time.Now().Add(3 * time.Second); attachedClients() == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
	}
	clients := attachedClients()
	if clients == "" {
		t.Fatal("the fixture's client did not attach")
	}
	if process, err := launchLauncher(ctx, opts, os.Geteuid()); err == nil || !errors.Is(err, ErrSessionRunning) {
		if err == nil {
			process.Close()
		}
		t.Fatalf("a start over a live server it did not begin = %v, want %v", err, ErrSessionRunning)
	}
	if !hasOn(opts.TmuxSocket, "theirs") || attachedClients() != clients {
		t.Fatal("a refused start disturbed the server already on the Ask AI socket")
	}
	if _, err := os.Stat(report); err == nil {
		t.Fatal("a start over a live server ran the launcher in it")
	}
	// Reset retires the surviving server and starts.
	pid, err := exec.Command(tmux, "-f", "/dev/null", "-S", opts.TmuxSocket, "display-message", "-p", "-t", "theirs", "#{pid}").Output()
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := strconv.Atoi(strings.TrimSpace(string(pid)))
	if err != nil {
		t.Fatal(err)
	}
	opts.Retire = true

	process, err := launchLauncher(ctx, opts, os.Geteuid())
	if err != nil {
		t.Fatalf("Reset's start over the surviving server: %v", err)
	}
	if hasOn(opts.TmuxSocket, "theirs") || syscall.Kill(theirs, 0) == nil {
		t.Fatal("Reset left the surviving server running")
	}
	opts.Retire = false
	if target, err := os.Readlink(opts.TmuxSocket); err != nil || target != process.Socket() || filepath.Dir(target) != run {
		t.Fatalf("the fixed name records %q (%v), want this start's own socket %q", target, err, process.Socket())
	}
	var data []byte
	for data == nil {
		if data, _ = os.ReadFile(report); data != nil {
			break
		}
		select {
		case <-process.Done():
			t.Fatal("the session ended before the launcher reported")
		case <-ctx.Done():
			t.Fatal("the launcher did not report by the deadline")
		case <-time.After(20 * time.Millisecond):
		}
	}
	parts := strings.Split(strings.TrimSpace(string(data)), "\n---\n")
	if len(parts) != 3 {
		t.Fatalf("launcher report = %q", data)
	}
	if args := strings.Split(parts[0], "\n"); !slices.Equal(args, []string{"launcher", "claude", "--session-id", session}) {
		t.Errorf("launcher arguments = %q", args)
	}
	env := strings.Split(parts[1], "\n")
	for _, want := range []string{"AGENT_BUS_ASK_AI_BRIDGE=" + bridge, "AGENT_BUS_ADDR=" + opts.BusAddress, "HOME=" + home, "REPORT=" + report, secret} {
		if !slices.Contains(env, want) {
			t.Errorf("launcher environment lacks %s: %q", want, env)
		}
	}
	if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "AGENT_BUS_TOKEN=") }) {
		t.Errorf("the runner's own environment reached the launcher: %q", env)
	}
	if cwd, _ := filepath.EvalSymlinks(home); parts[2] != home && parts[2] != cwd {
		t.Errorf("the launcher started in %s, want %s", parts[2], home)
	}
	if !has() {
		t.Error("the session is not on the Ask AI tmux socket for agent-bus cli to attach")
	}
	if !hasOn(other, "mine") {
		t.Error("starting the session stopped the person's own tmux server")
	}
	// No value of the environment is on a command line: not the launcher's, not tmux's.
	if pid, err := exec.Command(tmux, "-f", "/dev/null", "-S", opts.TmuxSocket, "display-message", "-p", "#{pid}").Output(); err == nil {
		if cmdline, err := os.ReadFile("/proc/" + strings.TrimSpace(string(pid)) + "/cmdline"); err == nil {
			if strings.Contains(string(cmdline), "sk-never-in-argv") || strings.Contains(string(cmdline), report) {
				t.Errorf("the tmux server's command line carries the environment: %q", cmdline)
			}
		}
	}
	// A later start is refused while this one's server is live; the launcher never runs again.
	if err := os.Remove(report); err != nil {
		t.Fatal(err)
	}
	if again, err := launchLauncher(ctx, opts, os.Geteuid()); !errors.Is(err, ErrSessionRunning) {
		if err == nil {
			again.Close()
		}
		t.Fatalf("a start while the recorded server is live = %v, want %v", err, ErrSessionRunning)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(report); err == nil {
		t.Fatal("a refused start ran the launcher")
	}
	// Close stops only this start's own server: here the fixed name has come
	// to record another server, which stays.
	newer := filepath.Join(run, "tmux-0badc0de.sock")
	if out, err := exec.Command(tmux, "-f", "/dev/null", "-S", newer, "new-session", "-d", "-s", "newer", "sleep", "30").CombinedOutput(); err != nil {
		t.Fatalf("starting the newer server: %v (%s)", err, out)
	}
	t.Cleanup(func() { exec.Command(tmux, "-S", newer, "kill-server").Run() })
	if err := os.Remove(opts.TmuxSocket); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(newer, opts.TmuxSocket); err != nil {
		t.Fatal(err)
	}
	own := process.Socket()
	select {
	case <-process.Done():
		t.Fatal("a running session reported itself done")
	default:
	}
	if err := process.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-process.Done():
	default:
		t.Error("a closed session did not report itself done")
	}
	if hasOn(own, opts.TmuxSession) {
		t.Error("the tmux session outlived its stop")
	}
	if !hasOn(newer, "newer") {
		t.Error("closing the session stopped a server it did not begin")
	}
	if target, _ := os.Readlink(opts.TmuxSocket); target != newer {
		t.Errorf("closing the session changed a record it no longer owned: %q", target)
	}
	// The next start, once the recorded server is gone, runs on a socket of its own again.
	if err := exec.Command(tmux, "-S", newer, "kill-server").Run(); err != nil {
		t.Fatal(err)
	}
	next, err := launchLauncher(ctx, opts, os.Geteuid())
	if err != nil {
		t.Fatalf("a start after the recorded server ended: %v", err)
	}
	defer next.Close()
	if next.Socket() == own || next.Socket() == newer || filepath.Dir(next.Socket()) != run {
		t.Fatalf("the next start runs on %q, not a socket of its own beside %q", next.Socket(), own)
	}
	if target, err := os.Readlink(opts.TmuxSocket); err != nil || target != next.Socket() {
		t.Fatalf("the fixed name records %q (%v), want the next start's %q", target, err, next.Socket())
	}
}

// A start whose record cannot be written is no session: its own server stops,
// its socket goes, and the caller gets the error.
// sleepingLauncher is a launcher session's options with a stand-in that
// only sleeps, in a fresh scratch directory: run holds the sockets.
func sleepingLauncher(t *testing.T, tmux string) (opts LauncherOptions, run string) {
	t.Helper()
	dir := testScratch(t)
	home, run := filepath.Join(dir, "home"), filepath.Join(dir, "run")
	for _, path := range []string{home, run} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	launcher := filepath.Join(dir, "ab-claude")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nexec sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	bridge := filepath.Join(run, "b.sock")
	listener, err := net.Listen("unix", bridge)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return LauncherOptions{Command: []string{launcher, "launcher", "claude"}, Env: []string{"HOME=" + home, "PATH=/usr/bin:/bin"},
		BusAddress: filepath.Join(run, "user-pat.sock"), BridgeSocket: bridge, TmuxPath: tmux, TmuxSocket: filepath.Join(run, "tmux.sock"),
		TmuxSession: "launcher-test", WorkDir: home}, run
}

// refusingTmux is a tmux that refuses kill-server, as one whose server will
// not stop does, and runs everything else on the real one.
func refusingTmux(t *testing.T, tmux string) string {
	t.Helper()
	path := filepath.Join(testScratch(t), "tmux")
	script := "#!/bin/sh\nfor a; do [ \"$a\" = kill-server ] && { echo 'kill-server refused' >&2; exit 1; }; done\nexec '" + tmux + "' \"$@\"\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLauncherStartThatCannotRecordItsSocketStopsItsServer(t *testing.T) {
	tmux := launcherTmux(t)
	opts, run := sleepingLauncher(t, tmux)
	// The fixed name becomes a directory between the start and its record.
	t.Cleanup(func() { beforeRecord = func(LauncherOptions) {} })
	beforeRecord = func(o LauncherOptions) {
		if err := os.MkdirAll(filepath.Join(o.TmuxSocket, "in-the-way"), 0700); err != nil {
			t.Error(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	process, err := launchLauncher(ctx, opts, os.Geteuid())
	if err == nil {
		process.Close()
		t.Fatal("a start whose record failed returned a session")
	}
	if !strings.Contains(err.Error(), "recording the Ask AI tmux socket") {
		t.Fatalf("a start whose record failed = %v", err)
	}
	sockets, _ := filepath.Glob(filepath.Join(run, "tmux-*.sock"))
	for _, socket := range sockets {
		if exec.Command(tmux, "-f", "/dev/null", "-S", socket, "has-session").Run() == nil {
			t.Errorf("the start's own server on %s still runs", socket)
		}
	}
	if len(sockets) != 0 {
		t.Errorf("the start left its own socket: %q", sockets)
	}
	if links, _ := filepath.Glob(filepath.Join(run, ".tmux-link-*")); len(links) != 0 {
		t.Errorf("the start left its link: %q", links)
	}
}

// Stopping a session (as a session that never got ready is stopped, J181)
// ends only the server this start began: the person's own tmux server, its
// session and its panes stay.
func TestLauncherStopEndsOnlyItsOwnServer(t *testing.T) {
	tmux := launcherTmux(t)
	opts, run := sleepingLauncher(t, tmux)
	other := filepath.Join(run, "default.sock")
	on := func(args ...string) ([]byte, error) {
		return exec.Command(tmux, append([]string{"-f", "/dev/null", "-S", other}, args...)...).CombinedOutput()
	}
	if out, err := on("new-session", "-d", "-s", "mine", "sleep", "30"); err != nil {
		t.Fatalf("starting the stand-in default server: %v (%s)", err, out)
	}
	t.Cleanup(func() { on("kill-server") })
	if out, err := on("split-window", "-t", "mine", "sleep", "30"); err != nil {
		t.Fatalf("splitting the person's window: %v (%s)", err, out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	process, err := launchLauncher(ctx, opts, os.Geteuid())
	if err != nil {
		t.Fatal(err)
	}
	own := process.Socket()
	if own == "" || exec.Command(tmux, "-f", "/dev/null", "-S", own, "has-session").Run() != nil {
		t.Fatalf("the session's own server is not running on %q", own)
	}
	if err := process.Close(); err != nil {
		t.Fatalf("stopping the session: %v", err)
	}
	if exec.Command(tmux, "-f", "/dev/null", "-S", own, "has-session").Run() == nil {
		t.Error("the session's own server still runs after its stop")
	}
	panes, err := on("list-panes", "-t", "mine", "-F", "#{pane_id}")
	if err != nil || len(strings.Fields(string(panes))) != 2 {
		t.Fatalf("the person's session after the stop: %v (%q), want its two panes", err, panes)
	}
}

// A server that will not stop keeps its socket, and its record while it has
// one, and the stop's error reaches the caller: a later start refuses it, and
// Reset can retire it.
func TestLauncherServerThatDoesNotStopKeepsItsSocketAndRecord(t *testing.T) {
	tmux := launcherTmux(t)
	refusing := refusingTmux(t, tmux)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	alive := func(socket string) bool {
		return exec.Command(tmux, "-f", "/dev/null", "-S", socket, "has-session").Run() == nil
	}

	// The record fails and the server will not stop.
	opts, run := sleepingLauncher(t, refusing)
	t.Cleanup(func() { beforeRecord = func(LauncherOptions) {} })
	beforeRecord = func(o LauncherOptions) {
		if err := os.MkdirAll(filepath.Join(o.TmuxSocket, "in-the-way"), 0700); err != nil {
			t.Error(err)
		}
	}
	_, err := launchLauncher(ctx, opts, os.Geteuid())
	beforeRecord = func(LauncherOptions) {}
	sockets, _ := filepath.Glob(filepath.Join(run, "tmux-*.sock"))
	for _, socket := range sockets {
		t.Cleanup(func() { exec.Command(tmux, "-S", socket, "kill-server").Run() })
	}
	if err == nil || !strings.Contains(err.Error(), "is still running") || !strings.Contains(err.Error(), "kill-server refused") {
		t.Fatalf("a start whose record failed and whose server did not stop = %v", err)
	}
	if len(sockets) != 1 || !alive(sockets[0]) || !strings.Contains(err.Error(), sockets[0]) {
		t.Fatalf("the running server's socket %q is gone or unnamed in %v", sockets, err)
	}

	// The session's end: the server will not stop.
	opts, _ = sleepingLauncher(t, refusing)
	process, err := launchLauncher(ctx, opts, os.Geteuid())
	if err != nil {
		t.Fatal(err)
	}
	own := process.Socket()
	t.Cleanup(func() { exec.Command(tmux, "-S", own, "kill-server").Run() })
	if err := process.Close(); err == nil || !strings.Contains(err.Error(), "kill-server refused") {
		t.Fatalf("closing a session whose server did not stop = %v", err)
	}
	if target, err := os.Readlink(opts.TmuxSocket); err != nil || target != own || !alive(own) {
		t.Fatalf("the record %q (%v) of the running server %s is gone", target, err, own)
	}
	if again, err := launchLauncher(ctx, opts, os.Geteuid()); !errors.Is(err, ErrSessionRunning) {
		if err == nil {
			again.Close()
		}
		t.Fatalf("a start beside the server that did not stop = %v, want %v", err, ErrSessionRunning)
	}
}

// launcherTmux is the host's tmux, resolved; a host without one skips.
func launcherTmux(t *testing.T) string {
	t.Helper()
	for _, dir := range []string{"/usr/bin", "/bin", "/opt/homebrew/bin", "/usr/local/bin", "/opt/local/bin"} {
		if path, err := filepath.EvalSymlinks(filepath.Join(dir, "tmux")); err == nil {
			return path
		}
	}
	t.Skip("SKIP the Ask AI launcher session: tmux is not installed")
	return ""
}

// testScratch is a private directory under the main checkout's tmp, so
// socket paths stay short even in worktrees.
func testScratch(t *testing.T) string {
	t.Helper()
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// Use the main checkout's tmp so paths stay short, even in worktrees.
	for {
		if info, err := os.Stat(filepath.Join(root, ".git")); err == nil && info.IsDir() {
			break
		}
		parent := filepath.Dir(root)
		if parent == root {
			t.Fatal("could not find the checkout for launcher fixtures")
		}
		root = parent
	}
	base := filepath.Join(root, "tmp")
	if err := os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(base, "ask-ai-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}

// A launcher that exits on its own leaves its pane, and what it said, on its
// server, which the record still names; Close ends that server.
func TestLauncherThatExitsKeepsItsPaneUntilClosed(t *testing.T) {
	tmux := launcherTmux(t)
	opts, run := sleepingLauncher(t, tmux)
	if err := os.WriteFile(opts.Command[0], []byte("#!/bin/sh\necho 'Ask AI fixture: trust this folder?'\nexit 3\n"), 0700); err != nil {
		t.Fatal(err)
	}
	opts.TmuxSession = "#bus/ask-ai-pat@parf.us"
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	process, err := launchLauncher(ctx, opts, os.Geteuid())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-process.Done():
	case <-ctx.Done():
		t.Fatal("the exited launcher's session never said it ended")
	}
	own := process.Socket()
	if target, err := os.Readlink(filepath.Join(run, "tmux.sock")); err != nil || target != own {
		t.Fatalf("the record no longer names the kept server: %q %v", target, err)
	}
	out, err := exec.Command(tmux, "-f", "/dev/null", "-S", own, "capture-pane", "-p", "-J", "-S", "-", "-t", askai.TmuxTarget("#bus/ask-ai-pat@parf.us")).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "Ask AI fixture: trust this folder?") {
		t.Fatalf("the exited launcher's pane was not kept: %v %s", err, out)
	}
	if err := process.Close(); err != nil {
		t.Fatal(err)
	}
	if exec.Command(tmux, "-f", "/dev/null", "-S", own, "has-session").Run() == nil {
		t.Fatal("Close left the kept server running")
	}
}

// renamingTmux is a tmux that renames the session it is asked to create, as
// tmux before 3.8 turns '.' and ':' into '_' (J216): rename is a sed script
// applied to the name after -s.
func renamingTmux(t *testing.T, tmux, rename string) string {
	t.Helper()
	path := filepath.Join(testScratch(t), "tmux")
	script := "#!/bin/sh\n# A tmux that renames the session it creates.\nn=0; for a; do n=$((n+1)); done\n" +
		"set -- \"$@\" --end\nnext=; while [ \"$1\" != --end ]; do\n" +
		"  if [ \"$next\" = 1 ]; then a=$(printf '%s' \"$1\" | sed '" + rename + "'); next=; else a=$1; fi\n" +
		"  [ \"$1\" = -s ] && next=1\n  set -- \"$@\" \"$a\"; shift\ndone\nshift\nexec " + tmux + " \"$@\"\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// J216: the session is created under the bus name's tmux form, so a tmux that
// rewrites dots and colons still has it under the name every caller targets.
func TestLauncherSessionSurvivesATmuxThatRewritesDots(t *testing.T) {
	tmux := launcherTmux(t)
	opts, _ := sleepingLauncher(t, renamingTmux(t, tmux, "s/[.:]/_/g"))
	opts.TmuxSession = "#bus/ask-ai-pat@mac.verizon.net"
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	process, err := launchLauncher(ctx, opts, os.Geteuid())
	if err != nil {
		t.Fatalf("a start under a dot-rewriting tmux failed: %v", err)
	}
	defer process.Close()
	if err := exec.Command(tmux, "-f", "/dev/null", "-S", opts.TmuxSocket, "has-session", "-t", askai.TmuxTarget(opts.TmuxSession)).Run(); err != nil {
		t.Fatalf("the session is not found under %s: %v", askai.TmuxTarget(opts.TmuxSession), err)
	}
}

// J216: a session tmux renamed in any other way is stopped and refused by
// name, never left running where nobody can find it.
func TestLauncherRefusesASessionTmuxRenamed(t *testing.T) {
	tmux := launcherTmux(t)
	opts, run := sleepingLauncher(t, renamingTmux(t, tmux, "s/$/-renamed/"))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	process, err := launchLauncher(ctx, opts, os.Geteuid())
	if err == nil {
		process.Close()
		t.Fatal("a session tmux renamed was accepted")
	}
	if !strings.Contains(err.Error(), `named the Ask AI session "launcher-test-renamed", not "launcher-test"`) {
		t.Fatalf("the refusal does not name both names: %v", err)
	}
	sockets, _ := filepath.Glob(filepath.Join(run, "tmux-*.sock"))
	for _, socket := range sockets {
		if exec.Command(tmux, "-f", "/dev/null", "-S", socket, "has-session").Run() == nil {
			t.Errorf("the renamed session's server on %s still runs", socket)
		}
	}
}
