package backend

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

const lostPrivate = `it is lost: "private" from "#sender@h"`

// What a connector had in hand when it ended goes to the next one of its session,
// once, and to nobody else.
func TestAMessageInHandGoesToTheSessionsNextConnector(t *testing.T) {
	launcher := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the launcher was asked") }))
	defer launcher.Close()
	for _, c := range []struct {
		what   string
		at     cut
		change func(old, next *session)
		seen   string // by the next one
	}{
		{"cut before the write", beforeWrite, nil, "private n1"},
		{"cut after the write", afterWrite, nil, "private n1"},
		{"another conversation of it", beforeWrite, func(_, next *session) { next.a.SessionID = "after a reset" }, "private n1"},
		{"it hangs, and is replaced", stalled, func(_, next *session) { next.a.TakeOver = true }, "private n1"},
		{"a fork before it has its own name", beforeWrite, func(old, next *session) {
			old.a.SessionID, next.a.SessionID, next.a.RuntimeID = "parent", "parent", "fork"
		}, "private n1"},
		{"another launcher's key", beforeWrite, func(_, next *session) { next.a.Control = link.NewSecret("other") }, "n1"},
		{"another launcher's address", beforeWrite, func(_, next *session) { next.a.ControlAddr = "http://127.0.0.1:1" }, "n1"},
		{"no launcher", beforeWrite, func(old, next *session) { old.a.ControlAddr, next.a.ControlAddr = "", "" }, "n1"},
		{"no key", beforeWrite, func(old, next *session) { old.a.Control, next.a.Control = link.Secret{}, link.Secret{} }, "n1"},
		{"taken over by another session", stalled, func(_, next *session) { next.a.TakeOver, next.a.Control = true, link.NewSecret("other") }, "n1"},
	} {
		t.Run(c.what, func(t *testing.T) {
			var again atomic.Int32
			bus := newBus(t, "#a@h")
			b := serve(t, func(o *Options) {
				o.Face = func(s *Session) Face { return &countsAgain{fakeFace{s: s}, &again} }
			})
			old, next := connector(t, bus, "#a@h"), connector(t, bus, "#a@h")
			for _, s := range []*session{old, next} {
				s.a.ControlAddr, s.a.Control = launcher.URL, link.NewSecret("control-secret")
			}
			if c.change != nil {
				c.change(old, next)
			}
			old.cut = c.at
			bus.send("#a@h", "private")
			old.attach(b.place).initialized()
			if c.at == stalled {
				eventually(t, "it is taken", func() bool { return bus.queued("#a@h") == 0 })
			} else {
				old.wait("the cut", old.closed)
			}
			bus.send("#a@h", "n1")
			next.attach(b.place).initialized()
			eventually(t, "n1", func() bool { return strings.HasSuffix(next.seen(), "n1") })
			if next.seen() != c.seen {
				t.Errorf("it was shown %q, not %q", next.seen(), c.seen)
			}
			if passed := strings.HasPrefix(c.seen, "private"); again.Load() != map[bool]int32{true: 1}[passed] {
				t.Error(again.Load(), "messages were said to be shown before")
			}
			if log := b.log.String(); strings.Contains(log, lostPrivate) != strings.HasPrefix(c.what, "taken over") || strings.Contains(log, "control-secret") || strings.Contains(log, launcher.URL) {
				t.Error("the log:", log)
			}
		})
	}
}

type countsAgain struct {
	fakeFace
	n *atomic.Int32
}

func (f *countsAgain) Render(envelope []byte, again bool) ([]byte, []link.Change) {
	if again {
		f.n.Add(1)
	}
	return f.fakeFace.Render(envelope, again)
}

// Claude is not shown one for ever: when the second connector ends with it too, it is
// given up. A launcher knows a message by its id, so that one gets it each time.
func TestAMessageInHandIsPassedOnOnce(t *testing.T) {
	for runtime, seen := range map[string]string{"claude": "n1", "codex": "private n1"} {
		t.Run(runtime, func(t *testing.T) {
			launcher := httptest.NewServer(http.NotFoundHandler())
			defer launcher.Close()
			bus := newBus(t, "#a@h")
			b := serve(t, nil)
			bus.send("#a@h", "private")
			for i := range 3 {
				s := connector(t, bus, "#a@h")
				s.a.Runtime, s.a.ControlAddr, s.a.Control = runtime, launcher.URL, link.NewSecret("control-secret")
				if i < 2 {
					s.cut = beforeWrite
					s.attach(b.place).initialized()
					s.wait("the cut", s.closed)
					continue
				}
				bus.send("#a@h", "n1")
				s.attach(b.place).initialized()
				eventually(t, "n1", func() bool { return strings.HasSuffix(s.seen(), "n1") })
				if s.seen() != seen || strings.Contains(b.log.String(), lostPrivate) != (runtime == "claude") {
					t.Errorf("shown %q, the log: %s", s.seen(), b.log)
				}
			}
		})
	}
}

