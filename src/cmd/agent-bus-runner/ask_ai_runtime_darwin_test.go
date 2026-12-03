package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/askai"
)

// The Mac's own parts, for real: the private temp directory, tmux, the
// LOCAL_PEERCRED check and the unconfined launch. Only Claude is a stand-in,
// so no sign-in, model or channel policy is involved. Run it on the Mac, with
// no Ask AI session open for this login: it uses the login's own socket.
func TestMacAskAISessionStartsStopsAndStartsAgain(t *testing.T) {
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	uid := os.Getuid()
	home := askAITestHome(t)
	fake := filepath.Join(home, ".local", "bin", "claude")
	if err := os.MkdirAll(filepath.Dir(fake), 0700); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
case "$1" in
auth) echo '{"loggedIn":true}' ;;
--version) echo '9.9.9 (stand-in)' ;;
--session-id)
	pwd > "$CLAUDE_CONFIG_DIR/started.cwd"
	exec /usr/bin/nc -U "$AGENT_BUS_ASK_AI_BRIDGE" ;;
esac
`
	if err := os.WriteFile(fake, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	base, err := api.DarwinUserTempDir(uid)
	if err != nil {
		t.Fatalf("the private temp directory was not admitted: %v", err)
	}
	tmux, err := askai.MacTmux(uid, os.Getenv("PATH"))
	if err != nil {
		t.Fatal(err)
	}
	socket := askai.TmuxSocketIn(base)
	has := func() bool {
		return exec.Command(tmux, "-f", "/dev/null", "-S", socket, "has-session", "-t", "="+askai.TmuxSession).Run() == nil
	}
	if has() {
		t.Fatal("an Ask AI session is already open for this login; close it before this test")
	}
	host := askAIMacParts(home)
	host.entry = func() (string, error) { return "/usr/bin/true", nil }
	state := filepath.Join(home, ".local", "state", "agent-bus-ask-ai")
	for round := 1; round <= 2; round++ {
		session, err := prepareMacAskAI(t.Context(), home, account.Username, uid, "", host)
		if err != nil {
			t.Fatalf("start %d: %v", round, err)
		}
		if !has() {
			t.Errorf("start %d: no session on %s for agent-bus cli to attach", round, socket)
		}
		work, _ := filepath.EvalSymlinks(filepath.Join(state, "work"))
		if cwd, err := os.ReadFile(filepath.Join(state, "claude", "started.cwd")); err != nil || strings.TrimSpace(string(cwd)) != work {
			t.Errorf("start %d: the session started in %q, want %s (%v)", round, cwd, work, err)
		}
		var saved struct {
			Projects map[string]struct {
				Trusted bool `json:"hasTrustDialogAccepted"`
			} `json:"projects"`
		}
		data, _ := os.ReadFile(filepath.Join(state, "claude", ".claude.json"))
		if json.Unmarshal(data, &saved) != nil || !saved.Projects[filepath.Join(state, "work")].Trusted {
			t.Errorf("start %d: trust is not on record for the working directory: %s", round, data)
		}
		session.Close()
		for end := time.Now().Add(5 * time.Second); has(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("stop %d: the tmux session is still there", round)
			}
		}
		if entries, _ := filepath.Glob(filepath.Join(filepath.Dir(socket), "ch-*")); len(entries) != 0 {
			t.Errorf("stop %d: the bridge directory was left behind: %v", round, entries)
		}
	}
}
