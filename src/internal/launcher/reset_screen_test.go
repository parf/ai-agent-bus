package launcher

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/version"
	"regexp"
	"strconv"
)

// session is the running session's own file.
func (s *screen) session() map[string]string {
	s.o.t.Helper()
	files, _ := filepath.Glob(filepath.Join(s.o.dir, "runs/*/bus-env.json"))
	if len(files) != 1 {
		s.o.t.Fatal("sessions:", files)
	}
	return fileEnv(s.o.t, files[0])
}

// ask posts to the session's launcher, as its bus tools do.
func (s *screen) ask(body any) (int, string) {
	s.o.t.Helper()
	env, text := s.session(), new(bytes.Buffer)
	json.NewEncoder(text).Encode(body)
	req, _ := http.NewRequest(http.MethodPost, env["AGENT_BUS_CONTROL_ADDR"]+"/reset", text)
	req.Header.Set("Authorization", "Bearer "+env["AGENT_BUS_CONTROL_TOKEN"])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.o.t.Fatal(err)
	}
	defer resp.Body.Close()
	said, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(said)
}

// reset asks for one as ab_reset does, both steps.
func (s *screen) reset(reason string) {
	s.o.t.Helper()
	env := s.session()
	status, id := s.ask(map[string]string{"name": env["AGENT_BUS_NAME"], "proof": env["AGENT_BUS_RESET_PROOF"], "reason": reason})
	if status == 200 {
		status, id = s.ask(map[string]string{"commit": id})
	}
	if status != 204 {
		s.o.t.Fatal("not reset:", status, id)
	}
}

// again waits for another Claude than pid.
func (s *screen) again(pid int) int {
	s.o.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if now := s.pid("up"); now > 0 && now != pid {
			return now
		}
	}
	s.o.t.Fatal("no other Claude; the screen:", s.said())
	return 0
}

const withPrompt = `exec "$@" --model opus "first prompt" -- "second prompt"`

func TestAResetOnATerminal(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	s := o.open("go", "exec sleep 50", withPrompt)
	pid := s.up("up")
	if args := s.args(); !slices.Contains(args, "first prompt") || !slices.Contains(args, "second prompt") {
		t.Fatalf("the first start: %q", args)
	}
	ids := []string{s.session()["AGENT_BUS_SESSION_ID"]}
	for range 2 {
		s.reset("a new task")
		pid = s.again(pid)
		args, id := s.args(), s.session()["AGENT_BUS_SESSION_ID"]
		if args[0] != "--name="+mine {
			t.Errorf("the new conversation is not called %s: %q", mine, args)
		}
		args = args[1:]
		if slices.Contains(ids, id) || args[0] != "--session-id" || args[1] != id || slices.Contains(args[2:], "--session-id") {
			t.Errorf("after %q: %s, and Claude has %q", ids, id, args)
		}
		if slices.Contains(args, "--") || strings.Contains(strings.Join(args, " "), "prompt") || !slices.Contains(args, "opus") || !slices.Contains(args, "plugin:agent-bus@agent-bus-local") {
			t.Errorf("Claude has %q", args)
		}
		if o.bound(id) != mine {
			t.Error("the new conversation is bound to", o.bound(id))
		}
		s.says(mine + " reset (a new task): new session " + id + ", was " + ids[len(ids)-1])
		ids = append(ids, id)
	}
	s.cmd.Process.Signal(syscall.SIGTERM)
	if code := s.code(); code != 143 {
		t.Error("exit code", code)
	}
	s.left()
	if s.mode() != s.before {
		t.Error("the terminal reads otherwise than before")
	}
}

// server is what the stand-in for a server was asked, line by line.
func (s *screen) server() []string {
	text, _ := os.ReadFile(filepath.Join(s.home, "server"))
	return strings.Split(strings.TrimSpace(string(text)), "\n")
}

