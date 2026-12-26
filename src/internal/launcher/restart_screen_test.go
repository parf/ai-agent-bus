package launcher

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/busclient"
)

func TestTheWaitBeforeARestart(t *testing.T) {
	c := crashes{first: 30 * time.Second}
	for i, want := range []time.Duration{30, 60, 120, 240, 300, 300, 300, 300, 300} {
		if wait, err := c.again(59 * time.Second); wait != want*time.Second || err != nil {
			t.Errorf("failure %d: %s, %v", i+1, wait, err)
		}
	}
	if wait, err := c.again(60 * time.Second); wait != 30*time.Second || err != nil || c.failed != 1 {
		t.Error("after a steady run:", wait, err)
	}
	c.failed = 9
	if _, err := c.again(0); err == nil {
		t.Error("the tenth failure starts it again")
	}
	c = crashes{first: (1<<31 - 1) * time.Millisecond}
	if wait, _ := c.again(0); wait != 5*time.Minute {
		t.Error("the first wait is", wait)
	}
	for d, want := range map[time.Duration]string{30 * time.Second: "30s", 2 * time.Minute: "2m", 90 * time.Second: "90s"} {
		if got := spoken(d); got != want {
			t.Error(got)
		}
	}
}

// How a session goes on after its program has failed.
func TestACrashOnATerminal(t *testing.T) {
	const once = `[ -e "$HOME/crashed" ] && exec sleep 50; echo > "$HOME/crashed"; `
	t.Parallel()
	for how, says := range map[string]string{"exit 3": "3", "kill -SEGV $$": "SIGSEGV"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t).whole(t)
			s := o.open("go", once+how, withPrompt, "RUN_RESTART=1")
			s.says("\x1b[<u")
			s.says(mine + " exited (" + says + "); restarting in 0.1s (attempt 1/10)")
			for end := time.Now().Add(20 * time.Second); !s.alive(); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("not started again:", s.said())
				}
			}
			args, id := strings.Join(s.args(), " "), s.session()["AGENT_BUS_SESSION_ID"]
			if !strings.Contains(args, id) || !strings.Contains(args, "opus") || strings.Contains(args, "prompt") || o.bound(id) != mine {
				t.Error("Claude has", args)
			}
			s.cmd.Process.Signal(syscall.SIGTERM)
			if code := s.code(); code != 143 {
				t.Error("exit code", code)
			}
			s.left()
		})
	}
	for _, c := range []struct {
		what, claude, shell, restart, says string
		code                               int
	}{
		{"quits", "exit 0", "", "1", "", 0},
		{"no --restart", "exit 3", "", "", "", 3},
		{"always fails", "exit 3", "", "1", "it failed 10 times in a row", 3},
		{"an option that the launcher does not know", `[ -e "$HOME/crashed" ] && exit 0; echo > "$HOME/crashed"; exit 3`, `exec "$@" --unknown value`, "1", "restarting in 0.1s (attempt 1/10)", 0},
	} {
		t.Run(c.what, func(t *testing.T) {
			t.Parallel()
			s := newOffice(t).whole(t).open("go", c.claude, c.shell, "RUN_RESTART="+c.restart)
			if code := s.code(); code != c.code {
				t.Error("exit code", code)
			}
			if s.says(c.says); strings.Contains(s.said(), "restarting") != (c.says != "") {
				t.Error(s.said())
			}
			s.left()
		})
	}
}

// What ends the wait for a restart. The locks and the name are free or passed on then.
func TestTheEndOfAWaitToRestart(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"Ctrl-C", "a signal", "a take-over", "its server"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t).whole(t)
			env := []string{"RUN_RESTART=slow"}
			if what == "its server" {
				env = append(env, "RUN_SERVER=run")
			}
			s := o.open("go", "exit 3", "", env...)
			s.says("restarting in 1m (attempt 1/10)")
			if l, err := OpenLocks(Bindings{dir: o.dir}); err != nil {
				t.Fatal(err)
			} else if holder, _ := l.Holder(nameLock(mine)); holder != s.cmd.Process.Pid && what != "its server" {
				t.Error("the name is held by", holder)
			}
			want := 3
			switch what {
			case "Ctrl-C":
				s.keys.Write([]byte{3})
				want = 130
			case "a signal":
				s.cmd.Process.Signal(syscall.SIGTERM)
				want = 143
			case "a take-over":
				handsOver(t)
				next := o.open("go", "exec sleep 50", `exec "$@" --fresh --take-over`)
				next.up("up")
				defer func() { next.cmd.Process.Signal(syscall.SIGTERM); next.code(); next.left() }()
			}
			if code := s.code(); code != want {
				t.Error("exit code", code, s.said())
			}
			switch what {
			case "a take-over":
				s.says("not started again: " + mine + " was taken over")
			case "its server":
				s.says("the server behind this session has stopped")
			default:
				s.left()
			}
		})
	}
}

