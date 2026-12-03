//go:build linux || darwin

package askaiexec

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLauncherCommandRunsOnlyTheLauncherWithTheBridge(t *testing.T) {
	opts := LauncherOptions{Launcher: "/opt/agent-bus/launchers/ab-codex", Env: []string{"HOME=/home/pat", "PATH=/usr/bin"}, BridgeSocket: "/run/user/1000/b.sock"}
	want := []string{"/usr/bin/env", "-i", "HOME=/home/pat", "PATH=/usr/bin", "AGENT_BUS_ASK_AI_BRIDGE=/run/user/1000/b.sock", "/opt/agent-bus/launchers/ab-codex"}
	if got := launcherCommand(opts); !slices.Equal(got, want) {
		t.Fatalf("Codex launcher command = %q, want %q", got, want)
	}
	opts.Launcher, opts.SessionID = "/opt/agent-bus/launchers/ab-claude", "72300000-0000-4000-8000-000000000005"
	want = append(append(want[:len(want)-1:len(want)-1], opts.Launcher), "--session-id", opts.SessionID)
	if got := launcherCommand(opts); !slices.Equal(got, want) {
		t.Fatalf("Claude launcher command = %q, want %q", got, want)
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
	launcher, report := filepath.Join(dir, "ab-claude"), filepath.Join(dir, "report")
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
	opts := LauncherOptions{Launcher: launcher, SessionID: session, Env: []string{"HOME=" + home, "PATH=/usr/bin:/bin", "REPORT=" + report},
		BridgeSocket: bridge, TmuxPath: tmux, TmuxSocket: filepath.Join(run, "tmux.sock"), TmuxSession: "launcher-test", WorkDir: home}
	has := func() bool {
		return exec.Command(tmux, "-f", "/dev/null", "-S", opts.TmuxSocket, "has-session", "-t", "="+opts.TmuxSession).Run() == nil
	}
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
	for _, want := range []string{"AGENT_BUS_ASK_AI_BRIDGE=" + bridge, "HOME=" + home, "REPORT=" + report} {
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
	if err := process.Close(); err != nil {
		t.Fatal(err)
	}
	if has() {
		t.Error("the tmux session outlived its stop")
	}
}
