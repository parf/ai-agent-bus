package backend

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

func self(t *testing.T, p link.Place) []string {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return []string{exe, helper, p.Dir}
}

func where(t *testing.T, s *session) process {
	t.Helper()
	var p process
	if err := json.Unmarshal([]byte(s.ask("process", "")), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRacingConnectorsGetOneBackendThatKeepsNothingOfTheFirst(t *testing.T) {
	names := []string{"#a@h", "#b@h", "#c@h", "#d@h", "#e@h", "#f@h", "#g@h", "#h@h"}
	bus, place := newBus(t, names...), link.Place{Dir: filepath.Join(scratch(t), "client")}
	t.Setenv("AGENT_BUS_TOKEN", "of the first session")
	leak := filepath.Join(scratch(t), "inherited")
	f, err := os.Create(leak)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	inherited, err := syscall.Dup(int(f.Fd())) // as a runtime leaves one: not close-on-exec
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(inherited)
	var core syscall.Rlimit // allow dumps here, so that a limit of 0 is the backend's own doing
	if err := syscall.Getrlimit(syscall.RLIMIT_CORE, &core); err != nil {
		t.Fatal(err)
	}
	raised := syscall.Rlimit{Cur: core.Max, Max: core.Max}
	if err := syscall.Setrlimit(syscall.RLIMIT_CORE, &raised); err != nil {
		t.Fatal(err)
	}
	defer syscall.Setrlimit(syscall.RLIMIT_CORE, &core)
	command := self(t, place)
	sessions := make([]*session, len(names))
	var all sync.WaitGroup
	for i, name := range names {
		sessions[i] = connector(t, bus, name)
		all.Go(func() {
			c, err := place.Dial(command...)
			if err != nil {
				t.Error(err)
				return
			}
			sessions[i].over(c)
		})
	}
	all.Wait()
	if t.Failed() {
		t.FailNow()
	}
	first := where(t, sessions[0])
	defer syscall.Kill(first.PID, syscall.SIGKILL)
	for i, s := range sessions {
		if p := where(t, s); p.PID != first.PID || p.PID == os.Getpid() {
			t.Errorf("%s reached backend %d, %s reached %d", names[0], first.PID, names[i], p.PID)
		}
		if who := s.ask("name", ""); who != fmt.Sprintf("%q", names[i]) {
			t.Errorf("%s is served as %s", names[i], who)
		}
	}
	if !slices.Equal(first.Env, []string{"AGENT_BUS_BACKEND=1"}) || first.Dir != "/" {
		// Never the variables themselves: this output is kept in logs.
		t.Errorf("the backend runs in %s with %d environment variables", first.Dir, len(first.Env))
	}
	if runtime.GOOS == "linux" {
		if strings.Contains(strings.Join(first.Files, " "), leak) {
			t.Errorf("the backend holds the first session's file: %q", first.Files)
		}
		if first.Core != "0 0" || first.Dump {
			t.Errorf("a core dump is possible: limit %q, dumpable %v", first.Core, first.Dump)
		}
	}
	for path, want := range map[string]os.FileMode{place.Dir: 0700, place.Socket(): 0600, place.Log(): 0600} {
		if st, err := os.Lstat(path); err != nil || st.Mode().Perm() != want {
			t.Errorf("%s: %v, %v", path, st, err)
		}
	}
	// It leaves by itself once the last session is gone, and takes the socket.
	for _, s := range sessions {
		_ = s.conn.Signal(link.TypeDetach)
	}
	eventually(t, "the idle backend left", func() bool {
		_, err := os.Lstat(place.Socket())
		return os.IsNotExist(err) && syscall.Kill(first.PID, 0) != nil
	})
	if log, _ := os.ReadFile(place.Log()); strings.Contains(string(log), "secret-of-") || !strings.Contains(string(log), "left") {
		t.Errorf("its log: %s", log)
	}
}

func TestAKilledBackendLosesNoQueuedMessageAndNoReplyRoute(t *testing.T) {
	bus, place := newBus(t, "#a@h", "#b@h"), link.Place{Dir: filepath.Join(scratch(t), "client")}
	command := self(t, place)
	a, b := connector(t, bus, "#a@h").attach(place, command...).initialized(), connector(t, bus, "#b@h").attach(place, command...).initialized()
	pid := where(t, a).PID
	bus.send("#a@h", "a1")
	bus.send("#b@h", "b1")
	eventually(t, "the first messages", func() bool { return a.seen() == "a1" && b.seen() == "b1" })
	if got := a.ask("save", "note=kept"); got != `"\u003cnil\u003e"` {
		t.Fatalf("save: %s", got)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	a.wait("the end of the connection", a.closed)
	b.wait("the end of the connection", b.closed)
	eventually(t, "the bus sees both reads end", func() bool { return bus.waiting() == 0 })
	bus.send("#a@h", "a2", "a3")
	bus.send("#b@h", "b2")
	a.attach(place, command...).initialized()
	b.attach(place, command...).initialized()
	next := where(t, a).PID
	defer syscall.Kill(next, syscall.SIGKILL)
	if next == pid || where(t, b).PID != next {
		t.Errorf("after %d came %d and %d", pid, next, where(t, b).PID)
	}
	eventually(t, "the queued messages", func() bool { return a.seen() == "a1 a2 a3" && b.seen() == "b1 b2" })
	if got := a.ask("state", "route/a1"); got != `"reply to a1 true"` {
		t.Errorf("the reply route from before the kill: %s", got)
	}
	if got := a.ask("state", "note"); got != `"kept true"` {
		t.Errorf("the change saved before the kill: %s", got)
	}
	if got := b.ask("state", "route/a1"); got != `" false"` {
		t.Errorf("one session's route in the other: %s", got)
	}
}

func TestASessionIsOnlyWhoItsOwnBusSaysItIs(t *testing.T) {
	bus, other := newBus(t, "#a@h", "#b@h"), newBus(t, "#a@h")
	other.name = map[string]string{"another": "#a@h"}
	b := serve(t, nil)
	victim := connector(t, bus, "#b@h").attach(b.place).initialized()
	refused := func(what string, code link.Code, change func(*link.Attach)) {
		t.Helper()
		s := connector(t, bus, "#a@h")
		change(&s.a)
		s.attach(b.place)
		if s.refused == nil {
			t.Errorf("%s: admitted", what)
			s.c.Close()
			return
		}
		if s.refused.Code != code || strings.Contains(s.refused.Text, "secret-of-") {
			t.Errorf("%s: %+v, want %s", what, s.refused, code)
		}
	}
	refused("another session's name with its own token", link.CodeProof, func(a *link.Attach) { a.Name = "#b@h" })
	refused("its own name with another session's token", link.CodeProof, func(a *link.Attach) { a.Token = link.NewSecret(token("#b@h")) })
	refused("a token its bus does not know", link.CodeProof, func(a *link.Attach) { a.Token = link.NewSecret("made-up") })
	refused("a token of the same name on another bus", link.CodeProof, func(a *link.Attach) { a.Addr = other.addr })
	before := len(bus.asks)
	refused("no token", link.CodeProof, func(a *link.Attach) { a.Token = link.Secret{} })
	refused("no name", link.CodeProof, func(a *link.Attach) { a.Name = "" })
	if len(bus.asks) != before {
		t.Error("a session without a credential was asked about with some other one")
	}
	refused("a bus that is not there", link.CodeBus, func(a *link.Attach) { a.Addr += ".gone" })
	refused("a relative directory", link.CodeFault, func(a *link.Attach) { a.Dir = "here" })
	refused("no connector id", link.CodeFault, func(a *link.Attach) { a.Attachment = "" })
	refused("another level", link.CodeLevel, func(a *link.Attach) { a.Level = link.Level + 1 })
	if victim.ask("name", "") != `"#b@h"` {
		t.Error("the attached session was disturbed")
	}
	// The same name on two buses is two sessions.
	one, two := connector(t, bus, "#a@h"), connector(t, other, "#a@h")
	two.a.Token = link.NewSecret("another")
	one.attach(b.place).initialized()
	two.attach(b.place).initialized()
	bus.send("#a@h", "one")
	other.send("#a@h", "two")
	eventually(t, "a message from each bus", func() bool { return one.seen() == "one" && two.seen() == "two" })
}

func TestAnotherAccountIsNotServed(t *testing.T) {
	bus := newBus(t, "#a@h")
	var foreign atomic.Bool
	foreign.Store(true)
	b := serveAs(t, nil, func(c *net.UnixConn) (int, error) {
		if foreign.Load() {
			return os.Geteuid() + 1, nil
		}
		return link.PeerUID(c)
	})
	s := connector(t, bus, "#a@h").attach(b.place)
	if s.refused != nil || len(bus.asks) != 0 {
		t.Errorf("another account was answered %+v and its bus asked %v", s.refused, bus.asks)
	}
	select {
	case <-s.closed:
	default:
		t.Error("another account was admitted")
		s.c.Close()
	}
	foreign.Store(false)
	if got := connector(t, bus, "#a@h").attach(b.place).ask("name", ""); got != `"#a@h"` {
		t.Errorf("this account is served as %s", got)
	}
}

func TestAnInboxIsReadOnlyWhileItsRuntimeCanBeShownIt(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	settle := func() { time.Sleep(60 * time.Millisecond) }
	bus.send("#a@h", "m1")
	settle()
	if bus.reads() != 0 {
		t.Fatal("an inbox was read with no session attached")
	}
	a := connector(t, bus, "#a@h").attach(b.place)
	a.ask("name", "")
	settle()
	if bus.reads() != 0 || bus.queued("#a@h") != 1 {
		t.Fatal("an inbox was read before the runtime finished its handshake")
	}
	a.initialized()
	eventually(t, "m1", func() bool { return a.seen() == "m1" })
	_ = a.conn.Signal(link.TypeDetach)
	a.wait("the end of the connection", a.closed)
	eventually(t, "the session is gone", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.sessions) == 0 })
	eventually(t, "the bus sees the read end", func() bool { return bus.waiting() == 0 })
	bus.send("#a@h", "m2")
	settle()
	if bus.queued("#a@h") != 1 {
		t.Fatal("an inbox was read after its session left")
	}
	a.attach(b.place).initialized()
	eventually(t, "m2", func() bool { return a.seen() == "m1 m2" })
}

func TestTheFirstReadWaitsForTheRuntimeToListen(t *testing.T) {
	if o := New(Options{}).opts; o.ReadAfter != 2*time.Second {
		t.Errorf("the first read comes %s after the handshake", o.ReadAfter)
	}
	const after = 600 * time.Millisecond
	bus := newBus(t, "#a@h", "#b@h")
	bus.send("#a@h", "m1")
	b := serve(t, func(o *Options) { o.ReadAfter = after })
	began := time.Now()
	a, gone := connector(t, bus, "#a@h").attach(b.place).initialized(), connector(t, bus, "#b@h").attach(b.place).initialized()
	gone.ask("name", "")
	_ = gone.conn.Signal(link.TypeDetach)
	time.Sleep(after / 2)
	a.initialized() // once more, which neither hastens nor delays it
	if a.ask("name", ""); bus.reads() != 0 {
		t.Error("an inbox was read at once")
	}
	eventually(t, "m1", func() bool { return a.seen() == "m1" })
	if took := time.Since(began); took < after || took > after*3/2 {
		t.Errorf("m1 came after %s", took)
	}
	bus.mu.Lock()
	defer bus.mu.Unlock()
	if strings.Contains(strings.Join(bus.took, " "), "#b@h") {
		t.Error("a session that had left read its inbox")
	}
}

func TestAMessageIsDeliveredOnceTheConnectorHasWrittenIt(t *testing.T) {
	for _, c := range []struct {
		name  string
		at    cut
		after string // what the runtime was shown when the connection was cut
	}{{"cut before the write", beforeWrite, ""}, {"cut after the write, before the confirm", afterWrite, "m1"}} {
		t.Run(c.name, func(t *testing.T) {
			bus := newBus(t, "#a@h")
			b := serve(t, nil)
			a := connector(t, bus, "#a@h")
			a.cut = c.at
			bus.send("#a@h", "m1", "m2")
			a.attach(b.place).initialized()
			a.wait("the cut", a.closed)
			if a.seen() != c.after || bus.queued("#a@h") != 1 {
				t.Fatalf("at the cut: shown %q, %d queued", a.seen(), bus.queued("#a@h"))
			}
			a.cut = never
			eventually(t, "the session is gone", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.sessions) == 0 })
			a.attach(b.place).initialized()
			eventually(t, "the last message", func() bool { return strings.HasSuffix(a.seen(), "m2") })
			if a.seen() != "m1 m2" {
				t.Errorf("shown %q, want each once", a.seen())
			}
			if got := a.ask("state", "route/m1"); got != `"reply to m1 true"` {
				t.Errorf("its reply route: %s", got)
			}
		})
	}
	t.Run("never confirmed", func(t *testing.T) {
		bus := newBus(t, "#a@h")
		b := serve(t, nil)
		a := connector(t, bus, "#a@h")
		a.cut = holding
		bus.send("#a@h", "m1", "m2")
		a.attach(b.place).initialized()
		eventually(t, "m1", func() bool { return a.seen() == "m1" })
		time.Sleep(60 * time.Millisecond)
		if bus.queued("#a@h") != 1 || a.seen() != "m1" {
			t.Fatalf("a second message was taken with the first unconfirmed: shown %q", a.seen())
		}
		_ = a.conn.Confirm(9)
		a.wait("the end of the connection", a.closed)
		if a.refused == nil || a.refused.Code != link.CodeFault {
			t.Errorf("a confirm of something else: %+v", a.refused)
		}
	})
}

