package backend

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

func TestAPausedInboxTakesNothingAndLeavesNothingInHand(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	s := connector(t, bus, "#a@h").attach(b.place).initialized()
	eventually(t, "it reads", func() bool { return bus.waiting() == 1 })
	if got := s.ask("pause", "5s"); got != `"\u003cnil\u003e"` {
		t.Fatalf("nothing in hand: %s", got)
	}
	bus.send("#a@h", "m1")
	if time.Sleep(50 * time.Millisecond); bus.waiting() != 0 || bus.queued("#a@h") != 1 {
		t.Fatal("a paused inbox was read")
	}
	s.cut = holding // m1 will be in hand, unconfirmed
	s.ask("reattach", "")
	s.wait("the end of the connection", s.closed)
	if !s.bye {
		t.Error("it was not told bye")
	}
	s.attach(b.place).initialized()
	eventually(t, "m1", func() bool { return s.seen() == "m1" })
	if got := s.ask("pause", "100ms"); !strings.Contains(got, "still in use") {
		t.Errorf("with m1 in hand: %s", got)
	}
	id := s.request("pause", "5s")
	time.Sleep(50 * time.Millisecond)
	if a, ok := s.answer(id); ok {
		t.Fatalf("it did not wait for the confirm: %s", a)
	}
	_ = s.conn.Confirm(1)
	eventually(t, "the pause", func() bool { a, _ := s.answer(id); return a == `"\u003cnil\u003e"` })
}

func TestASessionAttachesAgainUnderAnotherName(t *testing.T) {
	bus := newBus(t, "#a@h", "#b@h")
	b := serve(t, func(o *Options) { o.moveWait = 500 * time.Millisecond })
	other := connector(t, bus, "#b@h")
	s := connector(t, bus, "#a@h").attach(b.place).initialized()
	s.ask("pause", "5s")
	if got := s.ask("reattach", ""); got != `"#a@h"` || !s.stopping {
		t.Errorf("the request that asked for it was answered %s, stopping %v", got, s.stopping)
	}
	s.wait("the end of the connection", s.closed)
	if !s.bye || s.refused != nil {
		t.Errorf("bye %v, refused %+v", s.bye, s.refused)
	}
	s.a.Name, s.a.Token = other.a.Name, other.a.Token
	s.attach(b.place).initialized()
	bus.send("#b@h", "m1")
	eventually(t, "m1", func() bool { return s.seen() == "m1" })

	// Another call that goes on does not hold it up for long.
	s.request("stuck", "")
	began := time.Now()
	if got := s.ask("reattach", ""); got != `"#b@h"` {
		t.Errorf("beside a long call: %s", got)
	}
	s.wait("the end of the connection", s.closed)
	if took := time.Since(began); s.bye || took < 400*time.Millisecond || took > 3*time.Second {
		t.Errorf("a long call: bye %v after %s", s.bye, took)
	}
	if s.attach(b.place).refused != nil {
		t.Errorf("attached again: %+v", s.refused)
	}
	_ = s.conn.Signal(link.TypeDetach)
}

// A rename and a planned stop may end a session at the same time: only the first
// to find all in hand done says so.
func TestAStopSaysNoByeAfterAnother(t *testing.T) {
	bus := newBus(t, "#a@h")
	var mine atomic.Pointer[Session]
	b := serve(t, func(o *Options) {
		o.Face = func(s *Session) Face { mine.Store(s); return &fakeFace{s: s} }
	})
	for _, before := range []bool{false, true} {
		s := connector(t, bus, "#a@h").attach(b.place).initialized()
		s.ask("name", "")
		if before { // another stop is past this point, and has not cut the connection yet
			mine.Load().parted.Do(func() { _ = mine.Load().conn.Signal(link.TypeBye) })
		}
		mine.Load().stop(t.Context())
		s.wait("the end of the connection", s.closed)
		s.mu.Lock()
		if s.byes != 1 {
			t.Errorf("another stop before it %v: it was told bye %d times", before, s.byes)
		}
		s.mu.Unlock()
	}
}

