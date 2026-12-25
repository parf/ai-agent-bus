package backend

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

// ofCodex are n connectors of one Codex session.
func ofCodex(t *testing.T, bus *fakeBus, name string, n int) []*session {
	launcher := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(launcher.Close)
	all := make([]*session, n)
	for i := range all {
		all[i] = withLauncher(t, bus, name, launcher.URL)
		all[i].a.Runtime = "codex"
	}
	return all
}

// in attaches a connector that has to be let in.
func (s *session) in(b *running) *session {
	s.t.Helper()
	if s.attach(b.place); s.refused != nil {
		s.t.Fatalf("refused: %+v", s.refused)
	}
	return s.initialized()
}

// refusedAs attaches a connector that has to be refused.
func (s *session) refusedAs(b *running, code link.Code, why string) {
	s.t.Helper()
	if s.attach(b.place); s.refused == nil || s.refused.Code != code || !strings.Contains(s.refused.Text, why) {
		s.t.Fatalf("refused as %+v, not as %s: %s", s.refused, code, why)
	}
}

// shows waits until s has been shown ids and nothing else.
func (s *session) shows(ids string) {
	s.t.Helper()
	eventually(s.t, "shown "+ids, func() bool { return s.seen() == ids })
}

// ends closes the reader's connection and waits until the next one reads. What is sent
// before that may go into the ended read, which this bus does not take back.
func (s *session) ends(bus *fakeBus) {
	s.t.Helper()
	reads := bus.reads()
	s.c.Close()
	eventually(s.t, "the next one reads", func() bool { return bus.reads() == reads+1 && bus.waiting() == 1 })
}

func nobodyReads(t *testing.T, bus *fakeBus, name string) {
	t.Helper()
	bus.send(name, "queued")
	if time.Sleep(100 * time.Millisecond); bus.waiting() != 0 || bus.queued(name) != 1 {
		t.Fatal(bus.waiting(), "read,", bus.queued(name), "queued")
	}
}

// Every connector of a Codex session has its tools, one of them reads the inbox, and
// when that one ends the next one does.
func TestConnectorsOfASessionReadOneAfterAnother(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	all := ofCodex(t, bus, "#a@h", 3)
	all[0].cut = holding
	bus.send("#a@h", "m1")
	all[0].in(b).shows("m1")
	for _, s := range all[1:] {
		if got := s.in(b).ask("name", ""); got != `"#a@h"` {
			t.Error("its tools say", got)
		}
		if got := s.ask("state", "route/m1"); got != `"reply to m1 true"` {
			t.Error("where an answer to m1 goes:", got)
		}
	}
	if time.Sleep(50 * time.Millisecond); all[1].seen()+all[2].seen() != "" || bus.waiting() != 0 {
		t.Fatal("one that came while m1 was in hand was shown something, or reads")
	}
	_ = all[0].conn.Confirm(1)
	eventually(t, "it reads on", func() bool { return bus.waiting() == 1 })
	all[0].ends(bus)
	bus.send("#a@h", "m2")
	all[1].shows("m2")
	eventually(t, "it reads on", func() bool { return bus.waiting() == 1 })
	all[1].ends(bus)
	bus.send("#a@h", "m3")
	all[2].shows("m3")
	if all[1].seen() != "m2" || strings.Contains(b.log.String(), "lost") {
		t.Error("the second was shown", all[1].seen(), "log:", b.log)
	}
}

func TestAMessageInHandGoesFromOneToTheNext(t *testing.T) {
	for _, c := range []struct {
		what   string
		second cut // when it is given the message
		ends   func(first, second *session)
	}{
		{"the first ends", never, func(first, second *session) { first.c.Close(); second.shows("private") }},
		{"the next ends when it is given it", beforeWrite, func(first, _ *session) { first.c.Close() }},
		{"both end together", never, func(first, second *session) { first.c.Close(); second.c.Close() }},
		{"the next ends first", never, func(first, second *session) { second.c.Close(); first.c.Close() }},
		{"nobody is left", never, nil},
	} {
		t.Run(c.what, func(t *testing.T) {
			bus := newBus(t, "#a@h")
			b := serve(t, nil)
			all := ofCodex(t, bus, "#a@h", 3)
			all[0].cut, all[1].cut = holding, c.second
			bus.send("#a@h", "private")
			all[0].in(b).shows("private")
			last := all[2]
			if all[1].in(b); c.ends != nil {
				last.in(b)
				c.ends(all[0], all[1])
				if all[1].seen() == "private" { // it has it, and the third nothing
					bus.send("#a@h", "n1")
					all[1].shows("private n1")
					last = all[1]
				}
			} else {
				all[0].c.Close()
				all[1].c.Close()
				for _, s := range all[:2] {
					s.wait("its end", s.closed)
				}
				last.in(b)
			}
			if last == all[2] {
				last.shows("private")
				bus.send("#a@h", "n1")
				last.shows("private n1")
			} else if all[2].seen() != "" {
				t.Error("the third was shown", all[2].seen())
			}
			if strings.Contains(b.log.String(), "lost") {
				t.Error("the log:", b.log)
			}
		})
	}
}