func TestAMessageInHandGoesBackToItsOwnConnectorOnly(t *testing.T) {
	for _, c := range []struct {
		name  string
		at    cut
		token string
	}{
		{"a new session, cut before the write", beforeWrite, ""},
		{"a new session, cut after the write", afterWrite, ""},
		{"a new session with another credential of the name", beforeWrite, "another"},
	} {
		t.Run(c.name, func(t *testing.T) {
			bus := newBus(t, "#a@h")
			b := serve(t, nil)
			old, next := connector(t, bus, "#a@h"), connector(t, bus, "#a@h")
			if c.token != "" {
				bus.name[c.token] = "#a@h"
				next.a.Token = link.NewSecret(c.token)
			}
			old.cut = c.at
			bus.send("#a@h", "private")
			old.attach(b.place).initialized()
			old.wait("the cut", old.closed)
			bus.send("#a@h", "n1")
			next.attach(b.place).initialized()
			eventually(t, "n1", func() bool { return next.seen() != "" })
			_ = next.conn.Signal(link.TypeDetach)
			next.wait("the end of the connection", next.closed)
			if next.seen() != "n1" {
				t.Errorf("the next session was shown %q", next.seen())
			}
			old.cut = never
			old.attach(b.place).initialized()
			bus.send("#a@h", "o1")
			eventually(t, "o1", func() bool { return strings.HasSuffix(old.seen(), "o1") })
			if old.seen() != "private o1" {
				t.Errorf("the first session was shown %q", old.seen())
			}
		})
	}
	t.Run("the same connector with a new token", func(t *testing.T) {
		bus := newBus(t, "#a@h", "#b@h")
		b := serve(t, nil)
		old := connector(t, bus, "#a@h")
		old.cut = beforeWrite
		bus.send("#a@h", "private")
		old.attach(b.place).initialized()
		old.wait("the cut", old.closed)
		// Its id proves nothing alone, nor with the token of another name.
		other := connector(t, bus, "#b@h")
		other.a.Attachment = old.a.Attachment
		other.attach(b.place).initialized()
		bus.send("#b@h", "b1")
		eventually(t, "b1", func() bool { return other.seen() != "" })
		liar := connector(t, bus, "#a@h")
		liar.a.Attachment, liar.a.Token = old.a.Attachment, other.a.Token
		liar.attach(b.place)
		if other.seen() != "b1" || liar.refused == nil || liar.refused.Code != link.CodeProof {
			t.Errorf("another name was shown %q; under this one it was refused with %+v", other.seen(), liar.refused)
		}
		bus.mu.Lock()
		delete(bus.name, token("#a@h"))
		bus.name["rotated"] = "#a@h"
		bus.mu.Unlock()
		old.cut, old.a.Token = never, link.NewSecret("rotated")
		old.attach(b.place).initialized()
		eventually(t, "its message", func() bool { return old.seen() == "private" })
		if log := b.log.String(); strings.Contains(log, old.a.Attachment) || strings.Contains(log, "lost") {
			t.Errorf("log: %s", log)
		}
	})
	for what, at := range map[string]cut{"not written": stalled, "written and not confirmed": holding} {
		t.Run("taken over, "+what, func(t *testing.T) {
			bus := newBus(t, "#a@h")
			b := serve(t, nil)
			old, next := connector(t, bus, "#a@h"), connector(t, bus, "#a@h")
			old.cut, next.a.TakeOver = at, true
			bus.send("#a@h", "private")
			old.attach(b.place).initialized()
			eventually(t, "it is taken", func() bool { return bus.queued("#a@h") == 0 })
			next.attach(b.place).initialized()
			bus.send("#a@h", "n1")
			eventually(t, "n1", func() bool { return next.seen() == "n1" })
			if !strings.Contains(b.log.String(), "it is lost") {
				t.Errorf("log: %s", b.log)
			}
		})
	}
}