// A rename that cannot wait any longer for the message in hand changes nothing, and the
// session is shown that message when it has attached again.
func TestAMessageInHandOutlivesAPauseThatFailed(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, func(o *Options) { o.moveWait = 200 * time.Millisecond })
	s := connector(t, bus, "#a@h").attach(b.place).initialized()
	s.cut = holding // m1 stays in hand, not shown
	bus.send("#a@h", "m1")
	eventually(t, "m1 in hand", func() bool { return s.seen() == "m1" })
	if got := s.ask("pause", "100ms"); !strings.Contains(got, "still in use") {
		t.Fatalf("with m1 in hand: %s", got)
	}
	s.ask("reattach", "")
	s.wait("the end of the connection", s.closed)
	again := connector(t, bus, "#a@h")
	again.a = s.a
	again.attach(b.place).initialized()
	bus.send("#a@h", "m2")
	eventually(t, "both messages, once each", func() bool { return again.seen() == "m1 m2" })
	if strings.Contains(b.log.String(), "lost") {
		t.Errorf("the log: %s", b.log)
	}
}

// moved has s, whose attachment is ending, attach under another name beside it, as a
// connector does with a call still open. The old connection stays with the caller.
func moved(t *testing.T, bus *fakeBus, b *Backend, s *session, name string) *session {
	t.Helper()
	s.ask("pause", "5s")
	s.ask("reattach", "")
	n := connector(t, bus, name)
	n.a.Attachment = s.a.Attachment
	for _, c := range s.block.Entries() {
		if err := n.block.Apply(c); err != nil {
			t.Fatal(err)
		}
	}
	if n.attach(b.opts.Place); n.refused != nil {
		t.Fatalf("beside the old one: %+v", n.refused)
	}
	return n.initialized()
}

func TestACallOpenAtARenameGoesOnUnderTheOldName(t *testing.T) {
	bus := newBus(t, "#a@h", "#b@h")
	b := serve(t, func(o *Options) { o.moveWait = 300 * time.Millisecond })
	a := connector(t, bus, "#a@h").attach(b.place).initialized()
	other := connector(t, bus, "#a@h")
	open := a.request("wait", "900ms") // three times as long as an unanswered move
	n := moved(t, bus, b.Backend, a, "#b@h")
	bus.send("#b@h", "m1")
	eventually(t, "m1", func() bool { return n.seen() == "m1" })
	if got := n.ask("name", ""); got != `"#b@h"` {
		t.Errorf("the new connection is %s", got)
	}
	// The old name is free for anybody, and its call goes on.
	if other.attach(b.place).initialized(); other.refused != nil {
		t.Fatalf("the old name: %+v", other.refused)
	}
	bus.send("#a@h", "m2")
	eventually(t, "m2", func() bool { return other.seen() == "m2" })
	eventually(t, "the call's answer", func() bool { got, ok := a.answer(open); return ok && got == `"#a@h"` })
	if a.wait("the end of the old connection", a.closed); !a.bye || a.refused != nil {
		t.Errorf("bye %v, refused %+v", a.bye, a.refused)
	}
	if n.ask("name", ""); a.seen() != "" {
		t.Errorf("the old connection was shown %s", a.seen())
	}
}

func TestWhatACallLearnsAfterARenameIsTheNewConnections(t *testing.T) {
	bus := newBus(t, "#a@h", "#b@h")
	b := serve(t, nil)
	a := connector(t, bus, "#a@h").attach(b.place).initialized()
	open := a.request("later", "note=kept")
	n := moved(t, bus, b.Backend, a, "#b@h")
	eventually(t, "it is saved", func() bool { _, ok := a.answer(open); return ok })
	if got := n.ask("state", "note"); got != `"kept true"` {
		t.Errorf("the new connection has %s", got)
	}
	if v, _ := n.block.Get("note"); string(v) != "kept" {
		t.Errorf("its connector keeps %q", v)
	}
}

