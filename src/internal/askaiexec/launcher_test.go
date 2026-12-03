//go:build linux || darwin

package askaiexec

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLauncherCommandCarriesNoValueAndTheEnvironmentCarriesTheBridge(t *testing.T) {
	opts := LauncherOptions{Launcher: "/opt/agent-bus/launchers/ab-codex", Env: []string{"HOME=/home/pat", "OPENAI_API_KEY=sk-secret"},
		BridgeSocket: "/run/user/1000/b.sock", BusAddress: "/run/agent-bus/user-pat.sock"}
	if got := launcherCommand(opts); !slices.Equal(got, []string{"/usr/bin/env", opts.Launcher}) {
		t.Fatalf("Codex launcher command = %q", got)
	}
	opts.Launcher, opts.SessionID = "/opt/agent-bus/launchers/ab-claude", "72300000-0000-4000-8000-000000000005"
	if got := launcherCommand(opts); !slices.Equal(got, []string{"/usr/bin/env", opts.Launcher, "--session-id", opts.SessionID}) {
		t.Fatalf("Claude launcher command = %q", got)
	}
	want := []string{"HOME=/home/pat", "OPENAI_API_KEY=sk-secret", "AGENT_BUS_ASK_AI_BRIDGE=/run/user/1000/b.sock", "AGENT_BUS_ADDR=/run/agent-bus/user-pat.sock"}
	if got := launcherEnv(opts); !slices.Equal(got, want) {
		t.Fatalf("launcher environment = %q, want %q", got, want)
	}
}

// A stand-in launcher: it writes its arguments, environment and directory,
// then waits like a session.
const fakeLauncher = `#!/bin/sh
{ printf '%s\n' "$@"; echo ---; env; echo ---; pwd; } > "$REPORT.tmp" && mv "$REPORT.tmp" "$REPORT"
sleep 30
`

func TestLauncherSessionRunsThePersonsLauncherInTmuxAndNeverAsRoot(t *testing.T) {
	tmux := unconfinedTmux(t)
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
	opts := LauncherOptions{Launcher: launcher, SessionID: session, Env: []string{"HOME=" + home, "PATH=/usr/bin:/bin", "REPORT=" + report, secret},
		BusAddress: filepath.Join(run, "user-pat.sock"), BridgeSocket: bridge, TmuxPath: tmux, TmuxSocket: filepath.Join(run, "tmux.sock"),
		TmuxSession: "launcher-test", WorkDir: home}
	hasOn := func(socket, name string) bool {
		return exec.Command(tmux, "-f", "/dev/null", "-S", socket, "has-session", "-t", "="+name).Run() == nil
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
		{"a relative launcher", "launcher requires an absolute", os.Geteuid(), func(o *LauncherOptions) { o.Launcher = "ab-claude" }},
		{"a path tmux would split", "launcher requires an absolute", os.Geteuid(), func(o *LauncherOptions) { o.Launcher = launcher + ";" }},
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
	if err := exec.Command(tmux, "-f", "/dev/null", "-S", opts.TmuxSocket, "kill-server").Run(); err != nil {
		t.Fatal(err)
	}

	process, err := launchLauncher(ctx, opts, os.Geteuid())
	if err != nil {
		t.Fatal(err)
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
	if args := strings.Split(parts[0], "\n"); !slices.Equal(args, []string{"--session-id", session}) {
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
	if err := process.Close(); err != nil {
		t.Fatal(err)
	}
	if has() {
		t.Error("the tmux session outlived its stop")
	}
}