func TestAConnectorMeetingALeavingBackendFindsTheNext(t *testing.T) {
	bus, place := newBus(t, "#a@h"), link.Place{Dir: filepath.Join(scratch(t), "client")}
	command := append(self(t, place), "20ms")
	pids := map[int]bool{}
	for i := range 40 {
		var s *session
		for tries := 0; ; tries++ {
			s = connector(t, bus, "#a@h").attach(place, command...)
			select {
			case <-s.closed: // it was leaving
				if tries == 20 {
					t.Fatalf("round %d: no backend after %d tries: %+v", i, tries, s.refused)
				}
				if s.refused != nil && s.refused.Code != link.CodeStopping {
					t.Fatalf("round %d: %+v", i, s.refused)
				}
				continue
			default:
			}
			break
		}
		pids[where(t, s).PID] = true
		_ = s.conn.Signal(link.TypeDetach)
		s.wait("the end of the connection", s.closed)
		time.Sleep(20*time.Millisecond + time.Duration(i%10)*500*time.Microsecond)
	}
	if len(pids) < 3 {
		t.Errorf("only %d backends came and went", len(pids))
	}
}

func TestAPlannedStopFinishesWhatIsInHand(t *testing.T) {
	bus := newBus(t, "#a@h", "#b@h")
	b := serve(t, nil)
	a, idle := connector(t, bus, "#a@h"), connector(t, bus, "#b@h").attach(b.place).initialized()
	a.cut = holding
	a.attach(b.place).initialized()
	bus.send("#a@h", "m1", "m2")
	eventually(t, "m1", func() bool { return a.seen() == "m1" })
	slow := a.request("slow", "")
	big := a.request("big", "")
	b.stop()
	time.Sleep(60 * time.Millisecond)
	bus.send("#b@h", "b1")
	if idle.ask("name", "") != `"#b@h"` { // served until every message in hand is confirmed
		t.Error("a session was not served during the stop")
	}
	_ = a.conn.Confirm(1)
	idle.wait("the end of the connection", idle.closed)
	if !idle.bye || bus.queued("#b@h") != 1 {
		t.Errorf("bye %v, %d queued", idle.bye, bus.queued("#b@h"))
	}
	a.wait("the end of the connection", a.closed)
	if _, ok := a.answer(slow); !ok || !a.bye {
		t.Errorf("the call in hand was answered %v, bye %v", ok, a.bye)
	}
	if got, _ := a.answer(big); len(got) != 1<<20+2 {
		t.Errorf("a large answer came as %d bytes", len(got))
	}
	<-b.left
	if bus.queued("#a@h") != 1 || a.seen() != "m1" || strings.Contains(b.log.String(), "lost") {
		t.Errorf("%d queued, shown %q, log %s", bus.queued("#a@h"), a.seen(), b.log)
	}
	if _, err := os.Lstat(b.place.Socket()); !os.IsNotExist(err) {
		t.Errorf("the socket stayed: %v", err)
	}
}