// Any other runtime's second connector is refused, or takes the name over, as if
// nothing could stand beside another. So is one of another launcher.
func TestWhoMayNotStandBesideTheReader(t *testing.T) {
	for _, c := range []struct {
		what    string
		runtime string
		change  func(*link.Attach)
	}{
		{"claude", "claude", nil}, {"agy", "agy", nil}, {"opencode", "opencode", nil}, {"no runtime", "", nil},
		{"another launcher's key", "codex", func(a *link.Attach) { a.Control = link.NewSecret("other") }},
		{"another launcher's address", "codex", func(a *link.Attach) { a.ControlAddr = "http://127.0.0.1:1" }},
		{"no launcher", "codex", func(a *link.Attach) { a.ControlAddr = "" }},
	} {
		t.Run(c.what, func(t *testing.T) {
			bus := newBus(t, "#a@h")
			b := serve(t, nil)
			all := ofCodex(t, bus, "#a@h", 2)
			old, next := all[0], all[1]
			old.a.Runtime, next.a.Runtime = c.runtime, c.runtime
			if c.change != nil {
				c.change(&next.a)
			}
			old.in(b)
			next.refusedAs(b, link.CodeInUse, "is attached already")
			bus.send("#a@h", "m1")
			old.shows("m1")
			next.a.TakeOver = true
			next.in(b)
			old.wait("its end", old.closed)
			if old.refused == nil || old.refused.Code != link.CodeReplaced {
				t.Errorf("the old one ended with %+v", old.refused)
			}
			bus.send("#a@h", "m2")
			next.shows("m2")
		})
	}
}

// The session's file says "take over" for every connector of a session that was started
// that way: the second one still takes nothing from the first.
func TestASecondConnectorTakesNothingOver(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	all := ofCodex(t, bus, "#a@h", 2)
	all[0].a.TakeOver, all[1].a.TakeOver = true, true
	all[0].in(b)
	all[1].in(b).ask("name", "")
	bus.send("#a@h", "m1")
	all[0].shows("m1")
	if all[0].refused != nil || all[1].seen() != "" {
		t.Errorf("the first: %+v; the second was shown %q", all[0].refused, all[1].seen())
	}
}

// Whichever conversation renames the session, all its connectors leave the old name
// together, and nobody reads that one's inbox any more.
func TestASessionIsRenamedWithAllItsConnectors(t *testing.T) {
	for _, dies := range []bool{false, true} {
		bus := newBus(t, "#a@h", "#b@h")
		b := serve(t, nil)
		all := ofCodex(t, bus, "#a@h", 3)
		reader, asks, late := all[0].in(b), all[1].in(b), all[2]
		if got := asks.ask("pause", "5s"); !strings.Contains(got, "nil") {
			t.Fatal("the pause:", got)
		}
		late.refusedAs(b, link.CodeInUse, "is leaving its name")
		if dies {
			reader.c.Close()
			reader.wait("its end", reader.closed)
			late.refusedAs(b, link.CodeInUse, "is leaving its name")
		}
		nobodyReads(t, bus, "#a@h")
		asks.ask("reattach", "")
		for _, s := range all[:2] {
			if s.wait("its end", s.closed); s.bye == (dies && s == reader) {
				t.Errorf("bye %v, the reader died: %v", s.bye, dies)
			}
		}
		for _, s := range all {
			s.a.Name, s.a.Token = "#b@h", link.NewSecret(token("#b@h"))
			s.in(b)
		}
		bus.send("#b@h", "m1")
		reader.shows("m1")
		if asks.seen()+late.seen() != "" || bus.queued("#a@h") != 1 {
			t.Error("shown", asks.seen(), late.seen(), "still queued", bus.queued("#a@h"))
		}
	}
}

