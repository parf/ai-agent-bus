package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

// A runtime that has not trusted the work directory is refused before any
// terminal starts, with how to trust it; a trusted one starts.
func TestAskAIRefusesARuntimeThatDoesNotTrustItsWorkDirectory(t *testing.T) {
	askAITrustCheck = askAIRuntimeTrusts
	defer func() { askAITrustCheck = func(string, []string, string) error { return nil } }()
	base := shortAskAIBase(t)
	home := filepath.Join(base, "h")
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	uid := os.Geteuid()
	peer := func(*net.UnixConn) (int, error) { return uid, nil }
	for _, tc := range []struct {
		runtime, tool, trusted, untrusted, file string
	}{
		{"claude", "claude", `{"projects":{"` + filepath.Dir(home) + `":{"hasTrustDialogAccepted":true}}}`, `{"projects":{"` + home + `":{"hasTrustDialogAccepted":false}}}`, ".claude.json"},
	} {
		t.Run(tc.runtime, func(t *testing.T) {
			launched := 0
			launch := func(context.Context, askaiexec.LauncherOptions) (askAIProcess, error) {
				launched++
				return nil, errors.New("launched")
			}
			start := func(config string) error {
				if err := os.WriteFile(filepath.Join(home, tc.file), []byte(config), 0o600); err != nil {
					t.Fatal(err)
				}
				place := askAIPlace{base: base, job: "tr-", bridge: "c.sock", tmux: "/nonexistent/tmux"}
				opts := askaiexec.LauncherOptions{Env: []string{"HOME=" + home, "CLAUDE_BIN=/opt/claude/claude"}, WorkDir: home}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_, err := launchLauncherAskAI(ctx, uid, place, tc.runtime, opts, launch, peer, signedIn)
				return err
			}
			var refusal *askai.Prerequisite
			err := start(tc.untrusted)
			want := "Ask AI needs " + tc.tool + " to trust " + home + " once: run `" + tc.tool + "` in " + home + " and accept, then retry."
			if !errors.As(err, &refusal) || refusal.Hint != want || launched != 0 {
				t.Fatalf("untrusted: err=%v launched=%d, want %q and no launch", err, launched, want)
			}
			if _, err := os.Stat(filepath.Join(base, "tmux")); err == nil {
				t.Fatal("a refused start made the terminal's directory")
			}
			if err := start(tc.trusted); launched != 1 || strings.Contains(fmt.Sprint(err), "to trust") {
				t.Fatalf("trusted: err=%v launched=%d, want the launch", err, launched)
			}
		})
	}
}

// Out of the box: a Claude that has never seen Ask AI's directory is set up
// to trust it and starts, with no hand step.
func TestAskAIStartSetsUpClaudeForItsWorkDirectory(t *testing.T) {
	askAITrustCheck, askAIClaudeReady = askAIRuntimeTrusts, askai.PrepareClaudeConfig
	defer func() {
		askAITrustCheck = func(string, []string, string) error { return nil }
		askAIClaudeReady = func([]string, string) error { return nil }
	}()
	base := shortAskAIBase(t)
	home := filepath.Join(base, "h")
	work := filepath.Join(home, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"projects":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	uid := os.Geteuid()
	launched := 0
	launch := func(context.Context, askaiexec.LauncherOptions) (askAIProcess, error) {
		launched++
		return nil, errors.New("launched")
	}
	peer := func(*net.UnixConn) (int, error) { return uid, nil }
	place := askAIPlace{base: base, job: "su-", bridge: "c.sock", tmux: "/nonexistent/tmux"}
	opts := askaiexec.LauncherOptions{Env: []string{"HOME=" + home, "CLAUDE_BIN=/opt/claude/claude"}, WorkDir: work}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := launchLauncherAskAI(ctx, uid, place, "claude", opts, launch, peer, signedIn)
	if launched != 1 || strings.Contains(fmt.Sprint(err), "to trust") {
		t.Fatalf("a fresh Claude was not set up to start: err=%v launched=%d", err, launched)
	}
}

func TestAskAIWorkDirIsAPrivateAgentBusFolderNotHome(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work, err := askAIWorkDir(home, os.Geteuid())
	if err != nil {
		t.Fatal(err)
	}
	if work != filepath.Join(home, ".local/state/agent-bus/ask-ai/work") {
		t.Fatalf("work dir = %s", work)
	}
	if info, err := os.Stat(work); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("work dir mode = %v, %v", info.Mode(), err)
	}
}

