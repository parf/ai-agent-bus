package backend

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

func TestWhatFollowsAnAnswerWaitsUntilItIsWritten(t *testing.T) {
	bus := newBus(t, "#a@h")
	var ran atomic.Int32
	b := serve(t, func(o *Options) {
		o.Face = func(s *Session) Face { return &fakeFace{s: s, after: func(string) { ran.Add(1) }} }
	})
	attach := func(late cut) *session {
		s := connector(t, bus, "#a@h")
		s.late = late
		return s.attach(b.place).initialized()
	}
	unsent := func(s *session) (seq uint64) {
		eventually(t, "the answer", func() bool { s.mu.Lock(); defer s.mu.Unlock(); seq = s.unsent; return seq != 0 })
		return seq
	}
	settle := func() { time.Sleep(50 * time.Millisecond) }

	s := attach(holding)
	s.request("after", "")
	seq := unsent(s)
	bus.send("#a@h", "m1", "m2") // deliveries are confirmed beside it
	eventually(t, "m2", func() bool { return s.seen() == "m1 m2" })
	if settle(); ran.Load() != 0 {
		t.Fatal("it ran before the answer was written")
	}
	_ = s.conn.Confirm(seq)
	eventually(t, "it runs", func() bool { return ran.Load() == 1 })
	_ = s.conn.Confirm(seq)
	s.wait("the end of the connection", s.closed)
	if settle(); s.refused == nil || s.refused.Code != link.CodeFault || ran.Load() != 1 {
		t.Errorf("the same confirm again: %+v, and it ran %d times", s.refused, ran.Load())
	}

	for what, end := range map[string]func(*session){
		"cut before the write":  func(s *session) { s.wait("the cut", s.closed) },
		"cut and not confirmed": func(s *session) { unsent(s); s.c.Close() },
		"detached":              func(s *session) { unsent(s); _ = s.conn.Signal(link.TypeDetach) },
	} {
		late := holding
		if what == "cut before the write" {
			late = beforeWrite
		}
		s := attach(late)
		s.request("after", "")
		end(s)
		s.wait("the end of the connection", s.closed)
		eventually(t, "the session is gone", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.sessions) == 0 })
		if ran.Load() != 1 {
			t.Fatalf("%s: it ran", what)
		}
	}

	// Confirmed, and the session gone at once: what was written has its effect.
	s = attach(holding)
	s.request("after", "")
	_ = s.conn.Confirm(unsent(s))
	_ = s.conn.Signal(link.TypeDetach)
	eventually(t, "it runs", func() bool { return ran.Load() == 2 })

	// An answer that an error took the place of has no effect.
	s = attach(never)
	if a := s.ask("after", "too large"); !strings.Contains(a, "the answer is over") {
		t.Errorf("too large an answer: %.100s", a)
	}
	if settle(); ran.Load() != 2 {
		t.Error("it ran for an answer that was never sent")
	}
	if AfterAnswer(t.Context(), func(context.Context) {}) {
		t.Error("something follows no request at all")
	}
}

func TestAPlannedStopWaitsForAnAnswerToBeConfirmed(t *testing.T) {
	bus := newBus(t, "#a@h")
	var ran atomic.Bool
	b := serve(t, func(o *Options) {
		o.Face = func(s *Session) Face { return &fakeFace{s: s, after: func(string) { ran.Store(true) }} }
	})
	s := connector(t, bus, "#a@h")
	s.late = holding
	s.attach(b.place).initialized().request("after", "")
	eventually(t, "the answer", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.unsent != 0 })
	b.stop()
	eventually(t, "stopping", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.stopping })
	time.Sleep(50 * time.Millisecond)
	_ = s.conn.Confirm(s.unsent)
	<-b.left
	s.wait("the end of the connection", s.closed)
	if !ran.Load() || !s.bye {
		t.Errorf("it ran: %v, the session was told bye: %v", ran.Load(), s.bye)
	}
}

