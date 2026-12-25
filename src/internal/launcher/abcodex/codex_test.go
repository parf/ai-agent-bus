package abcodex

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

func TestMain(m *testing.M) {
	if os.Getenv("AB_CODEX_GO") != "" {
		os.Exit(Main(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// What it cannot do is said before a server runs or anything is asked: the bus
// is nowhere here, and no lock stays.
func TestWhatItRefuses(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"codex", "agent-bus"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("#!/bin/sh\necho it ran\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	alone := filepath.Join(home, "alone") // without agent-bus
	if err := errors.Join(os.Mkdir(alone, 0o700), os.Symlink(filepath.Join(home, "codex"), filepath.Join(alone, "codex"))); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args, env string
		code      int
		want      string
	}{
		{"", "AGENT_BUS_ASK_AI_BRIDGE=", 1, "agent-bus: Ask AI needs the launcher before this one: start it with AB_LAUNCHER=old\n"},
		{"-m x -3", "", 1, "agent-bus: -3 selects a Claude account and applies to ab-claude only\n"},
		{"exec", "", 1, "agent-bus: the launcher supports interactive start and resume\n"},
		{"resume --fresh", "", 1, "agent-bus: --fresh starts a new session; it cannot be combined with a resume selector\n"},
		{"--fresh resume an-id", "", 1, "agent-bus: --fresh starts a new session; it cannot be combined with a resume selector\n"},
		{"-C nowhere", "", 1, "agent-bus: lstat " + home + "/nowhere: no such file or directory\n"},
		{"", "PATH=" + alone, 1, "agent-bus: there is no agent-bus on PATH; AB_LAUNCHER=old ab-codex starts without it\n"},
		{"--help", "", 0, launcher.Help("codex", own)},
	} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], strings.Fields(c.args)...)
		cmd.Dir = home
		cmd.Env = []string{"AB_CODEX_GO=1", "HOME=" + home, "PATH=" + home, "AGENT_BUS_ADDR=/nonexistent/agent-bus-test.sock", c.env}
		text, _ := cmd.CombinedOutput()
		if cmd.ProcessState.ExitCode() != c.code || string(text) != c.want {
			t.Errorf("%q %s: %d, %s", c.args, c.env, cmd.ProcessState.ExitCode(), text)
		}
		if locks, _ := filepath.Glob(filepath.Join(home, ".local/state/agent-bus/sessions/*.lock")); len(locks) != 0 {
			t.Errorf("%q leaves %q", c.args, locks)
		}
	}
}

// -2 is Codex's second account, beside the home in force. Behind "--" it is nothing.
func TestSecondAccount(t *testing.T) {
	for _, c := range []struct{ set, args, want, left string }{
		{"", "-m x -- -2", "", "-m x -- -2"},
		{"", "-2 -m x -- go -2", "/h/.codex2", "-m x -- go -2"},
		{"/own/", "-m -2 x", "/h/own2", "-m x"},
	} {
		home := t.TempDir()
		if c.set != "" {
			c.set = home + c.set
		}
		t.Setenv("CODEX_HOME", c.set)
		said := ""
		args, err := account(home, strings.Fields(c.args), func(line string) { said += line })
		want := c.set
		if c.want != "" {
			want = home + strings.TrimPrefix(c.want, "/h")
			if said != "account 2: "+want {
				t.Errorf("%q: it says %q", c.args, said)
			}
			if info, err := os.Stat(want); err != nil || info.Mode().Perm() != 0o700 {
				t.Errorf("%s: %v, %v", want, info, err)
			}
		}
		if got := os.Getenv("CODEX_HOME"); err != nil || got != want || strings.Join(args, " ") != c.left {
			t.Errorf("%q: %q with %q, %v", c.args, args, got, err)
		}
	}
}