func TestAPlannedStopWaitsForASessionCutOffInMidDelivery(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	a := connector(t, bus, "#a@h")
	a.cut = beforeWrite
	bus.send("#a@h", "m1")
	a.attach(b.place).initialized()
	a.wait("the cut", a.closed)
	b.stop()
	time.Sleep(30 * time.Millisecond)
	a.cut = never
	a.attach(b.place).initialized()
	eventually(t, "m1", func() bool { return a.seen() == "m1" })
	<-b.left
	if strings.Contains(b.log.String(), "lost") {
		t.Errorf("log: %s", b.log)
	}
}

func TestAPlannedStopLosesNoMessageWhoseCutShowsLate(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, func(o *Options) { o.StopWait = time.Second })
	a := connector(t, bus, "#a@h")
	a.cut = stalled
	bus.send("#a@h", "m1", "m2")
	a.attach(b.place).initialized()
	eventually(t, "m1 is taken", func() bool { return bus.queued("#a@h") == 1 })
	b.stop()
	time.Sleep(700 * time.Millisecond)
	a.c.Close()
	a.wait("the cut", a.closed)
	time.Sleep(400 * time.Millisecond) // past StopWait since the stop, not past half of it since the cut
	a.cut = never
	a.attach(b.place).initialized()
	eventually(t, "m1", func() bool { return a.seen() == "m1" })
	<-b.left
	if a.seen() != "m1" || bus.queued("#a@h") != 1 || strings.Contains(b.log.String(), "lost") {
		t.Errorf("shown %q, %d queued, log %s", a.seen(), bus.queued("#a@h"), b.log)
	}
}