// Once the launcher has ended too nobody gets the message, and the log says which it
// was within seconds.
func TestAMessageInHandWhoseSessionHasEnded(t *testing.T) {
	launcher := httptest.NewServer(http.NotFoundHandler())
	defer launcher.Close()
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	s := connector(t, bus, "#a@h")
	s.a.ControlAddr, s.a.Control = launcher.URL, link.NewSecret("control-secret")
	s.cut = beforeWrite
	bus.send("#a@h", "private")
	s.attach(b.place).initialized()
	s.wait("the cut", s.closed)
	time.Sleep(goneFor + goneFor/2)
	if strings.Contains(b.log.String(), "lost") {
		t.Fatal("given up while its launcher runs:", b.log)
	}
	// Its address is gone for a moment only: that does not count towards the end.
	at := launcher.Listener.Addr().String()
	launcher.Close()
	time.Sleep(goneFor * 2 / 3)
	back, err := net.Listen("tcp", at)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(goneFor / 3)
	back.Close()
	time.Sleep(goneFor * 2 / 3)
	if strings.Contains(b.log.String(), "lost") {
		t.Fatal("given up too early:", b.log)
	}
	for end := time.Now().Add(3 * goneFor); !strings.Contains(b.log.String(), lostPrivate); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the log:", b.log)
		}
	}
	if strings.Contains(b.log.String(), "control-secret") || strings.Contains(b.log.String(), launcher.URL) {
		t.Error("the log:", b.log)
	}
}

// withLauncher is a connector of a session whose launcher is at addr.
func withLauncher(t *testing.T, bus *fakeBus, name, addr string) *session {
	s := connector(t, bus, name)
	s.a.ControlAddr, s.a.Control = addr, link.NewSecret("control-secret")
	return s
}

// The same launcher's key under another name is another session, such as a fork.
func TestAMessageInHandStaysWithItsName(t *testing.T) {
	launcher := httptest.NewServer(http.NotFoundHandler())
	defer launcher.Close()
	bus := newBus(t, "#a@h", "#b@h")
	b := serve(t, nil)
	old, fork, next := withLauncher(t, bus, "#a@h", launcher.URL), withLauncher(t, bus, "#b@h", launcher.URL), withLauncher(t, bus, "#a@h", launcher.URL)
	old.cut = beforeWrite
	bus.send("#a@h", "private")
	old.attach(b.place).initialized()
	old.wait("the cut", old.closed)
	bus.send("#b@h", "f1")
	fork.attach(b.place).initialized()
	eventually(t, "f1", func() bool { return strings.HasSuffix(fork.seen(), "f1") })
	next.attach(b.place).initialized()
	eventually(t, "the message in hand", func() bool { return next.seen() == "private" })
	if fork.seen() != "f1" {
		t.Error("the fork was shown", fork.seen())
	}
}

// The one repeat that Claude gets is not used up by a connector that ends before it
// is sent anything. The connector that had the message knows itself what it wrote:
// when it comes back it gets the message as if for the first time.
func TestOnlyWhatWasSentCounts(t *testing.T) {
	launcher := httptest.NewServer(http.NotFoundHandler())
	defer launcher.Close()
	for what, back := range map[string]bool{"another that is sent nothing": false, "the same comes back": true} {
		t.Run(what, func(t *testing.T) {
			var again atomic.Int32
			bus := newBus(t, "#a@h")
			b := serve(t, func(o *Options) {
				o.Face = func(s *Session) Face { return &countsAgain{fakeFace{s: s}, &again} }
			})
			old := withLauncher(t, bus, "#a@h", launcher.URL)
			old.cut = beforeWrite
			bus.send("#a@h", "private")
			old.attach(b.place).initialized()
			old.wait("the cut", old.closed)
			next, want := old, int32(0)
			if !back {
				short := withLauncher(t, bus, "#a@h", launcher.URL).attach(b.place)
				short.ask("name", "")
				short.c.Close()
				short.wait("its end", short.closed)
				next, want = withLauncher(t, bus, "#a@h", launcher.URL), 1
			}
			next.cut = never
			next.attach(b.place).initialized()
			eventually(t, "the message in hand", func() bool { return next.seen() == "private" })
			if again.Load() != want || strings.Contains(b.log.String(), "lost") {
				t.Errorf("said %d times to be shown before; the log: %s", again.Load(), b.log)
			}
		})
	}
	b, s := New(Options{Log: new(syncLog)}), &Session{attach: link.Attach{Attachment: "next", ControlAddr: "a", Control: link.NewSecret("k")}}
	h := &held{envelope: []byte("{}"), by: s.attach} // its connector was sent nothing
	b.held[holder{s.id, "old"}] = h
	if b.passOn(s); b.held[s.holder()] != h || h.again {
		t.Error("not passed on, or said to be shown before")
	}
}

