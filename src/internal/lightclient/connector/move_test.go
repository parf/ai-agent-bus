package connector

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

const (
	third       = `{"jsonrpc":"2.0","method":"tools/call","id":3}`
	thirdReply  = `{"jsonrpc":"2.0","id":3,"result":{}}`
	callReply   = `{"jsonrpc":"2.0","id":"a","result":{}}`
	cancelCall  = `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"a"}}`
	unknownCall = "Error: " + unknown
)

// renamed has the session's backend end its attachment after a rename, with a call
// still open, and returns the connection under the new name beside it.
func (f *fixture) renamed(c *stub, name string, state ...link.Change) *stub {
	f.t.Helper()
	snapshot(f.t, f.file, name, token, false)
	check(f.t, c.Signal(link.TypeStopping))
	c.next(link.TypeQuiet)
	n, a := f.accept()
	if a.Name != name || a.Attachment == "" {
		f.t.Fatalf("it came back as %s", a.Name)
	}
	n.restore(state...)
	f.handshake(n, true)
	return n
}

func (f *fixture) silent() {
	f.t.Helper()
	select {
	case b := <-f.output:
		f.t.Fatalf("nothing was to come, and got %.150q", b)
	case <-time.After(50 * time.Millisecond):
	}
}

// ended says that the connector has hung up.
func (c *stub) ended() {
	c.t.Helper()
	for {
		p, err := c.Next()
		if err != nil {
			return
		}
		if p.Type != link.TypeDetach {
			c.t.Fatalf("got %s, want the end", p.Type)
		}
	}
}

func TestACallOpenAtARenameIsAnsweredWhileTheNewConnectionWorks(t *testing.T) {
	f := start(t, "", false)
	old := f.live()
	f.send(call)
	old.expect(call)
	now := f.renamed(old, "#new")
	f.send(another)
	now.expect(another)
	check(t, now.Answer(json.RawMessage("2"), []byte(reply)))
	f.want(reply + "\n")
	// The new one cannot answer for the old one, nor the old one twice.
	check(t, now.Answer(json.RawMessage(`"a"`), []byte(callReply)))
	f.silent()
	check(t, old.AnswerConfirmed(json.RawMessage(`"a"`), 7, []byte(callReply)))
	f.want(callReply + "\n")
	if got, err := link.Decode[link.Confirm](old.next(link.TypeConfirm)); err != nil || got.Seq != 7 {
		t.Fatalf("the old connection was confirmed %+v, %v", got, err)
	}
	check(t, old.Answer(json.RawMessage(`"a"`), []byte(callReply)))
	f.silent()
	check(t, old.Signal(link.TypeBye))
	old.ended()
	f.send(third)
	now.expect(third)
	check(t, now.Answer(json.RawMessage("3"), []byte(thirdReply)))
	f.want(thirdReply + "\n")
	f.silent()
}

func TestTheEndOfTheOldConnectionFailsItsOwnCallsAlone(t *testing.T) {
	f := start(t, "", false)
	old := f.live()
	f.send(call)
	old.expect(call)
	now := f.renamed(old, "#new")
	f.send(another)
	now.expect(another)
	old.socket.Close()
	f.contains(unknownCall)
	f.silent()
	check(t, now.Answer(json.RawMessage("2"), []byte(reply)))
	f.want(reply + "\n")
}

func TestACancellationGoesWhereItsCallIs(t *testing.T) {
	f := start(t, "", false)
	old := f.live()
	f.send(call)
	old.expect(call)
	now := f.renamed(old, "#new")
	f.send(cancelCall)
	old.expect(cancelCall)
	// The id is free again, and the old connection's late answer is not the new call's.
	f.send(call)
	now.expect(call)
	check(t, old.Answer(json.RawMessage(`"a"`), []byte(callReply)))
	f.silent()
	check(t, now.Answer(json.RawMessage(`"a"`), []byte(callReply)))
	f.want(callReply + "\n")
}

func TestEachRenameKeepsTheCallsOfTheOnesBefore(t *testing.T) {
	f := start(t, "", false)
	first := f.live()
	f.send(call)
	first.expect(call)
	second := f.renamed(first, "#second")
	f.send(another)
	second.expect(another)
	last := f.renamed(second, "#parent") // and back again
	f.send(third)
	last.expect(third)
	for _, x := range []struct {
		c         *stub
		id, reply string
	}{{second, "2", reply}, {last, "3", thirdReply}, {first, `"a"`, callReply}} {
		check(t, x.c.Answer(json.RawMessage(x.id), []byte(x.reply)))
		f.want(x.reply + "\n")
	}
}

// The connection between two renames may have nothing open, and then ends at once.
func TestASecondRenameWithNothingOpenKeepsTheFirstCall(t *testing.T) {
	f := start(t, "", false)
	first := f.live()
	f.send(call)
	first.expect(call)
	second := f.renamed(first, "#second")
	snapshot(t, f.file, "#third", token, false)
	check(t, second.Signal(link.TypeStopping))
	second.next(link.TypeQuiet)
	last, _ := f.accept()
	check(t, second.Signal(link.TypeBye))
	last.restore()
	f.handshake(last, true)
	f.silent()
	check(t, first.Answer(json.RawMessage(`"a"`), []byte(callReply)))
	f.want(callReply + "\n")
}