func TestAStuckSessionDoesNotHoldAPlannedStopForEver(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, func(o *Options) { o.StopWait = 200 * time.Millisecond })
	a := connector(t, bus, "#a@h").attach(b.place).initialized()
	a.request("stuck", "")
	b.stop()
	select {
	case <-b.left:
	case <-time.After(5 * time.Second):
		t.Fatal("the backend is still there")
	}
}

func TestAPlannedStopHasOneDeadline(t *testing.T) {
	bus := newBus(t, "#a@h", "#b@h")
	b := serve(t, func(o *Options) { o.StopWait = time.Second })
	a := connector(t, bus, "#a@h")
	a.cut = holding // never confirms, so the first part takes all of its time
	bus.send("#a@h", "m1")
	a.attach(b.place).initialized()
	eventually(t, "m1", func() bool { return a.seen() == "m1" })
	connector(t, bus, "#b@h").attach(b.place).initialized().request("deaf", "")
	began := time.Now()
	b.stop()
	<-b.left
	if took := time.Since(began); took < time.Second || took > 1500*time.Millisecond+cutWait+300*time.Millisecond {
		t.Errorf("a stop with a StopWait of 1 s took %s", took)
	}
}

func TestOneSessionsFaultEndsThatSessionOnly(t *testing.T) {
	bus := newBus(t, "#a@h", "#b@h")
	b := serve(t, nil)
	other := connector(t, bus, "#b@h").attach(b.place).initialized()
	for what, fault := range map[string]func(*session){
		"a panic in its work":        func(s *session) { s.request("panic", "") },
		"bytes that are no frame":    func(s *session) { _, _ = s.c.Write([]byte("GET / HTTP/1.1\r\n\r\n")) },
		"a message that is not JSON": func(s *session) { _ = s.conn.Message([]byte("{")) },
		"a second attach":            func(s *session) { _ = s.conn.Attach(s.a) },
		"a message after quiet":      func(s *session) { _ = s.conn.Signal(link.TypeQuiet); s.request("name", "") },
	} {
		s := connector(t, bus, "#a@h").attach(b.place).initialized()
		s.ask("name", "")
		fault(s)
		s.wait("the end of the connection", s.closed)
		if s.refused == nil || s.refused.Code != link.CodeFault || !s.refused.Code.Retry() {
			t.Errorf("%s: %+v", what, s.refused)
		}
		eventually(t, "the session is gone", func() bool { b.mu.Lock(); defer b.mu.Unlock(); return len(b.sessions) == 1 })
	}
	// A message that cannot be shown is dropped, not met again for ever.
	s := connector(t, bus, "#a@h").attach(b.place).initialized()
	bus.send("#a@h", "poison", "huge", "m1")
	eventually(t, "m1", func() bool { return s.seen() == "m1" })
	s.mu.Lock()
	if n := strings.Join(s.notices, "\n"); len(s.notices) != 2 || !strings.Contains(n, "message poison from #sender@h") || !strings.Contains(n, "message huge from #sender@h") || strings.Contains(n, "cannot show") {
		t.Errorf("the session was told %q", s.notices)
	}
	s.mu.Unlock()
	bus.send("#b@h", "b1")
	eventually(t, "b1", func() bool { return other.seen() == "b1" })
	if other.ask("name", "") != `"#b@h"` {
		t.Error("the other session was disturbed")
	}
	// What a panic says may be a message or a credential.
	if log := b.log.String(); strings.Contains(log, "secret-of-") || strings.Contains(log, "fault with") || strings.Contains(log, "cannot show") ||
		strings.Count(log, "fault: a panic of type string at fake_test.go:") != 2 {
		t.Errorf("log: %s", log)
	}
}

