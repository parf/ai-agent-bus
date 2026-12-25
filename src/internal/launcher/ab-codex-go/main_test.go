package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("AB_CODEX_GO") != "" {
		main()
		os.Exit(0)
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
	for _, c := range []struct {
		args, env string
		code      int
		want      string
	}{
		{"--restart", "", 1, "agent-bus: ab-codex-go has no --restart yet; use ab-codex\n"},
		{"--restart=5 x", "", 1, "agent-bus: ab-codex-go has no --restart yet; use ab-codex\n"},
		{"", "AGENT_BUS_ASK_AI_BRIDGE=", 1, "agent-bus: ab-codex-go cannot start Ask AI yet; use ab-codex\n"},
		{"exec", "", 1, "agent-bus: the launcher supports interactive start and resume\n"},
		{"resume --fresh", "", 1, "agent-bus: --fresh starts a new session; it cannot be combined with a resume selector\n"},
		{"--fresh resume an-id", "", 1, "agent-bus: --fresh starts a new session; it cannot be combined with a resume selector\n"},
		{"-C nowhere", "", 1, "agent-bus: lstat " + home + "/nowhere: no such file or directory\n"},
		{"--help", "", 0, help},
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

// -2 is Codex's second account, beside the home in force, and nothing behind "--".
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
		args, err := second(home, strings.Fields(c.args))
		want := c.set
		if c.want != "" {
			want = home + strings.TrimPrefix(c.want, "/h")
			if info, err := os.Stat(want); err != nil || info.Mode().Perm() != 0o700 {
				t.Errorf("%s: %v, %v", want, info, err)
			}
		}
		if got := os.Getenv("CODEX_HOME"); err != nil || got != want || strings.Join(args, " ") != c.left {
			t.Errorf("%q: %q with %q, %v", c.args, args, got, err)
		}
	}
}
