package backend

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

// launcher is an ab-* launcher's control endpoint.
type launcher struct {
	*httptest.Server
	mu    sync.Mutex
	asked []string
	no    bool
}

func newLauncher(t *testing.T) *launcher {
	l := &launcher{}
	l.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ ID string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		l.mu.Lock()
		defer l.mu.Unlock()
		l.asked = append(l.asked, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+in.ID)
		if l.no {
			http.Error(w, "not for control-secret, see /run/x", 400)
		}
	}))
	t.Cleanup(l.Close)
	return l
}

func (l *launcher) requests() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.asked, "; ")
}

func (l *launcher) session(s *session, runtimeID string) *session {
	s.a.SessionID, s.a.RuntimeID, s.a.ControlAddr, s.a.Control = "bound", runtimeID, l.URL, link.NewSecret("control-secret")
	return s
}

const forkAsked = "POST /fork Bearer control-secret other"

func TestAForkBesideItsParentIsSentToANameOfItsOwn(t *testing.T) {
	bus, l := newBus(t, "#a@h"), newLauncher(t)
	b := serve(t, nil)
	parent := l.session(connector(t, bus, "#a@h"), "bound").attach(b.place).initialized()
	parent.ask("save", "note=the parent's")
	reads := bus.reads()
	fork := l.session(connector(t, bus, "#a@h"), "other").attach(b.place)
	if fork.refused == nil || fork.refused.Code != link.CodeForked || fork.refused.Code.Retry() {
		t.Fatalf("a fork: %+v", fork.refused)
	}
	if l.requests() != forkAsked {
		t.Errorf("the launcher was asked %q", l.requests())
	}
	if text := fork.refused.Text; strings.Contains(text, "secret") || strings.Contains(text, "/") || len(fork.block.Entries()) != 0 {
		t.Errorf("the fork was told %q and given %d entries", text, len(fork.block.Entries()))
	}
	bus.send("#a@h", "m1")
	eventually(t, "m1", func() bool { return parent.seen() == "m1" })
	if bus.reads() > reads+2 {
		t.Errorf("the inbox was read %d times", bus.reads())
	}
	// The same session, not a fork, is only told that the name is in use.
	if again := l.session(connector(t, bus, "#a@h"), "bound").attach(b.place); again.refused == nil || again.refused.Code != link.CodeInUse {
		t.Errorf("the parent's own id again: %+v", again.refused)
	}
	l.mu.Lock()
	l.no = true
	l.mu.Unlock()
	fork.attach(b.place)
	if fork.refused == nil || fork.refused.Code != link.CodeForkFailed || fork.refused.Code.Retry() || strings.Contains(fork.refused.Text, "/run") {
		t.Errorf("a fork its launcher refused: %+v", fork.refused)
	}
	fork.a.TakeOver = true // inherited from the parent's start line
	fork.attach(b.place)
	if fork.refused == nil || fork.refused.Code != link.CodeForkFailed || parent.ask("name", "") != `"#a@h"` {
		t.Errorf("a fork that would take over: %+v", fork.refused)
	}
	if log := b.log.String(); strings.Contains(log, "control-secret") {
		t.Errorf("log: %s", log)
	}
}

func TestAReconnectAfterClearKeepsItsName(t *testing.T) {
	bus, l := newBus(t, "#a@h"), newLauncher(t)
	b := serve(t, nil)
	s := l.session(connector(t, bus, "#a@h"), "bound").attach(b.place).initialized()
	s.request("linger", "")
	s.ask("name", "")
	s.c.Close() // no goodbye, and the next attach at once
	s.a.RuntimeID = "other"
	s.attach(b.place).initialized()
	if s.refused != nil || s.ask("name", "") != `"#a@h"` || l.requests() != "" {
		t.Errorf("after /clear: %+v, the launcher was asked %q", s.refused, l.requests())
	}
}

