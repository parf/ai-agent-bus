package main

import (
	"errors"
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
	if err := tmux("new-session", "-d", "-s", askai.TmuxSessionName(askai.SessionName("bob", "parf.us")), "sleep", "30"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tmux("kill-server") })
	if err := os.Symlink(own, fixed); err != nil {
		t.Fatal(err)
	}
	if terminal.live(dir) {
		t.Fatal("another person's session was taken for this one")
	}
	// The runner starts it under the bus name's tmux form (J216).
	if err := tmux("new-session", "-d", "-s", askai.TmuxSessionName(name), "sleep", "30"); err != nil {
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

// T-101: run inside an AI session, agent-bus cli drops the session's
// identity and uses the login's own socket; any other verb keeps it.
func TestAskAICLIIgnoresTheAISessionsIdentity(t *testing.T) {
	file := filepath.Join(t.TempDir(), "session.json")
	if err := os.WriteFile(file, []byte(`{"AGENT_BUS_TOKEN":"session-token","AGENT_BUS_NAME":"#ab-ceo2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	set := func() {
		t.Setenv("AGENT_BUS_SESSION_FILE", file)
		t.Setenv("AGENT_BUS_TOKEN", "session-token")
		t.Setenv("AGENT_BUS_NAME", "#ab-ceo2")
		t.Setenv("AGENT_BUS_ADDR", "")
		os.Unsetenv("AGENT_BUS_ADDR")
	}
	t.Cleanup(func() { droppedSession = false })
	t.Setenv("AGENT_BUS_SESSION_FILE", "")
	if err := sessionFor("cli"); err != nil {
		t.Fatal(err)
	}
	mismatch := errors.New("the names differ")
	outside := notYourLogin("bob", "alice", mismatch)
	if want := "Bus identity bob from " + identitySource() + " is not your login alice; run agent-bus cli in a plain terminal, or: env -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_TOKEN -u AGENT_BUS_ADDR agent-bus cli\nthe names differ"; outside.Error() != want || !errors.Is(outside, mismatch) {
		t.Errorf("in a shell of one's own cli refuses with %q", outside)
	}
	set()
	if err := sessionFor("cli"); err != nil {
		t.Fatal(err)
	}
	inside := notYourLogin("bob", "alice", mismatch).Error()
	if want := "Bus identity bob from " + identitySource() + " is not your login alice. agent-bus cli is for your User, in a terminal of their own."; inside != want {
		t.Errorf("in a session's shell cli refuses with %q", inside)
	}
	printsNoWayOut(t, inside)
	for _, key := range []string{"AGENT_BUS_SESSION_FILE", "AGENT_BUS_TOKEN", "AGENT_BUS_NAME"} {
		if v, ok := os.LookupEnv(key); ok {
			t.Errorf("cli kept the session's %s=%q", key, v)
		}
	}
	set()
	if err := sessionFor("send"); err != nil || os.Getenv("AGENT_BUS_TOKEN") != "session-token" {
		t.Fatalf("another verb lost the session's identity: %v", err)
	}
}