// After a rename that failed the name is the same. One connector that hangs keeps it no
// longer than its open requests may take.
func TestAfterARenameThatFailedOneReadsAgain(t *testing.T) {
	for _, hangs := range []int{0, 1} { // the one that reads, the one beside it
		bus := newBus(t, "#a@h")
		b := serve(t, func(o *Options) { o.moveWait = 500 * time.Millisecond })
		all := ofCodex(t, bus, "#a@h", 2)
		all[0].in(b)
		all[1].in(b)
		stuck, asks := all[hangs], all[1-hangs]
		stuck.request("stuck", "")
		asks.ask("pause", "5s")
		asks.ask("reattach", "")
		asks.wait("its end", asks.closed)
		bus.send("#a@h", "m1")
		asks.refusedAs(b, link.CodeInUse, "is leaving its name")
		eventually(t, "it is let in", func() bool { time.Sleep(20 * time.Millisecond); return asks.attach(b.place).refused == nil })
		asks.initialized().shows("m1")
		if stuck.wait("its end", stuck.closed); stuck.bye {
			t.Error("the one that hangs was told bye")
		}
		stuck.in(b).ask("name", "")
		bus.send("#a@h", "m2")
		asks.shows("m1 m2")
	}
}

// The reader ends in a pause with a message in hand: the rename fails, nobody is shown
// the message under a name that may change, and the first that comes back has it.
func TestTheReaderEndsDuringAPause(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	all := ofCodex(t, bus, "#a@h", 2)
	reader, asks := all[0], all[1]
	reader.cut = holding
	bus.send("#a@h", "m1")
	reader.in(b).shows("m1")
	id := asks.in(b).request("pause", "5s")
	time.Sleep(50 * time.Millisecond)
	if _, answered := asks.answer(id); answered {
		t.Fatal("it did not wait for the confirm")
	}
	reader.c.Close()
	eventually(t, "the pause fails", func() bool { a, _ := asks.answer(id); return strings.Contains(a, "ended meanwhile") })
	if time.Sleep(50 * time.Millisecond); asks.seen() != "" {
		t.Fatal("it moved up, and was shown", asks.seen())
	}
	if got := asks.ask("pause", "5s"); !strings.Contains(got, "ended meanwhile") {
		t.Error("a pause without anyone who reads:", got)
	}
	asks.ask("reattach", "")
	asks.wait("its end", asks.closed)
	asks.in(b).shows("m1")
}

func TestASessionIsTakenOverWithAllItsConnectors(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	all := ofCodex(t, bus, "#a@h", 4)
	all, late := all[:3], all[3]
	other := connector(t, bus, "#a@h")
	other.a.TakeOver = true
	all[0].cut = stalled
	bus.send("#a@h", "private")
	all[0].in(b)
	eventually(t, "it is taken", func() bool { return bus.queued("#a@h") == 0 })
	for _, s := range all[1:] {
		s.in(b).request("linger", "") // it takes a moment to end
	}
	taken := make(chan struct{})
	go func() { defer close(taken); other.attach(b.place) }()
	all[0].wait("its end", all[0].closed)
	late.refusedAs(b, link.CodeInUse, "is leaving its name")
	other.wait("the name", taken)
	other.initialized()
	for i, s := range all {
		if s.wait("its end", s.closed); s.refused == nil || s.refused.Code != link.CodeReplaced || s.seen() != "" {
			t.Errorf("connector %d was shown %q and ended with %+v", i, s.seen(), s.refused)
		}
	}
	bus.send("#a@h", "n1")
	other.shows("n1")
	if !strings.Contains(b.log.String(), lostPrivate) {
		t.Error("the log:", b.log)
	}
}

// A connector whose connection broke comes back in its own place.
func TestAConnectorIsThereOnce(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	all := ofCodex(t, bus, "#a@h", 2)
	for _, s := range all {
		s.in(b)
	}
	for i, s := range all {
		again := &session{t: t, a: s.a}
		again.in(b).ask("name", "")
		s.wait("its end", s.closed)
		b.mu.Lock()
		if n := len(b.all(identity{bus.addr, "#a@h"})); n != 2 {
			t.Errorf("after connector %d came back there are %d", i, n)
		}
		b.mu.Unlock()
	}
	if eventually(t, "one reads", func() bool { return bus.waiting() == 1 }); strings.Contains(b.log.String(), "lost") {
		t.Error("the log:", b.log)
	}
}

func TestConnectorsOfASessionHaveAnEnd(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	all := ofCodex(t, bus, "#a@h", besideMost+2)
	for _, s := range all[:besideMost+1] {
		s.in(b)
	}
	last := all[besideMost+1]
	last.refusedAs(b, link.CodeInUse, "has 65 connectors already")
	all[1].c.Close()
	all[1].wait("its end", all[1].closed)
	eventually(t, "it is let in", func() bool { return last.attach(b.place).refused == nil })
}

