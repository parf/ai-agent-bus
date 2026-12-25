package app

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// restarts is how often a session is started again in each part of
// TestARestartLosesNoMessageAndRepeatsNone. J296 has the numbers for 25.
var restarts = flag.Int("restarts", 2, "restarts in TestARestartLosesNoMessageAndRepeatsNone")

const maybeShown = "may have been shown already"

var runtimes = []string{"claude", "codex", "opencode", "agy"}

// quits ends the bus tools of a session: in order with its launcher, or killed, and the
// launcher goes on.
func (c *claude) quits(killed bool) {
	if c.killed = killed; killed {
		check(c.w.t, c.cmd.Process.Kill())
	} else {
		c.launcher.Close()
	}
	_ = c.in.(io.Closer).Close()
	until(c.w.t, "its bus tools end", func() bool {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", c.cmd.Process.Pid))
		return err != nil || strings.Contains(string(b), ") Z ")
	})
}

// given are the texts that the session was shown, each as often as it was. A launcher
// that hands messages on shows what it takes, and nothing again that it knows by its
// id. This one takes nothing at its first time (session).
func (c *claude) given() (texts []string) {
	for _, l := range c.pushed("") {
		texts = append(texts, l.Params.Content)
	}
	known, first := map[string]bool{}, true
	for _, asked := range c.launcherWas() {
		body, ok := strings.CutPrefix(asked, "/deliver ")
		if !ok {
			continue
		}
		var m struct {
			ID   string `json:"message_id"`
			Text string `json:"text"`
		}
		check(c.w.t, json.Unmarshal([]byte(body), &m))
		if !first && !known[m.ID] {
			known[m.ID], texts = true, append(texts, m.Text)
		}
		first = false
	}
	return texts
}

// gets waits until the session is shown text, and returns the whole message.
func (c *claude) gets(text string) (whole string) {
	c.w.t.Helper()
	until(c.w.t, "it is shown "+text, func() bool {
		all := c.given()
		at := slices.IndexFunc(all, func(one string) bool { return strings.HasSuffix(one, "> "+text) })
		if at >= 0 {
			whole = all[at]
		}
		return at >= 0
	})
	return whole
}

// What a session had in hand when it ended goes to the next one of its name, with a
// word that it may not be new. What it was shown before that does not.
func TestAMessageInHandAtAQuitGoesToTheNextStart(t *testing.T) {
	for _, c := range []struct {
		what, runtime string
		alone, later  bool
	}{
		{"claude", "claude", false, false},
		{"codex", "codex", false, false},
		{"opencode", "opencode", false, false},
		{"agy", "agy", false, false},
		{"claude without a launcher", "claude", true, false},
		{"claude, started later", "claude", false, true},
		{"codex, started later", "codex", false, true},
	} {
		t.Run(c.what, func(t *testing.T) {
			w := newWorld(t)
			start := func(run string) *claude {
				return w.begins("#one@h", func(s *claude) {
					s.run, s.more = run, map[string]string{"AGENT_BUS_RUNTIME": c.runtime}
					if c.alone {
						s.more["AGENT_BUS_CONTROL_ADDR"], s.more["AGENT_BUS_CONTROL_TOKEN"] = "", ""
					}
				})
			}
			old := start("run")
			w.send("#one@h", "shown")
			old.gets("shown")
			until(t, "it reads again", func() bool { readers, _ := w.inbox("#one@h"); return readers == 1 })
			check(t, old.cmd.Process.Signal(syscall.SIGSTOP))
			w.send("#one@h", "in hand")
			until(t, "it is in hand", func() bool { _, queued := w.inbox("#one@h"); return queued == 0 })
			time.Sleep(100 * time.Millisecond) // from the bus to the backend; later is no fault
			old.launcher.Close()
			old.quits(true)
			over := time.Now()
			if c.later {
				until(t, "the backend gives it up", func() bool {
					log, _ := os.ReadFile(w.place.Log())
					return strings.Contains(string(log), "never confirmed; the bus hands it out again")
				})
			}
			next := start("next")
			w.send("#one@h", "a new one")
			if got := next.gets("a new one"); strings.Contains(got, maybeShown) {
				t.Errorf("a new one is said to be perhaps not new: %q", got)
			}
			if got := next.gets("in hand"); !strings.Contains(got, maybeShown) {
				t.Errorf("one that may have been shown comes as a new one: %q", got)
			}
			if got := next.given(); len(got) != 2 {
				t.Errorf("the next one was shown %q", got)
			}
			if !c.later {
				time.Sleep(time.Until(over.Add(4 * time.Second))) // what is still kept for the old one is given up after three
				if log, _ := os.ReadFile(w.place.Log()); strings.Contains(string(log), "never confirmed") {
					t.Error("the backend gives up a message that the next one has")
				}
			}
		})
	}
}