// In each case the name's last session is dead or dying, whatever the backend
// has seen of that, and the next one is no fork.
func TestADyingSessionMakesNoForkOfTheNext(t *testing.T) {
	for _, c := range []struct {
		name  string
		busy  func(*session)
		cut   bool // the old connection is closed
		same  bool // the next has the old one's attachment id
		inUse bool // the old one's work outlasts the wait
	}{
		{"its reader is busy with a notification", func(s *session) {
			_ = s.conn.Message([]byte(`{"method":"block"}`))
			s.request("name", "") // and this waits unread
		}, true, false, false},
		{"as many requests as it may have", func(s *session) {
			for range inFlight + 5 {
				s.request("stuck", "")
			}
		}, true, false, false},
		{"the same connector on a new connection", func(s *session) { s.request("stuck", "") }, false, true, false},
		{"its work goes on after the cut", func(s *session) { s.request("linger", "") }, true, false, true},
		{"the same connector while its work goes on", func(s *session) { s.request("linger", "") }, false, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			bus, l := newBus(t, "#a@h"), newLauncher(t)
			b := serve(t, func(o *Options) {
				if c.inUse {
					o.endWait = 50 * time.Millisecond
				}
			})
			old := l.session(connector(t, bus, "#a@h"), "bound").attach(b.place).initialized()
			old.ask("name", "")
			c.busy(old)
			time.Sleep(50 * time.Millisecond)
			if c.cut {
				old.c.Close()
			}
			next := l.session(connector(t, bus, "#a@h"), "other") // after /clear
			if c.same {
				next.a.Attachment = old.a.Attachment
			}
			next.attach(b.place)
			if c.inUse {
				if next.refused == nil || next.refused.Code != link.CodeInUse || !next.refused.Code.Retry() {
					t.Errorf("while the old one ends: %+v", next.refused)
				}
				eventually(t, "it attaches", func() bool { return next.attach(b.place).refused == nil })
			}
			if next.refused != nil {
				t.Fatalf("refused: %+v", next.refused)
			}
			bus.send("#a@h", "m1")
			next.initialized()
			eventually(t, "m1", func() bool { return next.seen() == "m1" })
			if l.requests() != "" {
				t.Errorf("the launcher was asked %q", l.requests())
			}
		})
	}
}

func TestARequestTooManyIsAnsweredAtOnce(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	s := connector(t, bus, "#a@h").attach(b.place).initialized()
	for range inFlight {
		s.request("stuck", "")
	}
	if a := s.ask("name", ""); !strings.Contains(a, "64 requests are open already") {
		t.Errorf("one more was answered %s", a)
	}
	bus.send("#a@h", "m1") // and the session goes on
	eventually(t, "m1", func() bool { return s.seen() == "m1" })
}

// A connection given up before it was admitted does not end its successor.
func TestAnOldConnectionAdmittedLateTakesNothingBack(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	hold := make(chan struct{})
	bus.mu.Lock()
	bus.hold = hold
	bus.mu.Unlock()
	s := connector(t, bus, "#a@h")
	c, err := b.place.Dial()
	if err != nil {
		t.Fatal(err)
	}
	early := s.a
	early.Level = link.Level
	_ = link.New(c, link.Connector).Attach(early)
	eventually(t, "its bus is asked", func() bool { bus.mu.Lock(); defer bus.mu.Unlock(); return bus.asks[token("#a@h")] == 1 })
	c.Close()
	s.attach(b.place).initialized()
	close(hold)
	time.Sleep(2 * goneWait)
	if s.ask("name", "") != `"#a@h"` {
		t.Error("the live session was ended for its own old connection")
	}
}

func TestABusThatIsSlowToSayTheInboxIsHeldChangesNothing(t *testing.T) {
	bus := newBus(t, "#a@h")
	bus.held, bus.slow = map[string]bool{"#a@h": true}, 150*time.Millisecond
	b := serve(t, func(o *Options) { o.HeldGrace, o.readSure = 50*time.Millisecond, 2*time.Second })
	s := connector(t, bus, "#a@h").attach(b.place).initialized()
	eventually(t, "it is believed", func() bool { return s.ask("held", "") == "true" })
	time.Sleep(700 * time.Millisecond) // several refusals
	s.mu.Lock()
	n := len(s.notices)
	s.mu.Unlock()
	if n != 1 || strings.Contains(b.log.String(), "readable again") {
		t.Errorf("%d notices, log %s", n, b.log)
	}
	if o := New(Options{}).opts; o.readSure < 5*time.Second {
		t.Errorf("a read is taken for its own after %s", o.readSure)
	}
}