// The bus hands out again what this backend keeps for a session whose connector has
// ended. The next session of the name gets it once that one is over, with a word if it
// may have been shown. Until then the bus hears that it is done with, and only that
// session can still be shown it.
func TestTheBusHandsOutWhatAnotherSessionHadInHand(t *testing.T) {
	runs, ended := httptest.NewServer(http.NotFoundHandler()), httptest.NewServer(http.NotFoundHandler())
	defer runs.Close()
	ended.Close()
	for _, c := range []struct {
		what, launcher string
		again, sent    bool
		gets, marked   bool
	}{
		{"its launcher runs", runs.URL, false, true, false, false},
		{"its launcher runs, and it was sent nothing", runs.URL, false, false, false, false},
		{"its launcher has ended", ended.URL, false, true, true, true},
		{"its launcher has ended, and it was sent nothing", ended.URL, false, false, true, false},
		{"its launcher has ended, and one before it may have been shown it", ended.URL, true, false, true, true},
		{"it had no launcher", "", false, true, true, true},
	} {
		t.Run(c.what, func(t *testing.T) {
			b, s := New(Options{Log: new(syncLog)}), &Session{attach: link.Attach{Attachment: "next"}}
			was := holder{s.id, "old"}
			b.held[was] = &held{id: "m", kept: true, again: c.again, sent: c.sent, by: link.Attach{ControlAddr: c.launcher}}
			h, old, owed := b.hold(s, []byte(`{"message_id":"m"}`), true, true), b.held[was], b.owed[s.id]
			if c.gets && (h == nil || h != b.held[s.holder()] || h.again != c.marked || old != nil || owed != "") {
				t.Errorf("the next one gets %+v; kept for the old one: %+v; done with: %q", h, old, owed)
			}
			if !c.gets && (h != nil || old == nil || old.kept || owed != "m") {
				t.Errorf("the next one gets %+v; kept for the old one: %+v; done with: %q", h, old, owed)
			}
		})
	}
}

// The log says that a message is lost only when nobody gets it any more.
func TestWhatTheLogSaysOfAMessageThatIsGivenUp(t *testing.T) {
	for _, c := range []struct {
		kept, over bool
		says, owed string
	}{
		{false, false, "it is lost", ""}, // this bus knows no confirm
		{false, true, "it is lost", ""},
		{true, false, "the bus hands it out again", ""},
		{true, true, "it is lost", "m"},
	} {
		log := new(syncLog)
		b, of := New(Options{Log: log}), holder{identity{name: "#a@h"}, "old"}
		b.held[of] = &held{envelope: []byte(`{"message_id":"m","from":"#b@h"}`), id: "m", kept: c.kept}
		b.lose(of, c.over)
		want := "a message for #a@h was taken and never confirmed; " + c.says + `: "m" from "#b@h"`
		if b.held[of] != nil || b.owed[of.identity] != c.owed || !strings.Contains(log.String(), want) {
			t.Errorf("kept %v, over %v: done with: %q; the log: %s", c.kept, c.over, b.owed[of.identity], log)
		}
	}
}

// The bus hears that a message is done with only where nobody may be shown it again. One
// that nobody came back for in time, or that a leaving backend has, it hands out again.
func TestAMessageThatIsGivenUpStaysOnTheBus(t *testing.T) {
	by := link.Attach{Attachment: "next", ControlAddr: "http://127.0.0.1:1", Control: link.NewSecret("k")}
	for _, c := range []struct {
		what string
		h    held
		end  func(*Backend)
		owed string
	}{
		{"nobody came back for it", held{}, (*Backend).expire, ""},
		{"the backend leaves", held{}, func(b *Backend) { b.leave(nil) }, ""},
		{"brought twice", held{again: true, sent: true, by: by}, func(b *Backend) { b.passOn(&Session{attach: by}) }, "m"},
	} {
		b, of := New(Options{Log: new(syncLog)}), holder{attachment: "old"}
		c.h.id, c.h.kept = "m", true
		b.held[of] = &c.h
		if c.end(b); len(b.held) != 0 || b.owed[of.identity] != c.owed {
			t.Errorf("%s: in hand: %v; done with: %q", c.what, b.held, b.owed[of.identity])
		}
	}
}