// In a process of its own: where the panic is not caught, that process ends.
func TestAPanicInOneSessionsClientEndsThatSessionOnly(t *testing.T) {
	for _, where := range []string{"open", "who", "close"} {
		t.Run(where, func(t *testing.T) {
			bus, place := newBus(t, "#a@h", "#b@h"), link.Place{Dir: filepath.Join(scratch(t), "client")}
			other := connector(t, bus, "#b@h").attach(place, self(t, place)...).initialized()
			pid := whereIs(t, other)
			defer syscall.Kill(pid, syscall.SIGKILL)
			s := connector(t, bus, "#a@h")
			s.a.Description = "panic in " + where
			s.attach(place)
			if where == "close" {
				_ = s.conn.Signal(link.TypeDetach)
				s.wait("the end of the connection", s.closed)
			}
			time.Sleep(50 * time.Millisecond)
			select {
			case <-other.closed:
				t.Fatal("the other session was ended")
			default:
			}
			if where != "close" && (s.refused == nil || s.refused.Code != link.CodeFault || strings.Contains(s.refused.Text, "secret-of-")) {
				t.Errorf("refused as %+v", s.refused)
			}
			s.a.Description = "" // and its name is free again
			if s.attach(place); s.refused != nil || s.ask("name", "") != `"#a@h"` {
				t.Errorf("attached again: %+v", s.refused)
			}
			if log, _ := os.ReadFile(place.Log()); strings.Contains(string(log), "secret-of-") || strings.Contains(string(log), where+" with") || !strings.Contains(string(log), "of type string at fake_test.go:") {
				t.Errorf("log: %s", log)
			}
		})
	}
}

func whereIs(t *testing.T, s *session) int { t.Helper(); return where(t, s).PID }

