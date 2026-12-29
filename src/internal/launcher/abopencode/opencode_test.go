package abopencode

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

func TestMain(m *testing.M) {
	if os.Getenv("AB_OPENCODE_GO") == "ask" && len(os.Args) > 1 {
		os.Exit(standIn(os.Args[1:]))
	}
	if os.Getenv("AB_OPENCODE_GO") != "" {
		os.Exit(Main(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// What it cannot do is said before a server runs or anything is asked: the bus
// is nowhere here, and no lock stays.
func TestWhatItRefuses(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"opencode", "agent-bus"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("#!/bin/sh\necho it ran\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	alone := filepath.Join(home, "alone") // without agent-bus
	if err := errors.Join(os.Mkdir(alone, 0o700), os.Symlink(filepath.Join(home, "opencode"), filepath.Join(alone, "opencode"))); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args, env string
		code      int
		want      string
	}{
		{"--restart=0", "", 1, "agent-bus: --restart expects positive seconds or minutes, e.g. --restart=10 or --restart=2m\n"},
		{"", "AGENT_BUS_ASK_AI_BRIDGE=", 1, "agent-bus: this shell belongs to Ask AI; start ab-opencode in a terminal of your own\n"},
		{"-m x -3", "", 1, "agent-bus: -3 selects another account, which OpenCode does not have\n"},
		{"serve", "", 1, "agent-bus: the launcher starts and owns the server; give it interactive arguments only\n"},
		{"-c --fresh", "", 1, "agent-bus: --fresh starts a new session; it cannot be combined with a resume selector\n"},
		{"--fresh -s ses_1", "", 1, "agent-bus: --fresh starts a new session; it cannot be combined with a resume selector\n"},
		{"--dir nowhere", "", 1, "agent-bus: lstat " + home + "/nowhere: no such file or directory\n"},
		{"", "PATH=" + alone, 1, "agent-bus: there is no agent-bus on PATH\n"},
		{"--fork", "", 1, "agent-bus: a forked session cannot be bound by the launcher; start or resume one\n"},
		{"", "HOME= OPENCODE_BIN=/nonexistent/opencode", 1, "agent-bus: opencode executable not found; install the runtime or set OPENCODE_BIN\n"}, // and not that HOME is missing
		{"--help", "", 0, launcher.Help("opencode", "")},
	} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], strings.Fields(c.args)...)
		cmd.Dir = home
		cmd.Env = []string{"AB_OPENCODE_GO=1", "HOME=" + home, "PATH=" + home, "AGENT_BUS_ADDR=/nonexistent/agent-bus-test.sock"}
		cmd.Env = append(cmd.Env, strings.Fields(c.env)...)
		text, _ := cmd.CombinedOutput()
		if cmd.ProcessState.ExitCode() != c.code || string(text) != c.want {
			t.Errorf("%q %s: %d, %s", c.args, c.env, cmd.ProcessState.ExitCode(), text)
		}
		if locks, _ := filepath.Glob(filepath.Join(home, ".local/state/agent-bus/sessions/*.lock")); len(locks) != 0 {
			t.Errorf("%q leaves %q", c.args, locks)
		}
	}
}

// Where no bus is to be found: FindBus itself is not asked here, since it may see this machine's.
func TestPlain(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.MkdirAll(filepath.Join(root, "a/b"), 0o700), os.Symlink(filepath.Join(root, "a/b"), filepath.Join(root, "link"))); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(root, "link")) // and PWD names the link
	start, err := plain("/bin/opencode", []string{"--dir", "..", "--restart=3", "-m", "x", "--", "hello"})
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := start.Command(nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cmd.Args[1:], " "); got != "--continue -m x -- hello" || cmd.Dir != filepath.Join(root, "a") || start.Cwd != cmd.Dir || start.Options.Restart != 3*time.Second {
		t.Errorf("%s in %s, %+v", got, cmd.Dir, start)
	}
	// What the launcher's own server rules out where there is a bus.
	if start, err = plain("/bin/opencode", []string{"--server", "http://x"}); err != nil {
		t.Fatal(err)
	}
	if cmd, err = start.Command(nil, true); err != nil || strings.Join(cmd.Args[1:], " ") != "--continue --server http://x" {
		t.Errorf("%v, %v", cmd, err)
	}
}
