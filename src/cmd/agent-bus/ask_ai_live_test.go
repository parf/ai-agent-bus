package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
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
	set()
	if err := sessionFor("cli"); err != nil {
		t.Fatal(err)
	}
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

// agent-bus cli refuses an address that is not the login's own socket, and a
// bus that knows the caller under another name. In a session's shell neither
// refusal says what to drop or type to act as the User.
func TestAskAICLIInASessionsShellSaysWhoseCommandItIs(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("NOT TESTED: on macOS the command asks for its tmux first")
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getuid() == 0 {
		t.Skip("NOT TESTED: root has no Ask AI")
	}
	// A short path, for BSD's sun_path limit.
	dir, err := os.MkdirTemp("/tmp", "ab-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "user-x.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	bus := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/identity" {
			w.Write([]byte(`{"protocol":1,"protocol_min":1}`))
			return
		}
		w.Write([]byte(`{"you":"somebody-else"}`))
	}))
	bus.Listener.Close()
	bus.Listener = listener
	bus.Start()
	t.Cleanup(bus.Close)
	const theirs = "agent-bus cli is for your User, in a terminal of their own.\n"
	identity := "Bus identity somebody-else from AGENT_BUS_ADDR=" + socket + " is not your login " + me.Username
	for _, c := range []struct{ why, addr, outside, inside string }{
		{"not the login's socket", "http://127.0.0.1:1", "Ask AI requires your local account socket.\nRun agent-bus cli on your runner host as its owner, without a token, session file or address override.\n" + askai.RunnerSetupURL + "\n", theirs},
		{"another name", socket, identity + "; run agent-bus cli in a plain terminal, or: env -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_TOKEN -u AGENT_BUS_ADDR agent-bus cli\n" + askai.RunnerLoginMismatch + "\n", identity + ". " + theirs},
	} {
		if out, err := cliRun(t, map[string]string{"AGENT_BUS_ADDR": c.addr}, "cli"); err == nil || out != c.outside {
			t.Errorf("%s, in a shell of one's own: %v\n%s", c.why, err, out)
		}
		out, err := cliRun(t, map[string]string{"AGENT_BUS_ADDR": c.addr, "AGENT_BUS_SESSION_FILE": filepath.Join(dir, "bus-env.json"), "AGENT_BUS_TOKEN": "session-token"}, "cli")
		if err == nil || out != c.inside {
			t.Errorf("%s, in a session's shell: %v\n%s", c.why, err, out)
		}
		printsNoWayOut(t, out)
	}
}