// Held, then another failure, then held once more: that is a new beginning.
func TestAHeldInboxIsBelievedOnlyWithoutABreak(t *testing.T) {
	bus := newBus(t, "#a@h")
	bus.next = []int{409, 500, 409}
	b := serve(t, func(o *Options) { o.HeldGrace = 50 * time.Millisecond }) // over by the third
	s := connector(t, bus, "#a@h").attach(b.place).initialized()
	bus.send("#a@h", "m1")
	eventually(t, "m1", func() bool { return s.seen() == "m1" })
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.notices) != 0 {
		t.Errorf("the session was told %q", s.notices)
	}
}

func TestABusThatIsSlowToEndTheOldReadMakesNoFork(t *testing.T) {
	bus, l := newBus(t, "#a@h"), newLauncher(t)
	b := serve(t, nil)
	bus.held = map[string]bool{"#a@h": true}
	bus.send("#a@h", "m1")
	time.AfterFunc(300*time.Millisecond, func() { bus.mu.Lock(); bus.held = nil; bus.mu.Unlock() })
	s := l.session(connector(t, bus, "#a@h"), "other").attach(b.place).initialized() // after /clear
	eventually(t, "m1", func() bool { return s.seen() == "m1" })
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.requests() != "" || len(s.notices) != 0 {
		t.Errorf("the launcher was asked %q, the session told %q", l.requests(), s.notices)
	}
}

func TestANameReadElsewhereSendsAForkToItsOwnToo(t *testing.T) {
	bus, l := newBus(t, "#a@h", "#b@h"), newLauncher(t)
	bus.held = map[string]bool{"#a@h": true, "#b@h": true}
	bus.send("#a@h", "the parent's")
	b := serve(t, nil)
	fork := l.session(connector(t, bus, "#a@h"), "other").attach(b.place).initialized()
	fork.wait("the end of the connection", fork.closed)
	if fork.refused == nil || fork.refused.Code != link.CodeForked || l.requests() != forkAsked {
		t.Errorf("a fork beside a parent on another face: %+v, the launcher was asked %q", fork.refused, l.requests())
	}
	if bus.queued("#a@h") != 1 || fork.seen() != "" {
		t.Error("the parent's inbox was read for its fork")
	}
	// A session that is no fork stays, without an inbox.
	other := l.session(connector(t, bus, "#b@h"), "bound").attach(b.place).initialized()
	eventually(t, "it is believed", func() bool { return other.ask("held", "") == "true" })
	if other.ask("name", "") != `"#b@h"` || other.ask("held", "") != "true" {
		t.Error("a session whose inbox is read elsewhere was ended, or cannot say so")
	}
	time.Sleep(100 * time.Millisecond) // several refused reads
	other.mu.Lock()
	if len(other.notices) != 1 || !strings.Contains(other.notices[0], "already read by another session") {
		t.Errorf("the session was told %q, want one notice", other.notices)
	}
	other.mu.Unlock()
	bus.mu.Lock()
	bus.held = nil
	bus.mu.Unlock()
	bus.send("#b@h", "b1")
	eventually(t, "b1", func() bool { return other.seen() == "b1" })
	if other.ask("held", "") != "false" {
		t.Error("a free inbox is still said to be held")
	}
}

func TestTheControlCredentialGoesToThisMachineOnly(t *testing.T) {
	for _, addr := range []string{"http://192.0.2.1:1", "http://example.invalid", "https://127.0.0.1:1", "file:///x", "http://localhost.example.invalid"} {
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		err := askLauncher(ctx, link.Attach{ControlAddr: addr, RuntimeID: "x", Control: link.NewSecret("c")})
		cancel()
		if err == nil || !strings.Contains(err.Error(), "its control address") {
			t.Errorf("%s: %v", addr, err)
		}
	}
}
