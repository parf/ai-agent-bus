package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// Until every session has the light client, both faces run side by side on one
// machine, and each must understand what the other leaves for it.

// todaysFace is src/mcp/server.ts, as its launcher starts it.
func (c *claude) todaysFace() *exec.Cmd {
	bun, err := exec.LookPath("bun")
	if err != nil {
		c.w.t.Skip("NOT TESTED: today's face needs bun, and there is none here")
	}
	server, err := filepath.Abs("../../../mcp/server.ts")
	check(c.w.t, err)
	cmd := exec.Command(bun, server)
	cmd.Env = []string{"HOME=" + c.w.root, "PATH=" + os.Getenv("PATH"), "AGENT_BUS_SESSION_FILE=" + c.file, "AGENT_BUS_PUSH=claude"}
	for k, v := range c.env(c.name) {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	return cmd
}

// begins is a session that has listened since its handshake.
func (w *world) begins(name string, how ...func(*claude)) *claude {
	w.t.Helper()
	c := w.session(name, how...)
	c.answer(c.hello())
	c.listens = time.Now()
	c.notify("notifications/initialized")
	return c
}

func (c *claude) notify(method string) {
	_, err := c.in.Write([]byte(`{"jsonrpc":"2.0","method":"` + method + `"}` + "\n"))
	check(c.w.t, err)
}

const idA, idB = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa", "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb"

func todays(c *claude) { c.today = true }

// in is a session of another launcher's run.
func in(run string) func(*claude) { return func(c *claude) { c.run = run } }

func takesOver(c *claude) {
	c.run, c.more = "taker", map[string]string{"AGENT_BUS_TAKEOVER": "1", "AGENT_BUS_SESSION_ID": idA}
	c.runtimeID = idA
}

func light(*claude) {}

// lets waits until a session's tools say that its name is gone.
func (c *claude) letsGo() {
	c.w.t.Helper()
	until(c.w.t, c.name+" lets go", func() bool {
		l := c.answer(c.calls("ab_ls", nil))
		return strings.Contains(l.raw, "taken over")
	})
}

func TestEitherFaceTakesANameOverFromTheOther(t *testing.T) {
	for what, faces := range map[string][2]func(*claude){"new from today's": {todays, light}, "today's from new": {light, todays}, "new from new": {light, light}} {
		t.Run(what, func(t *testing.T) {
			w := newWorld(t)
			beside := w.begins("#two@h") // of the same account, and not concerned
			holder := w.begins("#one@h", faces[0])
			w.send("#one@h", "to the holder")
			holder.sees("to the holder")

			taker := w.begins("#one@h", takesOver, faces[1])
			holder.letsGo()
			until(t, "the holder's read has ended or the taker reads", func() bool { readers, _ := w.inbox("#one@h"); return readers == 1 })
			time.Sleep(200 * time.Millisecond) // the daemon may still know the holder's last read
			w.send("#one@h", "to the taker")
			taker.sees("to the taker")
			taker.tool("#bus", "ab_ls", nil)
			if len(holder.pushed("to the taker"))+len(taker.pushed("to the holder")) != 0 {
				t.Error("a message was shown to both")
			}
			if holder.cmd.Process.Signal(syscall.Signal(0)) != nil {
				t.Error("the holder's face has ended, so nobody tells its session why")
			}
			w.send("#two@h", "to the other")
			beside.sees("to the other")
			beside.tool("#bus", "ab_ls", nil)
		})
	}
}

// A fork and the session it came from share a launcher's run directory. Taking
// one's name over must leave the other alone, whichever face asks and is asked.
func TestATakeOverTellsAForkFromItsParent(t *testing.T) {
	for what, faces := range map[string][2]func(*claude){"today's face asks": {light, todays}, "the new face asks": {todays, light}, "both are new": {light, light}} {
		for _, taken := range []string{"#one@h", "#new@h"} {
			t.Run(what+" for "+taken, func(t *testing.T) {
				w := newWorld(t)
				bound := func(c *claude) { c.more = map[string]string{"AGENT_BUS_SESSION_ID": idA} }
				parent := w.begins("#one@h", faces[0], bound, func(c *claude) { c.runtimeID = idA })
				w.send("#one@h", "to the parent")
				parent.sees("to the parent")
				fork := w.begins("#one@h", faces[0], bound, func(c *claude) { c.runtimeID = idB })
				until(t, "the fork reads under a name of its own", func() bool { readers, _ := w.inbox("#new@h"); return readers == 1 })
				if asked := fork.launcherWas(); !slices.Equal(asked, []string{`/fork {"id":"` + idB + `"}`}) || len(parent.launcherWas()) != 0 {
					t.Errorf("the launcher was asked %q for the fork and %q for its parent", asked, parent.launcherWas())
				}
				w.send("#new@h", "to the fork")
				fork.sees("to the fork")

				taker := w.begins(taken, takesOver, faces[1], func(c *claude) { c.run = "taker" }, func(c *claude) { c.root = "one" })
				loser, other, others := parent, fork, "#new@h"
				if taken == "#new@h" {
					loser, other, others = fork, parent, "#one@h"
				}
				loser.letsGo()
				time.Sleep(200 * time.Millisecond)
				w.send(taken, "to the taker")
				taker.sees("to the taker")
				w.send(others, "still to its own")
				other.sees("still to its own")
				other.tool("#bus", "ab_ls", nil)
			})
		}
	}
	if runtime.GOOS != "linux" {
		t.Log("a process's start time is only known on Linux, so no other system signals anybody")
	}
}

func TestAKilledConnectorGivesItsNameBack(t *testing.T) {
	w := newWorld(t)
	one, two := w.sessions()
	w.send("#one@h", "before")
	one.sees("before")
	pid, _ := w.backend()
	// A backend that has not noticed the end yet may still begin a read, and what
	// that brings is the dead session's. So it has begun, and its end is the last.
	until(t, "#one@h is read again", func() bool { readers, _ := w.inbox("#one@h"); return readers == 1 })
	one.killed = true
	check(t, one.cmd.Process.Kill())
	until(t, "nobody reads #one@h", func() bool { readers, _ := w.inbox("#one@h"); return readers == 0 })
	w.send("#one@h", "while nobody is there")
	time.Sleep(300 * time.Millisecond)
	if _, queued := w.inbox("#one@h"); queued != 1 {
		t.Errorf("%d messages wait for the next session, not 1", queued)
	}
	two.tool("#bus", "ab_ls", nil)
	w.send("#two@h", "to the other")
	two.sees("to the other")
	next := w.begins("#one@h", in("next"))
	next.sees("while nobody is there")
	if len(next.pushed("before")) != 0 {
		t.Error("a new session was shown an old one's message")
	}
	if now, _ := w.backend(); now != pid {
		t.Errorf("the backend is %d, and was %d", now, pid)
	}
}

func TestAPlannedStopLosesNothingAndRepeatsNothing(t *testing.T) {
	w := newWorld(t)
	one, two := w.sessions()
	both := []*claude{one, two}
	for _, c := range both {
		w.send(c.name, "before the stop, "+c.name)
		c.sees("before the stop, " + c.name)
	}
	pid, _ := w.backend()
	call := one.calls("ab_call", map[string]any{"to": "#peer@h", "text": "a question", "wait": "30s"})
	asked, err := w.peer.Consume(t.Context(), busclient.Read{Wait: 5 * time.Second})
	check(t, err)
	stop := make(chan struct{})
	sent := make(chan []string)
	go func() { // messages come all the time, also while no backend reads
		var texts []string
		for i := 0; ; i++ {
			select {
			case <-stop:
				sent <- texts
				return
			case <-time.After(20 * time.Millisecond):
			}
			text := "during the stop, " + strings.Repeat("i", i+1) + "."
			if _, err := w.peer.Send(t.Context(), protocol.Envelope{To: both[i%2].name, Body: text}); err != nil {
				t.Error(err)
			}
			texts = append(texts, text)
		}
	}()
	time.Sleep(200 * time.Millisecond)
	check(t, syscall.Kill(pid, syscall.SIGTERM))
	time.Sleep(300 * time.Millisecond)
	_, err = w.peer.Send(t.Context(), busclient.RouteOf(asked.Envelope).Reply("the answer"))
	check(t, err)
	if l := one.answer(call); l.Result.IsError || !strings.Contains(l.text(), "the answer") {
		t.Errorf("a call under way at the stop is answered %q", l.raw)
	}
	until(t, "another backend serves", func() bool { now, _ := w.backend(); return now != pid && !alive(pid) })
	for _, c := range both {
		c.tool("#bus", "ab_ls", nil)
	}
	close(stop)
	texts := <-sent
	for i, text := range texts {
		both[i%2].sees(text)
	}
	for i, text := range texts {
		if mine, others := len(both[i%2].pushed(text)), len(both[1-i%2].pushed(text)); mine != 1 || others != 0 {
			t.Errorf("%q was shown %d times, and %d times to the other session", text, mine, others)
		}
	}
	if len(texts) < 20 {
		t.Errorf("only %d messages came", len(texts))
	}
}
