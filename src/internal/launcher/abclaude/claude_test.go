package abclaude

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/launcher"
	"github.com/parf/ai-agent-bus/internal/version"
)

func TestMain(m *testing.M) {
	if why := os.Getenv("AB_CLAUDE_FINDS"); why != "" { // the real one would find this machine's own bus
		findBus = func(func(string) string) (string, error) {
			if why == "none" {
				return "", fmt.Errorf("%w: no socket", launcher.ErrNoBus)
			}
			return "", errors.New(why)
		}
	}
	if os.Getenv("AB_CLAUDE_GO") != "" {
		os.Exit(Main(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// Claude runs alone only on a machine without a bus, in the account that is asked for.
func TestAStartWithoutABus(t *testing.T) {
	for _, c := range []struct {
		args, finds string
		code        int
		want        []string
	}{
		{"-3 --model x -- hi", "none", 7, []string{"account 3: ~/.claude3\n", "starting a plain runtime session\n", "home ~/.claude3\n", "<--model><x>", "<--><hi>"}},
		{"--fresh", "none", 1, []string{"--fresh starts a named session, and the bus is not configured\n"}},
		{"", "connection refused", 1, []string{"agent-bus: connection refused\n"}},
	} {
		home, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "claude"), []byte("#!/bin/sh\necho home $CLAUDE_CONFIG_DIR\nprintf '<%s>' \"$@\"\nexit 7\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), os.Args[0], strings.Fields(c.args)...)
		cmd.Dir = home
		cmd.Env = []string{"AB_CLAUDE_GO=1", "AB_CLAUDE_FINDS=" + c.finds, "HOME=" + home, "PATH=" + home}
		text, _ := cmd.CombinedOutput()
		said := strings.ReplaceAll(string(text), home, "~")
		if code := cmd.ProcessState.ExitCode(); code != c.code || (code == 7) != strings.Contains(said, "home ~") {
			t.Errorf("%q: %d, %s", c.args, code, said)
		}
		for _, want := range c.want {
			if !strings.Contains(said, want) {
				t.Errorf("%q does not say %q: %s", c.args, want, said)
			}
		}
	}
}

// What it cannot do is said before anything is asked or written: the bus is
// nowhere here, and the state directory stays empty.
func TestWhatItCannotDoYet(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "claude"), []byte("#!/bin/sh\necho Claude ran\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "agent-bus"), []byte("#!/bin/sh\necho "+version.String+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	const noBus = "agent-bus: Get \"http://unix/identity\": no daemon found at /nonexistent/agent-bus-test.sock: dial unix /nonexistent/agent-bus-test.sock: connect: no such file or directory\n"
	for _, c := range []struct {
		args, env string
		code      int
		want      string
	}{
		{"-2 -3", "", 1, "agent-bus: select one account at a time\n"},
		{"", "AGENT_BUS_ASK_AI_BRIDGE=", 1, "agent-bus: this shell belongs to Ask AI; start ab-claude in a terminal of your own\n"},
		{"", "", 1, noBus},
		{"", "CLAUDE_BIN=/nonexistent/claude", 1, "agent-bus: claude executable not found; install the runtime or set CLAUDE_BIN\n"},
		{"", "HOME= CLAUDE_BIN=/nonexistent/claude", 1, "agent-bus: claude executable not found; install the runtime or set CLAUDE_BIN\n"}, // and not that HOME is missing
		{"", "PATH=/nonexistent", 1, "agent-bus: claude executable not found; install the runtime or set CLAUDE_BIN\n"},
		{"--help", "", 0, help},
		{"x -h", "", 0, help},
	} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], strings.Fields(c.args)...)
		cmd.Env = []string{"AB_CLAUDE_GO=1", "HOME=" + home, "PATH=" + home, "AGENT_BUS_ADDR=/nonexistent/agent-bus-test.sock"}
		cmd.Env = append(cmd.Env, strings.Fields(c.env)...)
		text, _ := cmd.CombinedOutput()
		if cmd.ProcessState.ExitCode() != c.code || string(text) != c.want {
			t.Errorf("%q %s: %d, %s", c.args, c.env, cmd.ProcessState.ExitCode(), text)
		}
		if locks, _ := filepath.Glob(filepath.Join(home, ".local/state/agent-bus/sessions/*.lock")); len(locks) != 0 {
			t.Errorf("%q leaves %q", c.args, locks)
		}
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "--", "-3", "--help")
	cmd.Env = []string{"AB_CLAUDE_GO=1", "HOME=" + home, "PATH=" + home, "AGENT_BUS_ADDR=/nonexistent/agent-bus-test.sock"}
	if text, _ := cmd.CombinedOutput(); !strings.Contains(string(text), "no daemon found at /nonexistent") {
		t.Errorf("flags in a prompt: %s", text)
	}
}
