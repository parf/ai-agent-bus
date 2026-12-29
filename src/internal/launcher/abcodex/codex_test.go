package abcodex

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

func TestMain(m *testing.M) {
	if why := os.Getenv("AB_CODEX_FINDS"); why != "" { // the real one would find this machine's own bus
		findBus = func(func(string) string) (string, error) {
			if why == "none" {
				return "", fmt.Errorf("%w: no socket", launcher.ErrNoBus)
			}
			return "", errors.New(why)
		}
	}
	if os.Getenv("AB_CODEX_GO") != "" {
		if len(os.Args) > 1 && os.Getenv("CODEX_BIN") == os.Args[0] {
			panelProgram(os.Args[1:])
			os.Exit(0)
		}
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
		{"", "AGENT_BUS_ASK_AI_BRIDGE=", 1, "agent-bus: this shell belongs to Ask AI; start ab-codex in a terminal of your own\n"},
		{"-m x -3", "", 1, "agent-bus: -3 selects a Claude account and applies to ab-claude only\n"},
		{"exec", "", 1, "agent-bus: the launcher supports interactive start and resume; for this, start codex exec itself\n"},
		{"resume --fresh", "", 1, "agent-bus: --fresh starts a new session; it cannot be combined with a resume selector\n"},
		{"--fresh resume an-id", "", 1, "agent-bus: --fresh starts a new session; it cannot be combined with a resume selector\n"},
		{"-C nowhere", "", 1, "agent-bus: lstat " + home + "/nowhere: no such file or directory\n"},
		{"", "PATH=" + alone, 1, "agent-bus: there is no agent-bus on PATH\n"},
		{"--profile work", "", 1, "agent-bus: select profiles with CODEX_HOME before using the launcher\n"},
		{"", "HOME= CODEX_BIN=/nonexistent/codex", 1, "agent-bus: codex executable not found; install the runtime or set CODEX_BIN\n"}, // and not that HOME is missing
		{"--help", "", 0, launcher.Help("codex", own)},
	} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], strings.Fields(c.args)...)
		cmd.Dir = home
		cmd.Env = []string{"AB_CODEX_GO=1", "HOME=" + home, "PATH=" + home, "AGENT_BUS_ADDR=/nonexistent/agent-bus-test.sock"}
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

// Without a bus Codex gets what the launcher's own server rules out where there is one.
// A bus that is there and cannot be used ends the start.
func TestAStartWithoutABus(t *testing.T) {
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	const none = "agent-bus: bus is not configured; starting a plain runtime session\n"
	for _, c := range []struct {
		args, finds string
		code        int
		want        []string
	}{
		{"-p work --worktree --remote ws://x -- hi", "none", 7, []string{none, "<resume><--last>", "<-p><work><--worktree><--remote><ws://x><--><hi>"}},
		{"-m x", "none HOME=", 7, []string{none, "home " + account.HomeDir + "\n"}}, // Codex and its tools have one too
		{"--take-over", "none", 7, []string{none, "--take-over does nothing: a plain session has no name\n"}},
		{"exec x", "none", 1, []string{"agent-bus: the launcher supports interactive start and resume; for this, start codex exec itself\n"}},
		{"-p work", "connection refused", 1, []string{"agent-bus: connection refused\n"}},
	} {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, "codex"), []byte("#!/bin/sh\necho home $HOME\nprintf '<%s>' \"$@\"\nexit 7\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), os.Args[0], strings.Fields(c.args)...)
		cmd.Dir = home
		finds, unset, _ := strings.Cut(c.finds, " HOME")
		cmd.Env = []string{"AB_CODEX_GO=1", "AB_CODEX_FINDS=" + finds, "HOME=" + home, "PATH=" + home}
		if unset != "" {
			cmd.Env = append(cmd.Env, "HOME=")
		}
		text, _ := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != c.code || strings.Contains(string(text), "<resume>") != (c.code == 7) {
			t.Errorf("%q: %d, %s", c.args, code, text)
		}
		for _, want := range c.want {
			if !strings.Contains(string(text), want) {
				t.Errorf("%q does not say %q: %s", c.args, want, text)
			}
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
