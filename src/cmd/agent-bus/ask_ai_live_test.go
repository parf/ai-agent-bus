package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/askai"
)

// agent-bus cli attaches to a live session as it is: live is true only for
// the person's session, by its exact dotted name, on the recorded server.
func TestAskAICLISeesALiveSessionByItsExactName(t *testing.T) {
	if _, err := os.Stat("/usr/bin/tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	// Socket fixtures cannot inherit TMPDIR: deep checkouts exceed sun_path.
	dir, err := os.MkdirTemp("/tmp", "ab-go-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	own := filepath.Join(dir, "tmux-0123abcd.sock")
	fixed := filepath.Join(dir, "tmux.sock")
	name := askai.SessionName("alice", "parf.us")
	terminal := askAITerminal{tmux: "/usr/bin/tmux", socket: fixed, session: name}
	if terminal.live(dir) {
		t.Fatal("no recorded server, yet a live session")
	}
	tmux := func(args ...string) error {
		return exec.Command("/usr/bin/tmux", append([]string{"-f", "/dev/null", "-S", own}, args...)...).Run()
	}
	if err := tmux("new-session", "-d", "-s", askai.SessionName("bob", "parf.us"), "sleep", "30"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tmux("kill-server") })
	if err := os.Symlink(own, fixed); err != nil {
		t.Fatal(err)
	}
	if terminal.live(dir) {
		t.Fatal("another person's session was taken for this one")
	}
	if err := tmux("new-session", "-d", "-s", name, "sleep", "30"); err != nil {
		t.Fatal(err)
	}
	if !terminal.live(dir) {
		t.Fatal("the live session was not seen, so cli would start another")
	}
}

// cli speaks of its own action, never the panel's Start again.
func TestAskAICLIWordsThePanelsStartAgainAsItsOwn(t *testing.T) {
	for _, in := range []string{
		"Your Claude Code session did not connect to Ask AI within 30s. See it with: tmux … — then select Start again.",
		"The Ask AI session closed. Select Start or Start again in the Ask AI panel.",
		"Ask AI could not start your session: an Ask AI session is already running; Start again ends it",
	} {
		if got := cliWords(in); strings.Contains(got, "Start again") || !strings.Contains(got, "agent-bus cli") {
			t.Errorf("cli says %q", got)
		}
	}
}