// Somebody else reads the name: every connector of the session says so.
func TestTheInboxIsHeldForAll(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, func(o *Options) { o.HeldGrace, o.readSure = 50*time.Millisecond, 100*time.Millisecond })
	bus.held = map[string]bool{"#a@h": true}
	all := ofCodex(t, bus, "#a@h", 2)
	all[0].in(b)
	all[1].in(b)
	for _, want := range []string{"true", "false"} {
		for _, s := range all {
			eventually(t, "held: "+want, func() bool { return s.ask("held", "") == want })
		}
		bus.mu.Lock()
		bus.held = nil
		bus.mu.Unlock()
	}
}

// A planned stop says goodbye to all of them, also when the reader has just gone.
func TestAPlannedStopEndsAllConnectors(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	all := ofCodex(t, bus, "#a@h", 3)
	for _, s := range all {
		s.in(b).ask("name", "")
	}
	b.stop()
	began := time.Now()
	<-b.left
	for i, s := range all {
		if s.wait("its end", s.closed); !s.bye {
			t.Errorf("connector %d was not told bye", i)
		}
	}
	if took := time.Since(began); took > time.Second {
		t.Error("it took", took)
	}
}

// A planned stop waits for a message in hand, also when its connector ends meanwhile and
// the next one has to show it.
func TestAPlannedStopWaitsForTheNextOne(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	all := ofCodex(t, bus, "#a@h", 2)
	all[0].cut = holding
	bus.send("#a@h", "m1")
	all[0].in(b).shows("m1")
	all[1].in(b).ask("name", "")
	b.stop()
	time.Sleep(50 * time.Millisecond) // it is under way
	all[0].c.Close()
	<-b.left
	if all[1].seen() != "m1" || strings.Contains(b.log.String(), "lost") {
		t.Errorf("the next one was shown %q; the log: %s", all[1].seen(), b.log)
	}
}

// A pause does not wait for a reader that ended before it could begin.
func TestAPauseWhoseReaderNeverBegan(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	all := ofCodex(t, bus, "#a@h", 2)
	c, err := b.place.Dial()
	if err != nil {
		t.Fatal(err)
	}
	all[0].a.Level = link.Level
	first := link.New(c, link.Connector)
	_ = first.Attach(all[0].a)
	if p, err := first.Next(); err != nil || p.Type != link.TypeAttached { // it gives no state back
		t.Fatal(p.Type, err)
	}
	asks := all[1].in(b)
	asks.ask("name", "")
	began := time.Now()
	time.AfterFunc(100*time.Millisecond, func() { c.Close() })
	if got := asks.ask("pause", "8s"); !strings.Contains(got, "ended meanwhile") || time.Since(began) > 4*time.Second {
		t.Errorf("the pause says %s after %v", got, time.Since(began))
	}
	asks.ask("reattach", "")
	asks.wait("its end", asks.closed)
}

type confirms struct {
	Client
	n *atomic.Int32
}

func (c confirms) Confirm(context.Context, string) error { c.n.Add(1); return nil }

// What the bus still wants confirmed is the reader's: one that only stood beside it
// says nothing about it when it ends.
func TestOnlyTheReaderConfirmsAtItsEnd(t *testing.T) {
	var n atomic.Int32
	bus := newBus(t, "#a@h")
	b := serve(t, func(o *Options) {
		o.Open = func(a link.Attach) (Client, error) { c, err := openFake(a); return confirms{c, &n}, err }
	})
	all := ofCodex(t, bus, "#a@h", 2)
	all[0].in(b)
	all[1].in(b)
	eventually(t, "it reads", func() bool { return bus.waiting() == 1 })
	b.mu.Lock()
	b.owe(identity{bus.addr, "#a@h"}, "m1")
	b.mu.Unlock()
	for i, want := range []int32{0, 1} {
		s := all[1-i]
		s.c.Close()
		s.wait("its end", s.closed)
		eventually(t, "it is gone", func() bool {
			b.mu.Lock()
			defer b.mu.Unlock()
			return len(b.all(identity{bus.addr, "#a@h"})) == 1-i
		})
		if time.Sleep(50 * time.Millisecond); n.Load() != want {
			t.Errorf("after %d ended the bus heard %d confirms, not %d", i+1, n.Load(), want)
		}
	}
}