// A connector that dials while an idle backend is about to leave is served by it.
func TestABackendLeavesOnlyUnderTheStartLockAndOnlyIfStillIdle(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, func(o *Options) { o.Idle = 40 * time.Millisecond })
	lock, err := b.place.Lock(link.LockWait) // as a connector between its two dials holds it
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Lstat(b.place.Socket()); err != nil {
		t.Fatalf("it left while the start lock was held: %v", err)
	}
	s := connector(t, bus, "#a@h").attach(b.place).initialized()
	lock.Close()
	time.Sleep(200 * time.Millisecond)
	s.mu.Lock()
	stopping := s.stopping
	s.mu.Unlock()
	if stopping || s.ask("name", "") != `"#a@h"` {
		t.Fatal("it left the session that came while it waited for the lock")
	}
	_ = s.conn.Signal(link.TypeDetach)
	select {
	case <-b.left:
	case <-time.After(5 * time.Second):
		t.Fatal("it never left")
	}
}

// The system removes /run/user/<uid> after a logout, and somebody may have
// removed the directory and started the next backend there.
func TestAnIdleBackendWithoutItsSocketLeavesWithoutTheLock(t *testing.T) {
	for _, now := range []string{"gone for good", "of the next backend"} {
		t.Run(now, func(t *testing.T) {
			t.Parallel()
			bus := newBus(t, "#a@h")
			b := serve(t, func(o *Options) { o.Idle = 40 * time.Millisecond })
			s := connector(t, bus, "#a@h").attach(b.place).initialized()
			if err := os.Rename(b.place.Dir, b.place.Dir+"-before"); err != nil {
				t.Fatal(err)
			}
			var next os.FileInfo
			if parent := filepath.Dir(b.place.Dir); now == "gone for good" {
				t.Cleanup(func() { os.Chmod(parent, 0700) })
				if err := os.Chmod(parent, 0500); err != nil {
					t.Fatal(err)
				}
			} else {
				lock, err := b.place.Lock(link.LockWait) // the connector that starts it holds it still
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
				l, err := net.ListenUnix("unix", &net.UnixAddr{Name: b.place.Socket(), Net: "unix"})
				if err != nil {
					t.Fatal(err)
				}
				defer l.Close()
				if next, err = os.Lstat(b.place.Socket()); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(200 * time.Millisecond)
			if s.ask("name", "") != `"#a@h"` {
				t.Fatal("it left the session that is attached")
			}
			_ = s.conn.Signal(link.TypeDetach)
			select {
			case <-b.left:
			case <-time.After(5 * time.Second):
				t.Fatal("it never left")
			}
			if next == nil {
				if _, err := os.Lstat(b.place.Dir); !os.IsNotExist(err) {
					t.Errorf("it made its directory again: %v", err)
				}
			} else if found, err := os.Lstat(b.place.Socket()); err != nil || !os.SameFile(next, found) {
				t.Errorf("it removed the next backend's socket: %v", err)
			}
			if n := strings.Count(b.log.String(), "leaving: "); n != 1 {
				t.Errorf("it said %d times that it leaves: %s", n, b.log)
			}
		})
	}
}

func TestABackendThatCannotLeaveYetSaysSoOnce(t *testing.T) {
	t.Parallel()
	b := serve(t, func(o *Options) { o.Idle = 10 * time.Millisecond })
	if err := os.Chmod(b.place.Dir, 0755); err != nil { // no longer private, so it is not used
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond) // it tries each second
	select {
	case <-b.left:
		t.Fatal("it left without the start lock, with its socket in place")
	default:
	}
	if n := strings.Count(b.log.String(), "leaving: "); n != 1 {
		t.Errorf("it said %d times why it cannot leave: %s", n, b.log)
	}
	if err := os.Chmod(b.place.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	select {
	case <-b.left:
	case <-time.After(5 * time.Second):
		t.Fatal("it never left")
	}
}

func TestATokenIsInNoErrorLogOrState(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	s := connector(t, bus, "#a@h")
	bus.say = "failed for " + token("#a@h") + " and\n" + s.a.Attachment
	s.attach(b.place)
	if s.refused == nil || s.refused.Code != link.CodeBus || strings.Contains(s.refused.Text, "secret-of-") || strings.Contains(s.refused.Text, s.a.Attachment) || !strings.Contains(s.refused.Text, "failed for") {
		t.Errorf("refused as %+v", s.refused)
	}
	bus.mu.Lock()
	bus.say = ""
	bus.mu.Unlock()
	s = connector(t, bus, "#a@h")
	s.a.Control, s.a.ResetProof = link.NewSecret("control-secret"), link.NewSecret("reset-secret")
	s.attach(b.place).initialized()
	for _, change := range []string{"k=x" + token("#a@h") + "x", token("#a@h") + "=v", "k=control-secret", "k=reset-secret", "link/delivered=x"} {
		if got := s.ask("save", change); !strings.Contains(got, "session state") {
			t.Errorf("saved %q: %s", change, got)
		}
	}
	for _, e := range s.block.Entries() {
		if e.Key != deliveredKey {
			t.Errorf("the connector was given %s", e.Key)
		}
	}
	if log := b.log.String(); strings.Contains(log, "secret-of-") || strings.Contains(log, "control-secret") {
		t.Errorf("log: %s", log)
	}
}

func TestANameHasOneAttachment(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	first := connector(t, bus, "#a@h").attach(b.place).initialized()
	second := connector(t, bus, "#a@h").attach(b.place)
	if second.refused == nil || second.refused.Code != link.CodeInUse || !second.refused.Code.Retry() {
		t.Fatalf("a second attachment: %+v", second.refused)
	}
	second.a.TakeOver = true
	second.attach(b.place).initialized()
	first.wait("the end of the connection", first.closed)
	if first.refused == nil || first.refused.Code != link.CodeReplaced || first.refused.Code.Retry() {
		t.Errorf("the one replaced: %+v", first.refused)
	}
	bus.send("#a@h", "m1")
	eventually(t, "m1", func() bool { return second.seen() == "m1" })
	// One that hangs up at once takes nothing over.
	c, err := b.place.Dial()
	if err != nil {
		t.Fatal(err)
	}
	late := connector(t, bus, "#a@h")
	late.a.TakeOver, late.a.Level = true, link.Level
	_ = link.New(c, link.Connector).Attach(late.a)
	c.Close()
	time.Sleep(400 * time.Millisecond)
	if second.ask("name", "") != `"#a@h"` {
		t.Error("the live session was ended for one that had gone")
	}
}

func TestAnIdleBackendLeavesUnlessItHoldsAMessage(t *testing.T) {
	for _, socket := range []string{"in place", "gone"} {
		t.Run("its socket "+socket, func(t *testing.T) {
			t.Parallel()
			bus := newBus(t, "#a@h")
			b := serve(t, func(o *Options) { o.Idle, o.HoldFor = 50*time.Millisecond, 600*time.Millisecond })
			a := connector(t, bus, "#a@h").attach(b.place).initialized()
			if socket == "gone" {
				if err := os.Remove(b.place.Socket()); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(200 * time.Millisecond)
			a.cut = beforeWrite
			bus.send("#a@h", "m1")
			a.wait("the cut", a.closed)
			select {
			case <-b.left:
				t.Fatal("it left with a message in hand, or with a session attached")
			case <-time.After(300 * time.Millisecond):
			}
			select {
			case <-b.left:
			case <-time.After(5 * time.Second):
				t.Fatal("it never left")
			}
			if !strings.Contains(b.log.String(), "a message for #a@h was taken and never confirmed; it is lost") {
				t.Errorf("log: %s", b.log)
			}
		})
	}
}

func TestAPlannedStopDoesNotOutstayItsTimeForTheStartLock(t *testing.T) {
	b := serve(t, func(o *Options) { o.StopWait = 200 * time.Millisecond })
	lock, err := b.place.Lock(link.LockWait)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	began := time.Now()
	b.stop()
	<-b.left
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("a stop with 0.3 s in all took %s", took)
	}
}

func TestASessionNamesItsBus(t *testing.T) {
	bus := newBus(t, "#a@h")
	b := serve(t, nil)
	s := connector(t, bus, "#a@h")
	s.a.Addr = ""
	s.attach(b.place)
	s.wait("the refusal", s.closed)
	if s.refused == nil || s.refused.Code.Retry() || !strings.Contains(s.refused.Text, "names its own bus") {
		t.Errorf("no bus address: %+v", s.refused)
	}
}

// A parent and its fork have names of their own, so taking one over leaves the
// other alone.
func TestATakeOverEndsTheSessionOfThatNameOnly(t *testing.T) {
	for _, taken := range []string{"#a@h", "#a-fork@h"} {
		bus := newBus(t, "#a@h", "#a-fork@h")
		b := serve(t, nil)
		sessions := map[string]*session{}
		for name, runtime := range map[string]string{"#a@h": "parent", "#a-fork@h": "fork"} {
			s := connector(t, bus, name)
			s.a.SessionID, s.a.RuntimeID = runtime, runtime
			sessions[name] = s.attach(b.place).initialized()
		}
		eventually(t, "both read", func() bool { return bus.waiting() == 2 })
		next := connector(t, bus, taken)
		next.a.SessionID, next.a.RuntimeID, next.a.TakeOver = "new", "new", true
		next.attach(b.place).initialized()
		lost := sessions[taken]
		lost.wait("the end of the connection", lost.closed)
		if lost.refused == nil || lost.refused.Code != link.CodeReplaced {
			t.Errorf("%s, taken over: %+v", taken, lost.refused)
		}
		sessions[taken] = next
		for name, s := range sessions {
			bus.send(name, "m-"+name)
			eventually(t, name+"'s message", func() bool { return s.seen() == "m-"+name })
		}
	}
}
