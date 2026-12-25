package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("AB_OPENCODE_GO") != "" {
		main()
		os.Exit(0)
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
	for _, c := range []struct {
		args, env string
		code      int
		want      string
	}{
		{"--restart", "", 1, "agent-bus: ab-opencode-go has no --restart yet; use ab-opencode\n"},
		{"--restart=5 x", "", 1, "agent-bus: ab-opencode-go has no --restart yet; use ab-opencode\n"},
		{"", "AGENT_BUS_ASK_AI_BRIDGE=", 1, "agent-bus: ab-opencode-go cannot start Ask AI yet; use ab-opencode\n"},
		{"-m x -3", "", 1, "agent-bus: -3 selects another account, which OpenCode does not have\n"},
		{"serve", "", 1, "agent-bus: the launcher starts and owns the server; give it interactive arguments only\n"},
		{"-c --fresh", "", 1, "agent-bus: --fresh starts a new session; it cannot be combined with a resume selector\n"},
		{"--fresh -s ses_1", "", 1, "agent-bus: --fresh starts a new session; it cannot be combined with a resume selector\n"},
		{"--dir nowhere", "", 1, "agent-bus: lstat " + home + "/nowhere: no such file or directory\n"},
		{"--help", "", 0, help},
	} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], strings.Fields(c.args)...)
		cmd.Dir = home
		cmd.Env = []string{"AB_OPENCODE_GO=1", "HOME=" + home, "PATH=" + home, "AGENT_BUS_ADDR=/nonexistent/agent-bus-test.sock", c.env}
		text, _ := cmd.CombinedOutput()
		if cmd.ProcessState.ExitCode() != c.code || string(text) != c.want {
			t.Errorf("%q %s: %d, %s", c.args, c.env, cmd.ProcessState.ExitCode(), text)
		}
		if locks, _ := filepath.Glob(filepath.Join(home, ".local/state/agent-bus/sessions/*.lock")); len(locks) != 0 {
			t.Errorf("%q leaves %q", c.args, locks)
		}
	}
}