// A server that dies ends its session at once, whatever the launcher is at, and
// it is closed after the program and before the locks.
func TestASessionWithAServer(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		when, says string
		started    bool
		last       string
	}{
		{"never ready", "the server is not ready", false, "close"},
		{"open", "the server behind this session has stopped", false, "close"},
		{"run", "the server behind this session has stopped; start again in ", true, "close, the name still locked"},
		{"reset", "Claude did not start again: the server behind this session has stopped", true, "close, the name still locked"},
	} {
		t.Run(c.when, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t).whole(t)
			env := []string{"RUN_SERVER=" + c.when, "HTTPS_PROXY=http://127.0.0.1:1", "NO_PROXY=corp"}
			if !c.started {
				env = append(env, "AGENT_BUS_NAME=") // a name of its own, which it gives back
			}
			s := o.open("go", "exec sleep 50", "", env...)
			if c.when == "reset" {
				s.up("up")
				s.reset("")
			}
			if code := s.code(); code != 1 {
				t.Error("exit code", code)
			}
			s.says(c.says)
			s.left()
			if (s.pid("up") > 0) != c.started || s.alive() {
				t.Error("Claude started or still runs")
			}
			asked := s.server()
			if first := asked[0]; !strings.Contains(first, "AGENT_BUS_SESSION_FILE="+o.dir+"/runs/claude-") || !strings.Contains(first, "AGENT_BUS_ADDR="+o.URL) || !strings.Contains(first, "AGENT_BUS_LIGHT_RELEASE="+version.String) || !strings.Contains(first+" ", " NO_PROXY=corp,127.0.0.1,localhost,::1,127.0.0.0/8 ") || !strings.Contains(first, " no_proxy=corp,127.0.0.1,") || strings.Contains(first, o.token) {
				t.Error("the server was told", strings.ReplaceAll(first, o.token, "<the token>"))
			}
			if asked[len(asked)-1] != c.last {
				t.Errorf("the server was asked %q", asked)
			}
			if o.made() {
				t.Error("a name stays")
			}
		})
	}
	t.Run("Ctrl-C while it starts", func(t *testing.T) {
		t.Parallel()
		o := newOffice(t).whole(t)
		s := o.open("go", "exec sleep 50", "", "RUN_SERVER=slow")
		for end := time.Now().Add(20 * time.Second); !slices.Contains(s.server(), "waits") && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
		s.keys.Write([]byte{3})
		if code := s.code(); code != 130 {
			t.Error("exit code", code)
		}
		s.left()
		if asked := s.server(); asked[len(asked)-1] != "close" {
			t.Errorf("the server was asked %q", asked)
		}
	})
}

// A runtime may tell its conversation only once its program runs.
func TestAConversationKnownLate(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	s := o.open("go", "exec sleep 50", "", "RUN_SERVER=late")
	pid := s.up("up")
	for end := time.Now().Add(20 * time.Second); !slices.Contains(s.server(), "bound") && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if id := s.session()["AGENT_BUS_SESSION_ID"]; id != night || o.bound(night) != mine || !s.alive() || s.pid("up") != pid {
		t.Error("the session is of", id, "and", night, "is bound to", o.bound(night))
	}
	s.cmd.Process.Signal(syscall.SIGTERM)
	if code := s.code(); code != 143 {
		t.Error("exit code", code)
	}
	s.left()
}

// At the first start and after a reset the person hears that no bus tools came up,
// and the tab shows it.
func TestNobodyReadsOnATerminal(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	s := o.open("go", "exec sleep 50", "", "RUN_READERS=soon", "TERM=xterm")
	pid := s.up("up")
	s.says("🔇 mine")
	s.says("nobody reads " + mine)
	s.reset("")
	s.again(pid)
	for end := time.Now().Add(10 * time.Second); strings.Count(s.said(), "nobody reads "+mine) < 2 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if n := strings.Count(s.said(), "nobody reads "+mine); n != 2 {
		t.Error("said", n, "times:", s.said())
	}
	s.cmd.Process.Signal(syscall.SIGTERM)
	s.code()
	s.left()
}

// A program may clear the terminal's title as it ends, as OpenCode does: the next one
// starts under the launcher's again, after a reset and after a crash.
func TestTheTitleAfterAProgramThatClearsIt(t *testing.T) {
	t.Parallel()
	const program = `trap 'printf "\033]0;\007"; exit 3' TERM USR1; while :; do sleep 0.05; done`
	s := newOffice(t).whole(t).open("go", program, "", "TERM=xterm", "RUN_RESTART=1")
	titles := regexp.MustCompile("\x1b\\]0;[^\a]*\a")
	pid := s.up("up")
	for _, end := range []string{"a reset", "a crash"} {
		before := len(s.said())
		if end == "a reset" {
			s.reset("")
		} else {
			syscall.Kill(pid, syscall.SIGUSR1)
		}
		pid = s.again(pid)
		var got []string
		for end := time.Now().Add(5 * time.Second); (len(got) == 0 || got[len(got)-1] == "\x1b]0;\a") && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			got = titles.FindAllString(s.said()[before:], -1)
		}
		if !slices.Contains(got, "\x1b]0;\a") || got[len(got)-1] != "\x1b]0;✴️ mine\a" {
			t.Errorf("titles after %s: %q, want the launcher's last", end, got)
		}
	}
	s.cmd.Process.Signal(syscall.SIGTERM)
	s.code()
	s.left()
}

