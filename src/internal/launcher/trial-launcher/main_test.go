package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("TRIAL_LAUNCHER") != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A flag is never a name: with one it would look for a bus.
func TestAFlagIsNoName(t *testing.T) {
	for _, args := range []string{"--help", "--version", "-h", "--take-over", "", "#claude/x --help", "#claude/x --take-over --version"} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], strings.Fields(args)...)
		cmd.Env = []string{"TRIAL_LAUNCHER=1", "HOME=/nonexistent", "AGENT_BUS_ADDR=/nonexistent/agent-bus-test.sock"}
		text, _ := cmd.CombinedOutput()
		if cmd.ProcessState.ExitCode() != 2 || !strings.HasPrefix(string(text), "usage: trial-launcher <name>") {
			t.Errorf("%q: %d, %s", args, cmd.ProcessState.ExitCode(), text)
		}
	}
}