// A session that never connects (say, a question on its screen) is left
// running, and the failure ends with the exact command that shows it.
func TestAskAIStartThatDoesNotConnectNamesTheAttachCommandAndStays(t *testing.T) {
	defer func(was time.Duration) { askAILauncherConnect = was }(askAILauncherConnect)
	askAILauncherConnect = 200 * time.Millisecond
	base := shortAskAIBase(t)
	uid := os.Geteuid()
	place := askAIPlace{base: base, job: "nc-", bridge: "c.sock", tmux: "/nonexistent/tmux"}
	proc := &fakeLauncherProcess{done: make(chan struct{})}
	var launched context.Context
	launch := func(ctx context.Context, _ askaiexec.LauncherOptions) (askAIProcess, error) { launched = ctx; return proc, nil }
	peer := func(*net.UnixConn) (int, error) { return uid, nil }
	name := askai.SessionName("alice", "parf.us")
	opts := askaiexec.LauncherOptions{Env: []string{"CLAUDE_BIN=/opt/claude/claude"}, WorkDir: base, TmuxSession: name}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := launchLauncherAskAI(ctx, uid, place, "claude", opts, launch, peer, signedIn)
	var refusal *askai.Prerequisite
	want := askai.AttachCommand("/nonexistent/tmux", askai.TmuxSocketIn(base), name)
	if !errors.As(err, &refusal) || !strings.Contains(refusal.Hint, want) || strings.Contains(refusal.Hint, "once in a terminal") {
		t.Fatalf("hint = %v, want it to end with %s", err, want)
	}
	if proc.closed.Load() {
		t.Fatal("the session that did not connect was stopped, so the command shows nothing")
	}
	// The controller cancels a failed start's context: the kept session must outlive it.
	cancel()
	if launched == nil || launched.Err() != nil {
		t.Fatal("the kept session ends with the failed start's context")
	}
	proc.Close()
}

// A home made under umask 0002 leaves ~/.local/state/agent-bus group-writable.
// Ask AI still refuses it, and the refusal names the folder, its mode and the
// chmod that fixes it; it never changes the mode itself.
func TestAskAIRefusesAnOpenFolderNamingItsModeAndCure(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	open := filepath.Join(home, ".local/state/agent-bus")
	if err := os.MkdirAll(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o775); err != nil {
		t.Fatal(err)
	}
	_, err = askAIWorkDir(home, os.Geteuid())
	want := open + " has mode 0775; run: chmod go-w " + open
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v; want %q", err, want)
	}
	if info, err := os.Stat(open); err != nil || info.Mode().Perm() != 0o775 {
		t.Fatalf("the refusal changed the folder: %v, %v", info.Mode(), err)
	}
	if _, err := os.Lstat(filepath.Join(open, "ask-ai")); !os.IsNotExist(err) {
		t.Fatalf("a folder was made under the open one: %v", err)
	}
	// The private last folder says go-rwx: it must be closed to reading too.
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(open, "ask-ai/work")
	if err := os.MkdirAll(private, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(private, 0o750); err != nil {
		t.Fatal(err)
	}
	_, err = askAIWorkDir(home, os.Geteuid())
	want = private + " has mode 0750; run: chmod go-rwx " + private
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v; want %q", err, want)
	}
}

// The panel's answer for a refused state folder keeps the refusal's words.
func TestAskAIStateRefusalReachesThePanel(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0o700); err != nil { // whatever the umask
		t.Fatal(err)
	}
	open := filepath.Join(home, ".local")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o775); err != nil {
		t.Fatal(err)
	}
	_, err = askAIStateDir(home, os.Geteuid())
	var p *askai.Prerequisite
	if !errors.As(askAIStateUnavailable(err), &p) || !strings.Contains(p.Hint, askAIRuntimeReadError) || !strings.Contains(p.Hint, "run: chmod go-w "+open) {
		t.Fatalf("panel hint for %v: %+v", err, p)
	}
}