// When the new conversation cannot be made, the old one goes on, and the person
// is told so.
func TestAResetThatFails(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	s := o.open("go", `[ -e "$HOME/asked" ] || curl -s -H "Authorization: Bearer $AGENT_BUS_STATE_TOKEN" -d '{"hook_event_name":"Notification","notification_type":"permission_prompt"}' "$AGENT_BUS_CONTROL_ADDR/state"; echo > "$HOME/asked"; exec sleep 50`, withPrompt, "TERM=xterm")
	pid := s.up("up")
	s.says("❓ mine")
	old := s.session()["AGENT_BUS_SESSION_ID"]
	cwd, _ := os.Getwd()
	write(t, filepath.Join(ProjectDir(filepath.Join(s.home, ".claude"), cwd), old+".jsonl"), "{}\n")
	os.Chmod(o.dir, 0o500)
	defer os.Chmod(o.dir, 0o700)
	s.reset("")
	s.again(pid)
	os.Chmod(o.dir, 0o700)
	if args := s.args()[1:]; args[0] != "--resume" || args[1] != old || strings.Contains(strings.Join(args, " "), "prompt") {
		t.Errorf("Claude has %q", args)
	}
	s.says("resuming the previous session " + old + ", not a new one")
	s.says(normal + "\x1b]0;✴️ mine\a") // the question went with the old Claude
	if strings.Contains(s.said(), "new session "+old) || s.session()["AGENT_BUS_SESSION_ID"] != old {
		t.Error("it says:", s.said())
	}
	s.cmd.Process.Signal(syscall.SIGHUP)
	if code := s.code(); code != 129 {
		t.Error("exit code", code)
	}
	s.left()
}

// Claude quits by itself after the reset was accepted: that is the person's.
func TestAClaudeThatQuitsBeforeItsReset(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	s := o.open("go", "until [ -e \"$HOME/quit\" ]; do sleep 0.02; done; exit 0", "")
	s.up("up")
	s.reset("")
	write(t, filepath.Join(s.home, "quit"), "")
	if code := s.code(); code != 0 {
		t.Error("exit code", code)
	}
	s.says("quit before its reset; the reset is dropped")
	s.left()
}

// No Claude runs while the old conversation's bus tools let go of the name; each
// way to end the launcher ends it there too.
func TestTheEndDuringAReset(t *testing.T) {
	for how, code := range map[any]int{syscall.SIGHUP: 129, syscall.SIGTERM: 143, "Ctrl-C": 130} {
		t.Run(how2(how), func(t *testing.T) {
			t.Parallel()
			o := newOffice(t).whole(t)
			s := o.open("go", "exec sleep 50", "")
			pid := s.up("up")
			reader := o.client(s.session()["AGENT_BUS_TOKEN"])
			go reader.Consume(t.Context(), busclient.Read{Inbox: mine, Wait: 30 * time.Second})
			for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if r := o.records()[mine]; r.Readers != nil && *r.Readers > 0 {
					break
				} else if time.Now().After(end) {
					t.Fatal("nobody reads")
				}
			}
			s.reset("")
			for s.alive() {
				time.Sleep(10 * time.Millisecond)
			}
			time.Sleep(200 * time.Millisecond)
			if signal, ok := how.(syscall.Signal); ok {
				s.cmd.Process.Signal(signal)
			} else {
				s.keys.Write([]byte{3})
			}
			began := time.Now()
			if got := s.code(); got != code || time.Since(began) > 3*time.Second {
				t.Errorf("exit code %d after %v; the screen: %s", got, time.Since(began), s.said())
			}
			if s.pid("up") != pid {
				t.Error("Claude was started again")
			}
			s.left()
		})
	}
}

func how2(how any) string {
	if signal, ok := how.(syscall.Signal); ok {
		return signal.String()
	}
	return how.(string)
}