// Before a session is started again the bus says whether its name is still its own.
func TestTheNameBeforeARestart(t *testing.T) {
	was := oldFaceWait
	defer func() { oldFaceWait = was }()
	oldFaceWait = 200 * time.Millisecond
	o := newOffice(t)
	h := o.hold("old", nil)
	h.Self = o.client(h.env["AGENT_BUS_TOKEN"])
	unread := true
	is := func(what, want string) {
		t.Helper()
		if err := h.stillOurs(t.Context(), unread); want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v", what, err)
		}
	}
	read := func() func() {
		ctx, stop := context.WithCancel(t.Context())
		c, done := o.client(h.env["AGENT_BUS_TOKEN"]), make(chan struct{})
		go func() { defer close(done); c.Consume(ctx, busclient.Read{Said: "30s"}) }()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			if read, _ := h.isRead(t.Context(), mine); read {
				break
			}
		}
		return func() { stop(); <-done }
	}
	is("all is well", "")
	stop := read()
	is("somebody reads", "another program reads "+mine)
	unread = false
	is("its own server reads", "")
	unread = true
	stop()
	is("nobody reads any more", "")
	defer func(was time.Duration) { resetBusWait = was }(resetBusWait)
	resetBusWait = 200 * time.Millisecond
	for _, c := range []struct{ path, how string }{{"/lookup", beforeHow}, {"/status", beforeHow}, {"/lookup", stallHow}, {"/status", stallHow}} {
		o.fail(c.path, 0, c.how)
		from := time.Now()
		is(c.path+" "+c.how, "")
		if took := time.Since(from); took > 2*time.Second {
			t.Error(c, "took", took)
		}
		if lines := h.lines(); !strings.Contains(lines[len(lines)-1], "the bus does not answer") {
			t.Error(lines)
		}
		o.fail("", 0, "")
	}
	h.Self = o.client("not-a-token")
	is("the login", "no longer accepts the login")
	h.Self = o.client(o.token)
	is("another's login", "no longer its own")
	if err := h.Owner.Unregister(t.Context(), mine); err != nil {
		t.Fatal(err)
	}
	is("the record", "no longer on the bus")
}

// A take-over while the bus is asked ends the wait as one before it does.
func TestATakeOverJustBeforeARestart(t *testing.T) {
	o := newOffice(t)
	h := o.hold("old", nil)
	h.Self, h.Fresh = o.client(h.env["AGENT_BUS_TOKEN"]), func() {}
	f := &Foreground{mute: true}
	var stop context.CancelFunc
	f.ctx, stop = context.WithCancel(t.Context())
	defer stop()
	for _, what := range []string{"lost", "down"} {
		lose, lost := lostOnce()
		die, down := lostOnce()
		o.fail("/lookup", 0, stallHow)
		go func() {
			<-o.stall
			map[string]func(){"lost": lose, "down": die}[what]()
		}()
		again, err := f.waitToRestart(h.Held, &crashes{first: time.Millisecond}, "3", 0, lost, down)
		if want := map[string]string{"lost": "was taken over", "down": errDown.Error()}[what]; again || err == nil || !strings.Contains(err.Error(), want) {
			t.Error(what, again, err)
		}
	}
}

// The bus tools of a server beside the program outlive its crash, also when a reset
// starts them anew. Without a server a reader is somebody else.
func TestTheReaderBesideACrash(t *testing.T) {
	was := oldFaceWait
	defer func() { oldFaceWait = was }()
	oldFaceWait = 200 * time.Millisecond
	o := newOffice(t)
	h := o.hold("old", nil)
	h.Self, h.Fresh = h.named.Bus, func() {}
	f := &Foreground{mute: true, ctx: t.Context()}
	// The inbox, and a call that waits for its answer.
	go h.Self.Consume(t.Context(), busclient.Read{Said: "30s"})
	go h.Self.Consume(t.Context(), busclient.Read{Said: "30s", Topic: "a", Tag: "b"})
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if r := o.records()[mine]; r.Readers != nil && *r.Readers == 2 {
			break
		} else if time.Now().After(end) {
			t.Fatal("the bus does not count both reads:", r.Readers)
		}
	}
	for _, c := range []struct {
		tools Tools
		down  chan struct{}
		again bool
	}{{ToolsEnd, nil, false}, {ToolsEnd, make(chan struct{}), true}, {ToolsServe, make(chan struct{}), true}} {
		h.Tools = c.tools
		if again, err := f.waitToRestart(h.Held, &crashes{first: time.Millisecond}, "3", 0, nil, c.down); again != c.again {
			t.Error(c, again, err)
		}
	}
}

// An update replaces the program: the start that fails then is tried again.
func TestAProgramThatIsAwayForAMoment(t *testing.T) {
	t.Parallel()
	for _, plain := range []bool{false, true} {
		env, before := []string{"RUN_RESTART=1"}, ""
		if plain {
			env, before = []string{"RUN_PLAIN=1", "AGENT_BUS_TOKEN=", "AGENT_BUS_ADDR="}, `exec "$@" --restart`
		}
		s := newOffice(t).whole(t).open("go", `[ -e "$HOME/crashed" ] && exit 0; echo > "$HOME/crashed"; mv "$HOME/claude" "$HOME/new"; exit 3`, before, env...)
		s.says("it did not start: ")
		if err := os.Rename(filepath.Join(s.home, "new"), filepath.Join(s.home, "claude")); err != nil {
			t.Fatal(err)
		}
		if code := s.code(); code != 0 {
			t.Error("exit code", code, s.said())
		}
	}
}