// A second rename that fails, or a planned stop, ends the connection with the name as it
// is. The next one may be refused for a while.
func TestAnEndWithoutANewNameKeepsTheFirstCall(t *testing.T) {
	f := start(t, "", false)
	first := f.live()
	f.send(call)
	first.expect(call)
	second := f.renamed(first, "#second")
	check(t, second.Signal(link.TypeStopping))
	second.next(link.TypeQuiet)
	check(t, second.Signal(link.TypeBye))
	refusing, _ := f.accept()
	check(t, refusing.Refused(link.Refused{Code: link.CodeStopping}))
	f.contains(unavailable)
	last, _ := f.accept()
	last.restore()
	f.handshake(last, true)
	f.silent()
	check(t, first.Answer(json.RawMessage(`"a"`), []byte(callReply)))
	f.want(callReply + "\n")
	f.send(another)
	last.expect(another)
}

// A connection that is lost is said to be, and its own call alone ends with it.
func TestALostConnectionKeepsTheFirstCall(t *testing.T) {
	f := start(t, "", false)
	first := f.live()
	f.send(call)
	first.expect(call)
	second := f.renamed(first, "#second")
	f.send(another)
	second.expect(another)
	second.socket.Close()
	f.want(refused(another, unknown))
	f.contains(unavailable)
	last, _ := f.accept()
	last.restore()
	f.handshake(last, true)
	check(t, first.Answer(json.RawMessage(`"a"`), []byte(callReply)))
	f.want(callReply + "\n")
}

// More calls than a connection takes at once: those not sent yet are answered too when
// it is lost, and later ones have room.
func TestALostConnectionAnswersTheCallsNotSentYet(t *testing.T) {
	f := start(t, "", false)
	first := f.live()
	f.send(call)
	first.expect(call)
	second := f.renamed(first, "#second")
	for id := 100; id < 100+maxPending-1; id++ {
		f.send(ping(id))
		second.expect(ping(id))
	}
	const late = 3
	for id := 200; id < 200+late; id++ {
		f.send(ping(id))
	}
	f.send(`{"jsonrpc":"2.0","method":"ping"}`) // sent at once, so those before it have been read
	second.expect(`{"jsonrpc":"2.0","method":"ping"}`)
	second.socket.Close()
	unsent, open := 0, 0
	for range late + maxPending - 1 {
		if got := f.read(); strings.Contains(got, unavailable) {
			unsent++
		} else if strings.Contains(got, unknown) {
			open++
		} else {
			t.Fatalf("got %.150q", got)
		}
	}
	if unsent != late || open != maxPending-1 {
		t.Errorf("%d said to be not sent, %d unknown", unsent, open)
	}
	f.contains(unavailable) // the notice
	last, _ := f.accept()
	last.restore()
	f.handshake(last, true)
	f.send(another)
	last.expect(another)
	check(t, first.Answer(json.RawMessage(`"a"`), []byte(callReply)))
	f.want(callReply + "\n")
}

func TestTheRuntimesEndEndsBothConnections(t *testing.T) {
	f := start(t, "", false)
	old := f.live()
	f.send(call)
	old.expect(call)
	now := f.renamed(old, "#new")
	f.input.Close()
	old.ended()
	now.ended()
}

// A take-over ends both too, and the open call is answered.
func TestATakeOverAfterARenameEndsBothConnections(t *testing.T) {
	f := start(t, "", false)
	old := f.live()
	f.send(call)
	old.expect(call)
	now := f.renamed(old, "#new")
	check(t, now.Refused(link.Refused{Code: link.CodeReplaced}))
	f.contains(unknownCall)
	old.ended()
}

// What the old connection changes after the new one has the state is the backend's
// to pass on.
func TestTheStateIsTheNewConnections(t *testing.T) {
	f := start(t, "", false)
	old := f.live()
	one, two := link.Change{Key: "k", Value: []byte("1")}, link.Change{Key: "late", Value: []byte("2")}
	check(t, old.State(one))
	f.send(call)
	old.expect(call)
	now := f.renamed(old, "#new", one)
	check(t, old.State(two))
	check(t, old.State(link.Change{Key: "large", Value: make([]byte, 2*link.MaxPiece)}))
	check(t, old.Answer(json.RawMessage(`"a"`), []byte(callReply)))
	f.want(callReply + "\n")
	now.socket.Close()
	f.contains(unavailable)
	next, _ := f.accept()
	next.restore(one)
}

// Without another name in the file it is a planned stop, or a rename that failed:
// the backend may not take a second connection.
func TestAStopWithoutANewNameWaitsForItsEnd(t *testing.T) {
	f := start(t, "", false)
	old := f.live()
	f.send(call)
	old.expect(call)
	check(t, old.Signal(link.TypeStopping))
	old.next(link.TypeQuiet)
	select {
	case <-f.backend:
		t.Fatal("it came a second time")
	case <-time.After(2 * besideAfter):
	}
	check(t, old.Answer(json.RawMessage(`"a"`), []byte(callReply)))
	f.want(callReply + "\n")
	check(t, old.Signal(link.TypeBye))
	next, _ := f.accept()
	next.restore()
}

// justEnded is a session's context in the moment after its end, before the contexts
// made from it have ended too.
type justEnded struct{ context.Context }

func (justEnded) Err() error { return context.Canceled }

func TestTheSessionsEndIsToldAtOnce(t *testing.T) {
	for _, c := range []struct {
		what string
		ctx  context.Context
		told bool
	}{{"the session ends", justEnded{t.Context()}, true}, {"only the connection ends", t.Context(), false}} {
		a, b := net.Pipe()
		defer b.Close()
		check(t, b.SetDeadline(time.Now().Add(3*time.Second)))
		on := (&peer{a, link.New(a, link.Connector)}).open(c.ctx)
		go on.close()
		p, err := link.New(b, link.Backend).Next()
		if told := err == nil && p.Type == link.TypeDetach; told != c.told {
			t.Errorf("%s: told %v, %v", c.what, told, err)
		}
	}
}