// The runtime says how long the end may wait for a message that it has.
func TestTheEndHeedsTheRuntimesLimit(t *testing.T) {
	t.Parallel()
	m := withMail(t)
	m.up("up")
	write(t, filepath.Join(m.home, "hangs"), "")
	m.send("one")
	m.notes("hangs")
	began := time.Now()
	m.cmd.Process.Signal(syscall.SIGTERM)
	if code, took := m.code(), time.Since(began); code != 143 || took >= handWait {
		t.Errorf("exit code %d after %s", code, took)
	}
}

// A message that the bus has given away outlives its connector: the launcher has it
// until a conversation takes it, also the one after a reset. The bus tools here are
// the real ones, a new connector for each conversation.
func TestAMessageHeldAcrossAReset(t *testing.T) {
	t.Parallel()
	for _, quits := range []bool{false, true} {
		t.Run(fmt.Sprint("quits ", quits), func(t *testing.T) { t.Parallel(); heldAcrossAReset(t, quits) })
	}
}

// quits has the person end the program after the reset, while one message is not
// wanted and the next waits on the bus.
func heldAcrossAReset(t *testing.T, quits bool) {
	m := withMail(t)
	s, send, notes := m.screen, m.send, m.notes
	pid := s.up("up")
	first := send("one")
	old := s.session()["AGENT_BUS_SESSION_ID"]
	notes("not now, " + old)
	second := send("two")
	s.reset("")
	s.again(pid)
	now := s.session()["AGENT_BUS_SESSION_ID"]
	notes("not now, " + now)
	if quits {
		write(t, filepath.Join(s.home, "quit"), "")
		if code := s.code(); code != 0 {
			t.Error("exit code", code)
		}
		s.says("message " + first + " from ") // the screen is read a little later than it is written
		if n := strings.Count(s.said(), "message "+first+" from "); n != 1 || strings.Contains(s.said(), second) {
			t.Errorf("it is named %d times: %s", n, s.said())
		}
		// The new connector was busy with the first, so the next is still on the bus.
		if r := m.o.records()[mine]; r.Queued != 1 {
			t.Error(r.Queued, "messages wait for the next session, not 1")
		}
		return
	}
	write(t, filepath.Join(s.home, "free"), "")
	notes("took " + first + " in " + now)
	notes("took " + second + " in " + now)
	os.Remove(filepath.Join(s.home, "free"))
	third := send("three")
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if said := s.server(); said[len(said)-1] == "not now, "+now {
			break
		}
	}
	s.cmd.Process.Signal(syscall.SIGTERM)
	if code := s.code(); code != 143 {
		t.Error("exit code", code)
	}
	s.says("message " + third + " from ")
	took := 0
	for _, line := range s.server() {
		if strings.HasPrefix(line, "took ") {
			took++
		}
	}
	if took != 2 || strings.Contains(s.said(), first) || strings.Contains(s.said(), second) {
		t.Errorf("%d were taken; the screen: %s", took, s.said())
	}
}

// mailed is a session whose bus tools are the real ones, and whose runtime is handed
// its messages.
type mailed struct {
	*screen
	place link.Place
}

func withBackend(t *testing.T) (*office, link.Place) {
	t.Helper()
	dir, err := os.MkdirTemp("", "lcr-") // a socket's path must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if built, err := realTools(); err != nil {
		t.Fatal(err)
	} else if err := os.Link(built, filepath.Join(dir, "agent-bus")); err != nil {
		t.Fatal(err)
	}
	o := newOffice(t).whole(t)
	o.programs = dir
	place := link.Place{Dir: filepath.Join(dir, "client")}
	t.Cleanup(func() {
		log, _ := os.ReadFile(place.Log())
		if m := regexp.MustCompile(`started: release \S+, pid (\d+)`).FindSubmatch(log); m != nil {
			pid, _ := strconv.Atoi(string(m[1]))
			syscall.Kill(pid, syscall.SIGTERM)
		} else {
			t.Errorf("no backend was started: %s", log)
		}
	})
	return o, place
}

const startConnector = `start() {
in="$HOME/in.$$.$1"; out="$HOME/out.$$.$1"; mkfifo "$in"
agent-bus connector --dir="$CLIENT_DIR" <"$in" >"$out" 2>>"$HOME/err" & c=$!
echo $c > "$HOME/connector"
exec 3>"$in"
echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}' >&3
until [ -s "$out" ]; do sleep 0.05; done
[ "$1" = parent ] || echo '{"jsonrpc":"2.0","method":"notifications/initialized"}' >&3
}
`