func TestACancelledRequestIsNotFollowed(t *testing.T) {
	bus := newBus(t, "#a@h")
	var ran atomic.Int32
	b := serve(t, func(o *Options) {
		o.Face = func(s *Session) Face { return &fakeFace{s: s, after: func(string) { ran.Add(1) }} }
	})
	s := connector(t, bus, "#a@h")
	s.late = holding
	s.attach(b.place).initialized()
	pending := func() (id int, seq uint64) {
		s.mu.Lock()
		s.unsent = 0
		s.mu.Unlock()
		id = s.request("after", "")
		eventually(t, "the answer", func() bool { s.mu.Lock(); defer s.mu.Unlock(); seq = s.unsent; return seq != 0 })
		return id, seq
	}
	idle := func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, one := range b.sessions {
			one.answersMu.Lock()
			defer one.answersMu.Unlock()
			return len(one.slots) == 0 && len(one.answers) == 0 && len(one.asks) == 0
		}
		return false
	}

	id, seq := pending()
	s.cancel(id)
	eventually(t, "its slot is free", idle)
	_ = s.conn.Confirm(seq) // it had been written after all
	s.ask("name", "")
	if time.Sleep(50 * time.Millisecond); ran.Load() != 0 {
		t.Fatal("it ran, though cancelled before the confirm")
	}

	id, seq = pending()
	_ = s.conn.Confirm(seq)
	s.cancel(id)
	eventually(t, "it runs", func() bool { return ran.Load() == 1 })
	s.ask("name", "")
	eventually(t, "its slot is free", idle)
}

func TestAPlannedStopDoesNotWaitForACancelledRequest(t *testing.T) {
	bus := newBus(t, "#a@h")
	var ran atomic.Bool
	b := serve(t, func(o *Options) {
		o.Face = func(s *Session) Face { return &fakeFace{s: s, after: func(string) { ran.Store(true) }} }
	})
	s := connector(t, bus, "#a@h")
	s.late = holding
	id := s.attach(b.place).initialized().request("after", "")
	eventually(t, "the answer", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.unsent != 0 })
	b.stop()
	eventually(t, "stopping", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.stopping })
	time.Sleep(50 * time.Millisecond) // the connector has said Quiet
	began := time.Now()
	s.cancel(id)
	<-b.left
	s.wait("the end of the connection", s.closed)
	if took := time.Since(began); ran.Load() || !s.bye || took > time.Second {
		t.Errorf("it ran: %v, the session was told bye: %v, after %s", ran.Load(), s.bye, took)
	}
}

func TestOneIDHasOneKey(t *testing.T) {
	if idKey([]byte(`"a/b"`)) != idKey([]byte(`"\u0061\/b"`)) || idKey([]byte(`"7"`)) == idKey([]byte(`7`)) {
		t.Error("ids are told apart by how they are written, or not by what they are")
	}
}

func TestAnswersCancelledAreNotRememberedForEver(t *testing.T) {
	s := &Session{answers: map[uint64]chan bool{}, dropped: map[uint64]bool{}, asks: map[string]*followUp{}}
	for seq := uint64(1); seq <= 3*inFlight; seq++ {
		done := s.asked([]byte("1"), &followUp{seq: seq})
		s.answers[seq] = make(chan bool, 1)
		s.cancelled([]byte("1"))
		done()
	}
	if len(s.dropped) != inFlight || !s.answerConfirmed(3*inFlight) || s.answerConfirmed(1) || len(s.asks) != 0 {
		t.Errorf("%d remembered, %d requests", len(s.dropped), len(s.asks))
	}
}

// written is a connection that does something as soon as it has been written to.
type written struct {
	io.ReadWriter
	then func()
}

func (w written) Write(p []byte) (int, error) { w.then(); return len(p), nil }

func TestAConfirmCountsThoughTheSessionEndsWithIt(t *testing.T) {
	for range 40 { // which of the two is seen first is chance
		s := &Session{answers: map[uint64]chan bool{}}
		s.ctx, s.cancel = context.WithCancelCause(t.Context())
		s.conn = link.New(written{then: func() { s.answerConfirmed(1); s.cancel(errDetached) }}, link.Backend)
		ran := false
		if err := s.answer([]byte("1"), []byte("{}"), &followUp{do: func(context.Context) { ran = true }}); err != nil || !ran {
			t.Fatalf("it ran: %v, %v", ran, err)
		}
	}
}