// A launcher that hands messages on knows what its earlier bus tools brought it, so its
// next ones bring it without a word. Another launcher does not know it.
func TestOnlyAnotherLauncherIsToldThatAMessageMayNotBeNew(t *testing.T) {
	launcher := httptest.NewServer(http.NotFoundHandler())
	of := func(attachment, addr string) *Session {
		return &Session{attach: link.Attach{Attachment: attachment, Runtime: "codex", ControlAddr: addr, Control: link.NewSecret("k")}}
	}
	b, first, second, other := New(Options{Log: new(syncLog)}), of("first", launcher.URL), of("second", launcher.URL), of("other", "http://127.0.0.1:1")
	b.held[first.holder()] = &held{id: "m", kept: true, sent: true, by: first.attach}
	if b.passOn(second); b.held[second.holder()] == nil || b.held[second.holder()].again {
		t.Errorf("the next one of the same launcher gets %+v", b.held[second.holder()])
	}
	launcher.Close()
	if h := b.hold(other, []byte(`{"message_id":"m"}`), true, true); h == nil || !h.again {
		t.Errorf("one of another launcher gets %+v", h)
	}
}

// A confirm that its connector wrote as its last word counts, although the session was
// ended before it was read.
func TestAConfirmBesideTheEnd(t *testing.T) {
	launcher := httptest.NewServer(http.NotFoundHandler())
	defer launcher.Close()
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	old, next := withLauncher(t, bus, "#a@h", launcher.URL), withLauncher(t, bus, "#a@h", launcher.URL)
	old.cut = holding
	bus.send("#a@h", "private")
	old.attach(b.place).initialized()
	eventually(t, "the first", func() bool { return old.seen() == "private" })
	_ = old.conn.Message([]byte(`{"method":"block","text":"a moment more"}`)) // the reader is busy past the session's end
	_ = old.conn.Confirm(1)
	old.c.Close()
	bus.send("#a@h", "n1")
	next.attach(b.place).initialized()
	eventually(t, "n1", func() bool { return strings.HasSuffix(next.seen(), "n1") })
	if next.seen() != "n1" {
		t.Error("a confirmed message came again:", next.seen())
	}
}

// While its own connector is there a message is not given up, though the launcher is
// gone.
func TestAMessageInHandWhoseConnectorIsBack(t *testing.T) {
	launcher := httptest.NewServer(http.NotFoundHandler())
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	s := withLauncher(t, bus, "#a@h", launcher.URL)
	s.cut = beforeWrite
	bus.send("#a@h", "private")
	s.attach(b.place).initialized()
	s.wait("the cut", s.closed)
	launcher.Close()
	s.cut = holding
	s.attach(b.place).initialized()
	time.Sleep(goneFor + goneFor/2)
	if s.seen() != "private" || strings.Contains(b.log.String(), "lost") {
		t.Errorf("shown %q; the log: %s", s.seen(), b.log)
	}
}

// The hour counts from the connector's end, not from when the message was taken.
func TestALongHeldMessageIsPassedOn(t *testing.T) {
	launcher := httptest.NewServer(http.NotFoundHandler())
	defer launcher.Close()
	bus := newBus(t, "#a@h")
	const hour = time.Second
	b := serve(t, func(o *Options) { o.Idle, o.HoldFor = 50*time.Millisecond, hour })
	old, next := withLauncher(t, bus, "#a@h", launcher.URL), withLauncher(t, bus, "#a@h", launcher.URL)
	old.cut = holding
	bus.send("#a@h", "private")
	old.attach(b.place).initialized()
	eventually(t, "the first", func() bool { return old.seen() == "private" })
	time.Sleep(hour + hour/5)
	old.c.Close()
	time.Sleep(hour / 5)
	next.attach(b.place).initialized()
	eventually(t, "the message in hand", func() bool { return next.seen() == "private" })
}

func TestALauncherThatIsGone(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	is := func(addr string) bool { return launcherGone(link.Attach{ControlAddr: addr}) }
	if is("http://127.0.0.1:" + port) {
		t.Error("gone while it listens")
	}
	l.Close()
	if !is("http://127.0.0.1:" + port) {
		t.Error("not gone")
	}
	for _, addr := range []string{"http://0.0.0.0:" + port, "http://localhost:" + port, "http://127.0.0.1", ":", ""} {
		if is(addr) {
			t.Error("of", addr, "nothing is known")
		}
	}
}