func withMail(t *testing.T) *mailed {
	t.Helper()
	o, place := withBackend(t)
	const tools = startConnector + `n=1; start $n
trap 'exec 3>&-; wait $c; exit 0' TERM
until [ -e "$HOME/quit" ]; do
[ -e "$HOME/mcp" ] && { rm "$HOME/mcp"; exec 3>&-; n=$((n+1)); start $n; }
sleep 0.05; done
exec 3>&-; wait $c`
	s := o.open("go", tools, "", "RUN_SERVER=deliver", "RUN_RUNTIME=codex", "CLIENT_DIR="+place.Dir)
	return &mailed{s, place}
}

func (m *mailed) send(body string) string {
	m.o.t.Helper()
	sent, err := m.o.client(m.o.token).Send(m.o.t.Context(), protocol.Envelope{To: mine, Body: body})
	if err != nil {
		m.o.t.Fatal(err)
	}
	return sent.ID
}

// notes waits until the runtime was told what.
func (m *mailed) notes(what string) {
	m.o.t.Helper()
	m.until("never "+what, func() bool { return slices.Contains(m.server(), what) })
}

func (m *mailed) until(or string, done func() bool) {
	m.o.t.Helper()
	for end := time.Now().Add(20 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			log, _ := os.ReadFile(m.place.Log())
			says, _ := os.ReadFile(filepath.Join(m.home, "err"))
			m.o.t.Fatalf("%s; the server was told %q\n%s\n%s\n%s", or, m.server(), m.said(), says, log)
		}
	}
}

// A connector that dies takes no message with it: neither one that it has not read
// yet, nor one that the launcher has and nobody has confirmed. Each is shown once, in
// the conversation that there is by then.
func TestAMessageWhoseConnectorDies(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ unread, reset, twice bool }{{unread: true}, {unread: true, reset: true}, {}, {reset: true}, {unread: true, twice: true}, {twice: true}} {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {
			t.Parallel()
			m := withMail(t)
			pid := m.up("up")
			connector := m.up("connector")
			m.until("nobody reads", func() bool { r := m.o.records()[mine]; return r.Readers != nil && *r.Readers > 0 })
			if c.unread {
				syscall.Kill(connector, syscall.SIGSTOP)
			}
			id := m.send("one")
			if c.unread {
				m.until("it stays in the inbox", func() bool { return m.o.records()[mine].Queued == 0 })
				time.Sleep(100 * time.Millisecond) // from the bus to the connector's socket; later is no fault
			} else {
				m.notes("has " + id)
			}
			syscall.Kill(connector, syscall.SIGKILL)
			if c.reset {
				m.reset("")
				m.again(pid)
			} else {
				write(t, filepath.Join(m.home, "mcp"), "") // the person has the tools connected again
			}
			if c.unread {
				m.notes("has " + id) // by the new connector
			}
			if c.twice { // the launcher has it by now, and the next connector brings it once more
				m.until("no new connector", func() bool { return m.pid("connector") != connector })
				time.Sleep(3 * time.Second) // it attaches, and brings the message (ReadAfter)
				syscall.Kill(m.up("connector"), syscall.SIGKILL)
				write(t, filepath.Join(m.home, "mcp"), "")
			}
			now := m.session()["AGENT_BUS_SESSION_ID"]
			write(t, filepath.Join(m.home, "free"), "")
			m.notes("took " + id + " in " + now)
			next := m.send("two") // it comes, and the old one does not come again
			m.notes("took " + next + " in " + now)
			n := 0
			for _, line := range m.server() {
				if strings.HasPrefix(line, "took "+id) {
					n++
				}
			}
			if n != 1 {
				t.Errorf("shown %d times: %q", n, m.server())
			}
			m.cmd.Process.Signal(syscall.SIGTERM)
			m.code()
			m.left()
		})
	}
}

// What the runtime says of its bus tools reaches the reset: those that serve on
// read the name all the time, and are not waited for.
func TestAResetWhoseToolsServeOn(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	s := o.open("go", "exec sleep 50", "", "RUN_SERVER=tools serve on")
	pid := s.up("up")
	reading, stop := context.WithCancel(t.Context())
	defer stop()
	go o.client(s.session()["AGENT_BUS_TOKEN"]).Consume(reading, busclient.Read{Wait: time.Minute})
	for r := o.records()[mine]; r.Readers == nil || *r.Readers == 0; r = o.records()[mine] {
		time.Sleep(5 * time.Millisecond)
	}
	s.reset("")
	s.again(pid)
	if strings.Contains(s.said(), "still reads") {
		t.Error("it waited for them:", s.said())
	}
}

