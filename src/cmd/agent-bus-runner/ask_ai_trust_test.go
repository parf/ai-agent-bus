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
		{"codex", "codex", "model = \"x\"\n[projects.\"" + home + "\"]\ntrust_level = \"trusted\"\n", "[projects.\"" + home + "\"]\ntrust_level = \"untrusted\"\n", ".codex/config.toml"},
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

func TestCodexTrustReadsOnlyItsOwnProjectTable(t *testing.T) {
	read := func(body string) func(string) ([]byte, error) {
		return func(string) ([]byte, error) { return []byte(body), nil }
	}
	env := []string{"HOME=/Users/alice"}
	for body, want := range map[string]bool{
		"[projects.'/Users/alice']\ntrust_level = 'trusted' # ok\n":         true,
		"[projects.\"/Users/alice/x\"]\ntrust_level = \"trusted\"\n":        false,
		"[projects.\"/Users/alice\"]\n[other]\ntrust_level = \"trusted\"\n": false,
		"trust_level = \"trusted\"\n":                                       false,
	} {
		if got := codexTrusts(env, "/Users/alice", read(body)); got != want {
			t.Fatalf("%q: trusted=%v, want %v", body, got, want)
		}
	}
	if !strings.Contains(askAILauncherName("codex"), "Codex") {
		t.Fatal(askAILauncherName("codex"))
	}
}
