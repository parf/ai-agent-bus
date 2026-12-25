package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/version"
)

func TestLauncherPassesArgumentsUntouched(t *testing.T) {
	var got []string
	launchers["trial"] = func(args []string) int { got = args; return 7 }
	defer delete(launchers, "trial")
	args := []string{"--help", "two words", "", "--addr=x", "--", "--version"}
	if code := runLauncher(append([]string{"trial"}, args...)); code != 7 || !slices.Equal(got, args) {
		t.Errorf("status %d, arguments %q", code, got)
	}
}

// Through the program itself, as an ab-* script starts it: nothing of agent-bus's own reads the arguments first.
func TestLauncherCommand(t *testing.T) {
	home := t.TempDir()
	run := func(args ...string) (string, int) {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSessionFileMainFixture$")
		cmd.Env = []string{"AB_SESSION_FILE_FIXTURE=1", "AB_SESSION_FILE_ARGS=" + strings.Join(append([]string{"launcher"}, args...), "\x1f"),
			"HOME=" + home, "PATH=" + home, "AGENT_BUS_ADDR=/nonexistent/agent-bus-test.sock"}
		text, _ := cmd.CombinedOutput()
		return string(text), cmd.ProcessState.ExitCode()
	}
	for name, says := range map[string]string{"claude": "Claude ran", "agent-bus": version.String} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("#!/bin/sh\necho "+says+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		args string
		code int
		want string
	}{
		{"claude --help", 0, "ab-claude: launch claude"},
		{"agy --help", 0, "ab-agy: launch agy"},
		{"agy --bind-this-session", 1, "this is no ab-agy session"},
		{"opencode --help", 0, "ab-opencode: launch opencode"},
		{"opencode -2", 1, "-2 selects another account, which OpenCode does not have"},
		{"claude x --version", 0, "build_info: "},
		{"claude -- --help", 1, "no daemon found at"},
		{"", 1, "launcher: name the runtime first: claude, codex, opencode or agy\n"},
		{"--help", 1, "launcher: name the runtime first"},
		{"gemini", 1, "launcher: name the runtime first"},
	} {
		if text, code := run(strings.Fields(c.args)...); code != c.code || !strings.Contains(text, c.want) {
			t.Errorf("%q: %d, %s", c.args, code, text)
		}
	}
	if runtime.GOOS == "linux" { // as another launcher looks at it, and without the prompt
		if err := os.WriteFile(filepath.Join(home, "agent-bus"), []byte("#!/bin/sh\n/usr/bin/tr '\\0' ' ' < /proc/$PPID/cmdline > \"$HOME/seen\"\necho "+version.String+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		run("claude", "--", "a secret")
		if seen, _ := os.ReadFile(filepath.Join(home, "seen")); !strings.HasPrefix(string(seen), "agent-bus launcher") || strings.Contains(string(seen), "secret") {
			t.Errorf("its command line is %q", seen)
		}
	}
	for runtime, start := range launchers {
		if start != nil {
			continue
		}
		want := "launcher: agent-bus cannot start " + runtime + " yet; use AB_LAUNCHER=old ab-" + runtime + "\n"
		if text, code := run(runtime, "--help"); code != 1 || text != want {
			t.Errorf("%s: %d, %s", runtime, code, text)
		}
	}
}

// A script may start agent-bus by default only for a runtime that it can start.
func TestLauncherScriptsDefaultToOneThatIsThere(t *testing.T) {
	for runtime, start := range launchers {
		text, err := os.ReadFile("../../launchers/ab-" + runtime)
		if err != nil {
			t.Fatal(err)
		}
		set := regexp.MustCompile(`(?m)^AB_LAUNCHER_DEFAULT=(old|new)\b`).FindAllStringSubmatch(string(text), -1)
		if len(set) != 1 || set[0][1] == "new" && start == nil {
			t.Errorf("ab-%s: default %q, in the table: %t", runtime, set, start != nil)
		}
	}
}