// An agent-bus that is too old ends the start before a server or a name is there.
func TestAStartWithAnOldAgentBus(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	o.programs = t.TempDir()
	if err := writeProgram(filepath.Join(o.programs, "agent-bus"), "#!/bin/sh\necho 0.0.1\n"); err != nil {
		t.Fatal(err)
	}
	s := o.open("go", "exec sleep 50", "", "RUN_SERVER=run", "AGENT_BUS_NAME=")
	if code := s.code(); code != 1 {
		t.Error("exit code", code)
	}
	s.says("is not of version " + version.String + " or later; AB_LAUNCHER=old ab-claude starts without it")
	s.left()
	if asked := s.server(); len(asked) != 1 || asked[0] != "close" || len(o.records()) != 0 || s.pid("up") > 0 {
		t.Errorf("the server was asked %q; registered: %d", asked, len(o.records()))
	}
}

// With an agent-bus on PATH that is too old the session has the launcher's own by its
// name, in a server and in every conversation, and nothing of it is left at the end.
func TestASessionWithTheLaunchersOwnAgentBus(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	o.programs = t.TempDir()
	own := filepath.Join(t.TempDir(), "agent-bus")
	for file, says := range map[string]string{filepath.Join(o.programs, "agent-bus"): "0.0.1", own: version.String} {
		if err := writeProgram(file, "#!/bin/sh\necho "+says+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	s := o.open("go", `agent-bus --version >"$HOME/tools"; `+ready("asked", "exec sleep 50"), "", "RUN_SERVER=run too", "RUN_OWN="+own)
	pid := s.up("asked")
	has := func() {
		t.Helper()
		if got := text(t, filepath.Join(s.home, "tools")); got != version.String+"\n" {
			t.Errorf("the session's agent-bus is of version %q", got)
		}
	}
	has()
	s.says("/agent-bus is not of version " + version.String + " or later; this session uses " + own)
	s.reset("")
	for pid = s.again(pid); s.up("asked") != pid; {
		time.Sleep(5 * time.Millisecond)
	}
	has()
	if first := s.server()[0]; !strings.Contains(first, " PATH="+o.dir+"/runs/claude-") || !strings.Contains(first, "/bin:"+o.programs+":") {
		t.Errorf("the server was told %q", first)
	}
	s.cmd.Process.Signal(syscall.SIGTERM)
	if code := s.code(); code != 143 {
		t.Error("exit code", code)
	}
	s.left()
	if _, err := os.Stat(own); err != nil {
		t.Error("the program went with the session:", err)
	}
}

// Claude ends, or the launcher is told to, in the middle of a rename that the bus does
// not answer: the terminal is the person's again at once.
func TestASessionsEndDuringARename(t *testing.T) {
	t.Parallel()
	for how, want := range map[string]int{"Claude quits": 0, "a signal": 143} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t).whole(t)
			s := o.open("go", `while [ ! -e "$HOME/end" ]; do sleep 0.02; done`, "", "RUN_READERS=1", "AGENT_BUS_NAME=") // a pinned name is not changed
			s.up("up")
			env := s.session()
			o.fail("/register", 0, stallHow)
			answered := make(chan string, 1)
			go func() {
				req, _ := http.NewRequest(http.MethodPost, env["AGENT_BUS_CONTROL_ADDR"]+"/rename", strings.NewReader(`{"name":"after"}`))
				req.Header.Set("Authorization", "Bearer "+env["AGENT_BUS_CONTROL_TOKEN"])
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					answered <- err.Error()
					return
				}
				defer resp.Body.Close()
				said, _ := io.ReadAll(resp.Body)
				answered <- string(said)
			}()
			select {
			case <-o.stall:
			case said := <-answered:
				t.Fatal("answered before the bus was asked: ", said)
			case <-time.After(20 * time.Second):
				t.Fatal("the rename never asked the bus")
			}
			time.Sleep(200 * time.Millisecond) // what else the session does waits for the rename now
			from := time.Now()
			if want == 0 {
				os.WriteFile(filepath.Join(s.home, "end"), nil, 0o600)
			} else {
				s.cmd.Process.Signal(syscall.SIGTERM)
			}
			if code := s.code(); code != want {
				t.Error("exit code", code, s.said())
			}
			if took := time.Since(from); took > 10*time.Second {
				t.Error("the end takes", took)
			}
			s.left()
		})
	}
}