// Messages wait all the time while a session ends and starts again: anew with another
// launcher, at once or up to two seconds later, or by its own one after its bus tools
// were killed. Each is shown, and none twice without a word that it may not be new.
func TestARestartLosesNoMessageAndRepeatsNone(t *testing.T) {
	for _, runtime := range runtimes {
		for _, killed := range []bool{false, true} {
			how := ", ended and started anew"
			if killed {
				how = ", killed and started again by its launcher"
			}
			t.Run(runtime+how, func(t *testing.T) {
				w := newWorld(t)
				var all []*claude
				start := func() *claude {
					c := w.begins("#one@h", func(c *claude) {
						c.run, c.more = fmt.Sprint("run", len(all)), map[string]string{"AGENT_BUS_RUNTIME": runtime}
						if killed && len(all) > 0 {
							c.more["AGENT_BUS_CONTROL_ADDR"] = all[0].launcher.URL
						}
					})
					all = append(all, c)
					return c
				}
				now := start()
				stop, done, sent := make(chan struct{}), make(chan struct{}), 0
				go func() {
					defer close(done)
					for {
						select {
						case <-stop:
							return
						case <-time.After(20 * time.Millisecond):
							if _, queued := w.inbox("#one@h"); queued < 60 { // a launcher takes about 45 in a second
								w.send("#one@h", fmt.Sprintf("number %d", sent))
								sent++
							}
						}
					}
				}()
				for k := range *restarts {
					time.Sleep(3*time.Second + time.Duration(k*37%50)*time.Millisecond) // it reads after two
					now.quits(killed)
					time.Sleep(time.Duration(k%5) * 500 * time.Millisecond)
					now = start()
				}
				close(stop)
				<-done
				w.send("#one@h", "the last")
				shown := func() (texts []string) {
					for _, c := range all {
						texts = append(texts, c.given()...)
					}
					return texts
				}
				until(t, "the last one", func() bool {
					return slices.ContainsFunc(shown(), func(one string) bool { return strings.HasSuffix(one, "> the last") })
				})
				texts := shown()
				lost, twice, marked := 0, 0, 0
				for i := range sent {
					fresh, again := 0, 0
					for _, one := range texts {
						if !strings.HasSuffix(one, fmt.Sprintf("> number %d", i)) {
							continue
						}
						if strings.Contains(one, maybeShown) {
							again++
						} else {
							fresh++
						}
					}
					if marked += again; fresh+again == 0 {
						lost++
					} else if fresh > 1 {
						twice++
					}
				}
				t.Logf("%d restarts, %d messages: %d lost, %d shown twice, %d said to be perhaps not new", *restarts, sent, lost, twice, marked)
				if lost != 0 || twice != 0 {
					t.Errorf("of %d messages %d were lost and %d shown twice", sent, lost, twice)
				}
				if killed && runtime != "claude" && marked != 0 { // the same launcher knows them all
					t.Errorf("%d are said to be perhaps not new", marked)
				}
			})
		}
	}
}