// The attachment between has nothing open and is gone before the next one is there,
// under another name or, after a rename that failed, under the same.
func TestWhatACallLearnsPassesAnAttachmentThatHasGone(t *testing.T) {
	for _, name := range []string{"#c@h", "#b@h"} {
		bus := newBus(t, "#a@h", "#b@h", "#c@h")
		b := serve(t, nil)
		first := connector(t, bus, "#a@h").attach(b.place).initialized()
		open := first.request("later", "note=kept")
		second := moved(t, bus, b.Backend, first, "#b@h")
		second.ask("pause", "5s")
		second.ask("reattach", "")
		second.wait("the end of the second connection", second.closed)
		eventually(t, "it is gone", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.sessions) == 0 })
		third := connector(t, bus, name)
		third.a.Attachment = first.a.Attachment
		if third.attach(b.place).initialized(); third.refused != nil {
			t.Fatalf("%s: %+v", name, third.refused)
		}
		if _, ok := first.answer(open); ok {
			t.Fatal("the call was over too soon for this test")
		}
		eventually(t, "it is saved", func() bool { _, ok := first.answer(open); return ok })
		if got := third.ask("state", "note"); got != `"kept true"` {
			t.Errorf("%s has %s", name, got)
		}
		if v, _ := third.block.Get("note"); string(v) != "kept" {
			t.Errorf("the connector of %s keeps %q", name, v)
		}
	}
}

func TestACallThatNeverEndsIsCutAtItsLimit(t *testing.T) {
	bus := newBus(t, "#a@h", "#b@h")
	b := serve(t, func(o *Options) { o.moveWait, o.openWait = 200*time.Millisecond, time.Second })
	a := connector(t, bus, "#a@h").attach(b.place).initialized()
	a.request("stuck", "")
	began := time.Now()
	n := moved(t, bus, b.Backend, a, "#b@h")
	a.wait("the end of the old connection", a.closed)
	if took := time.Since(began); a.bye || took < 800*time.Millisecond || took > 2500*time.Millisecond {
		t.Errorf("bye %v after %s", a.bye, took)
	}
	if got := n.ask("name", ""); got != `"#b@h"` {
		t.Errorf("the new connection is %s", got)
	}
	eventually(t, "nothing of it is kept", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.moved) == 0 })
}

// Back to a name whose call is still open: that call goes on, and what the bus hands
// the newcomer is not touched by the old connection's end.
func TestARenameBackLeavesTheFirstCallAlone(t *testing.T) {
	bus := newBus(t, "#a@h", "#b@h")
	b := serve(t, nil)
	first := connector(t, bus, "#a@h").attach(b.place).initialized()
	open := first.request("wait", "900ms")
	second := moved(t, bus, b.Backend, first, "#b@h")
	third := moved(t, bus, b.Backend, second, "#a@h")
	third.cut = holding
	bus.send("#a@h", "m1")
	eventually(t, "m1", func() bool { return third.seen() == "m1" })
	eventually(t, "the first call's answer", func() bool { got, ok := first.answer(open); return ok && got == `"#a@h"` })
	first.wait("the end of the first connection", first.closed)
	if h := b.waiting(holder{identity{third.a.Addr, "#a@h"}, third.a.Attachment}); h == nil || !h.cut.IsZero() {
		t.Errorf("the message in the third one's hand: %+v", h)
	}
	_ = third.conn.Confirm(1)
	if got := third.ask("name", ""); got != `"#a@h"` {
		t.Errorf("the third is %s", got)
	}
}

func TestAPlannedStopEndsAnOldConnectionToo(t *testing.T) {
	bus := newBus(t, "#a@h", "#b@h")
	b := serve(t, func(o *Options) { o.StopWait = 500 * time.Millisecond })
	a := connector(t, bus, "#a@h").attach(b.place).initialized()
	a.request("stuck", "")
	n := moved(t, bus, b.Backend, a, "#b@h")
	began := time.Now()
	b.stop()
	n.wait("the end of the new connection", n.closed)
	a.wait("the end of the old connection", a.closed)
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("it took %s", took)
	}
}
