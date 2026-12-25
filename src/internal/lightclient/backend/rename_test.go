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
