package app

import (
	"fmt"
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

// letsGo waits until a session's tools say that its name was taken over, or one
// of these other things.
func (c *claude) letsGo(others ...string) {
	c.w.t.Helper()
	until(c.w.t, c.name+" lets go", func() bool {
		l := c.answer(c.calls("ab_ls", nil))
		return slices.ContainsFunc(append(others, "taken over"), func(words string) bool { return strings.Contains(l.raw, words) })
	})
}

// stream sends numbered messages without a pause, to each of these in turn,
// until its end, which gives their texts.
func (w *world) stream(what string, to ...*claude) (end func() []string) {
	var texts []string
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-w.t.Context().Done(): // the test has failed
				return
			case <-time.After(20 * time.Millisecond):
			}
			texts = append(texts, fmt.Sprintf("%s, %d.", what, i))
			_, err := w.peer.Send(w.t.Context(), protocol.Envelope{To: to[i%len(to)].name, Body: texts[i]})
			if err != nil && w.t.Context().Err() == nil {
				w.t.Error(err)
			}
		}
	}()
	return func() []string { close(stop); <-done; return texts }
}

// Messages come all the time while the name changes hands. The one that the
// holder has in hand at that moment can be lost: whether its Claude was shown it
// is not known, so nobody else gets it. The light client says so in its log,
// today's face does not. No other message may be missing, and none comes twice.
func TestEitherFaceTakesANameOverFromTheOther(t *testing.T) {
	for what, faces := range map[string][2]func(*claude){"new from today's": {todays, light}, "today's from new": {light, todays}, "new from new": {light, light}} {
		t.Run(what, func(t *testing.T) {
			w := newWorld(t)
			beside := w.begins("#two@h") // of the same account, and not concerned
			holder := w.begins("#one@h", faces[0])
			w.send("#one@h", "to the holder")
			holder.sees("to the holder")

			end := w.stream("under way", holder)
			holder.sees("under way")
			taker := w.begins("#one@h", takesOver, faces[1])
			taker.sees("under way")
			if taker.today && !holder.today {
				// J243: today's face asks for the name only when a read of its
				// own is refused. It may also get one in between two of the
				// holder's, which then finds that its name is read elsewhere.
				// When J243 is fixed, only "was taken over" will do here.
				holder.letsGo("already read by another session")
			} else {
				holder.letsGo()
			}
			texts := end()
			w.send("#one@h", "to the taker") // the last one: all others are taken before it
			taker.sees("to the taker")
			taker.tool("#bus", "ab_ls", nil)
			w.ended = func(log string) {
				var missing []string
				for _, text := range texts {
					n := len(holder.pushed(text)) + len(taker.pushed(text))
					if n > 1 {
						t.Errorf("%q was shown %d times", text, n)
					} else if n == 0 {
						missing = append(missing, text)
					}
				}
				if len(missing) > 1 {
					t.Errorf("%d of %d messages were lost, and only one can be in hand: %q", len(missing), len(texts), missing)
				}
				// The line does not say which message, and few runs lose one:
				// TestAnIdleBackendLeavesUnlessItHoldsAMessage checks the line.
				named := strings.Count(log, "a message for #one@h was taken and never confirmed; it is lost")
				if !holder.today && len(missing) > named {
					t.Errorf("%q was lost, and the backend's log names %d", missing, named)
				}
				t.Logf("%d messages, %d lost, %d named in the backend's log", len(texts), len(missing), named)
				if strings.Contains(taker.said.String(), "takeover: asked") && !strings.Contains(holder.all(), "was taken over") {
					t.Error("the holder was asked for its name, and did not let go")
				}
				if len(beside.pushed("under way")) != 0 {
					t.Error("another session was shown a message of this one's")
				}
			}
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

// The launcher that passed a name on writes that into its session's file and
// then signals its faces. From then on nothing brings the name back, although
// the session itself was started with --take-over: no signal it would ignore,
// no new backend and no new face, which knows of it only by that file.
func TestASessionThatLostItsNameNeverTakesItBack(t *testing.T) {
	for what, face := range map[string]func(*claude){"the new face": light, "today's face": todays} {
		t.Run(what, func(t *testing.T) {
			w := newWorld(t)
			beside := w.begins("#two@h")
			old := w.begins("#one@h", face, func(c *claude) {
				c.more = map[string]string{"AGENT_BUS_TAKEOVER": "1", "AGENT_BUS_SESSION_ID": idA}
				c.runtimeID = idA
			})
			w.send("#one@h", "to the old one")
			old.sees("to the old one")

			old.more["AGENT_BUS_LOST"] = "1"
			old.becomes("#one@h")
			check(t, old.cmd.Process.Signal(syscall.SIGUSR2))
			old.letsGo()
			until(t, "nobody reads #one@h", func() bool { readers, _ := w.inbox("#one@h"); return readers == 0 })
			next := w.begins("#one@h", in("next"))
			olds := []*claude{old}
			only := func(text string) {
				t.Helper()
				w.send("#one@h", text)
				next.sees(text)
				for _, c := range olds {
					if len(c.pushed(text)) != 0 {
						t.Errorf("the session that lost the name was shown %q", text)
					}
					if l := c.answer(c.calls("ab_ls", nil)); !strings.Contains(l.raw, "taken over") {
						t.Errorf("its tool answers %s", l.raw)
					}
				}
			}
			only("to the new one")

			// As /mcp does: another process, with --take-over still in its environment.
			again := w.session("#one@h", face, func(c *claude) { c.more, c.runtimeID = old.more, idA })
			if l := again.answer(again.hello()); !again.today && !strings.Contains(l.raw, "taken over") {
				t.Errorf("a new connector answers the handshake %s", l.raw)
			}
			again.notify("notifications/initialized")
			olds = append(olds, again)
			time.Sleep(300 * time.Millisecond)
			only("after the reconnect")

			pid, _ := w.backend()
			check(t, syscall.Kill(pid, syscall.SIGKILL))
			until(t, "the next backend serves the sessions", func() bool { now, _ := w.backend(); return now != pid && alive(now) })
			until(t, "the new one reads again", func() bool { readers, _ := w.inbox("#one@h"); return readers == 1 })
			only("after the backend's end")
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
	end := w.stream("during the stop", both...) // also while no backend reads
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
	texts := end()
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

// Claude's bus tools die with a message that they have not read yet. The next ones of
// that session, after /mcp or a reset, get it with a word that it may not be new, and
// those of another session do not get it while its launcher runs.
func TestAKilledConnectorsMessageStaysInItsSession(t *testing.T) {
	const note = "may have been shown already"
	for _, c := range []struct {
		what  string
		id    string
		other bool
	}{{"after /mcp", idA, false}, {"after a reset", idB, false}, {"another session", idB, true}} {
		t.Run(c.what, func(t *testing.T) {
			w := newWorld(t)
			old := w.begins("#one@h", func(c *claude) { c.more = map[string]string{"AGENT_BUS_SESSION_ID": idA} })
			w.send("#one@h", "to begin with")
			old.sees("to begin with")
			until(t, "#one@h is read again", func() bool { readers, _ := w.inbox("#one@h"); return readers == 1 })
			old.killed = true
			check(t, old.cmd.Process.Signal(syscall.SIGSTOP))
			w.send("#one@h", "in hand")
			until(t, "it is taken", func() bool { _, queued := w.inbox("#one@h"); return queued == 0 })
			time.Sleep(100 * time.Millisecond) // from the bus to the backend; later is no fault
			check(t, old.cmd.Process.Kill())
			next := w.begins("#one@h", func(n *claude) {
				n.more = map[string]string{"AGENT_BUS_SESSION_ID": c.id}
				if c.other {
					n.run = "next"
				} else {
					n.more["AGENT_BUS_CONTROL_ADDR"] = old.launcher.URL
				}
			})
			w.send("#one@h", "a new one")
			next.sees("a new one")
			got := next.pushed("in hand")
			if c.other && len(got) != 0 || !c.other && (len(got) != 1 || !strings.Contains(got[0].Params.Content, note)) {
				t.Errorf("the next one was shown it %d times: %v", len(got), got)
			}
			if len(next.pushed("to begin with")) != 0 || strings.Contains(next.pushed("a new one")[0].Params.Content, note) {
				t.Error("a confirmed message comes again, or a new one is said to be old")
			}
		})
	}
}
