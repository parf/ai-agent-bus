package connector

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

func ping(id int) string { return fmt.Sprintf(`{"jsonrpc":"2.0","method":"ping","id":%d}`, id) }

// With an unbuffered full-duplex socket the writer cannot finish request
// two until the backend reads again. The first answer must pass it.
func TestAnswersPassBlockedRequests(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	f.send(another)
	c.expect(another)
	f.send(call)
	// Make sure a later line is waiting before the backend starts writing.
	f.send(ping(3))
	check(t, c.Answer(json.RawMessage("2"), []byte(reply)))
	f.want(reply + "\n")
	c.expect(call)
	c.expect(ping(3))
}

func TestBoundedCallsAndCrossedCancellation(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	if maxPending >= 64 {
		t.Fatal("no headroom for the backend")
	}
	for i := 1; i <= maxPending; i++ {
		f.send(ping(i))
		c.expect(ping(i))
	}
	const cancel = `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`
	f.send(cancel)
	c.expect(cancel)
	f.send(call)
	c.expect(call)
	// The cancellation needed no reply. If one does arrive it must be
	// drained without exposing it or cutting off other calls.
	check(t, c.Answer(json.RawMessage("1"), sized(1<<17)))
	check(t, c.Answer(json.RawMessage("2"), []byte(reply)))
	f.want(reply + "\n")
}

func TestCallLimitStopsReadingUntilAnAnswer(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	for i := 1; i <= maxPending; i++ {
		f.send(ping(i))
		c.expect(ping(i))
	}
	f.send(call)
	check(t, c.socket.SetReadDeadline(time.Now().Add(100*time.Millisecond)))
	var one [1]byte
	if _, err := c.socket.Read(one[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("call beyond limit sent: %v", err)
	}
	check(t, c.socket.SetReadDeadline(time.Now().Add(time.Second)))
	check(t, c.Answer(json.RawMessage("2"), []byte(reply)))
	f.want(reply + "\n")
	c.expect(call)
}

func TestOneNoticeAndGrowingPauseAcrossShortReplays(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	for i := 0; i < 3; i++ {
		start := time.Now()
		check(t, c.socket.Close())
		if i == 0 {
			f.contains(unavailable)
		}
		c, _ = f.accept()
		if time.Since(start) < firstRetry<<i {
			t.Fatal("a short replay reset the retry delay")
		}
		c.restore()
		f.handshake(c, true)
	}
	check(t, c.Message([]byte(`{"method":"ok"}`)))
	f.want("{\"method\":\"ok\"}\n")
}

func TestStartupRetriesOnlyTheUnansweredHandshake(t *testing.T) {
	f := start(t, ownID, false)
	c, _ := f.accept()
	c.restore()
	for _, method := range []string{"server/discover", "initialize"} {
		q := strings.Replace(initialize, "initialize", method, 1)
		f.send(q)
		c.expect(q)
		check(t, c.socket.Close())
		c, _ = f.accept()
		c.restore()
		c.expect(q)
		check(t, c.Answer(json.RawMessage("0"), []byte(welcome)))
		f.want(welcome + "\n")
	}
	f.send(initialized)
	c.expect(initialized)
	f.send(call)
	c.expect(call)
	check(t, c.socket.Close())
	f.contains(unknown)
}

func TestInUseRetriedWithItsOwnMessage(t *testing.T) {
	f := start(t, ownID, false)
	c, _ := f.accept()
	check(t, c.Refused(link.Refused{Code: link.CodeInUse}))
	b, _ := f.accept()
	f.send(call)
	f.want(refused(call, parentHeld))
	b.restore()
	f.handshake(b, false)
}

func TestMalformedAndLongLinesLeaveNextCallIntact(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	for _, tc := range []struct {
		line, id string
		code     int
	}{
		{"{", "null", -32700},
		{"[]", "null", -32600},
		{`{"jsonrpc":"2.0","method":"ping","id":4,"params":42}`, "4", -32600},
		{`{"jsonrpc":"2.0","method":5,"id":7}`, "7", -32600},
		{`{"jsonrpc":"2.0","method":"x","id":true}`, "null", -32600},
		{`{"id":9,"method":"ping","params":{"id":1,"arg":"` + strings.Repeat("x", link.MaxMessage) + `"}}`, "9", -32000},
	} {
		f.send(tc.line)
		var got struct {
			ID    json.RawMessage
			Error struct {
				Code    int
				Message string
			}
		}
		check(t, json.Unmarshal([]byte(f.read()), &got))
		if string(got.ID) != tc.id || got.Error.Code != tc.code || tc.code == -32000 && !strings.Contains(got.Error.Message, "16 MiB") {
			t.Fatalf("bad error for %.40q: %s %v", tc.line, got.ID, got.Error)
		}
	}
	f.send(another)
	c.expect(another)
	check(t, c.Answer(json.RawMessage("2"), []byte(reply)))
	f.want(reply + "\n")
}

func TestErrorExitClearsFaceMark(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	check(t, os.Remove(f.file))
	check(t, c.socket.Close())
	f.contains(unavailable)
	select {
	case socket := <-f.backend:
		defer socket.Close()
	case <-time.After(time.Second):
		t.Fatal("no attempt to reopen the session")
	}
	if err := <-f.done; !errors.Is(err, errSession) {
		t.Fatalf("missing session file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(f.file), "face-"+strconv.Itoa(os.Getpid()))); !os.IsNotExist(err) {
		t.Fatal("mark still present")
	}
}

func TestCancellationsAndRepliesPassAFullQueue(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	for i := 1; i <= maxPending; i++ {
		f.send(ping(i))
		c.expect(ping(i))
	}
	var burst strings.Builder
	for i := 1; i < maxWaiting; i++ {
		fmt.Fprintln(&burst, ping(99+i))
	}
	tool := func(id string) string { return strings.Replace(another, "2}", id+"}", 1) }
	fmt.Fprintln(&burst, tool("400"))
	fmt.Fprintln(&burst, tool("500"))
	sent := make(chan error, 1)
	go func() { _, err := io.WriteString(f.input, burst.String()); sent <- err }()
	f.want(refused(tool("500"), "connector at capacity; request not sent, try again later"))
	check(t, <-sent)
	// Cancel the first waiting request before an open slot is freed.
	const skip = `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":100}}`
	f.send(skip)
	c.expect(skip)
	f.send(reply)
	c.expect(reply)
	f.send(cancelSecond)
	c.expect(cancelSecond)
	c.expect(ping(101))
	// No ordinary call follows Quiet, including the refused call.
	check(t, c.Signal(link.TypeStopping))
	c.next(link.TypeQuiet)
	for i := 2; i < maxWaiting-1; i++ {
		f.want(refused(ping(100+i), unavailable))
	}
	f.want(refused(tool("400"), unavailable))
}

func TestATakeoverAnswersWhatWasSentAndWhatStillWaits(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	f.send(another)
	c.expect(another)
	for i := 1; i < maxPending; i++ {
		f.send(ping(100 + i))
		c.expect(ping(100 + i))
	}
	f.send(call) // no slot is free
	const cancel = `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":9}}`
	f.send(cancel)
	c.expect(cancel) // so the call has been read too
	f.evict <- syscall.SIGUSR2
	c.next(link.TypeDetach)
	f.want(refused(call, parentTaken))
	left := map[string]bool{refused(another, unknown): true}
	for i := 1; i < maxPending; i++ {
		left[refused(ping(100+i), unknown)] = true
	}
	for len(left) > 0 {
		got := f.read()
		if !left[got] {
			t.Fatalf("unexpected: %s", got)
		}
		delete(left, got)
	}
	f.contains(parentTaken)
}

func TestCancelledStringIDCanBeEscaped(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	f.send(call)
	c.expect(call)
	const cancel = `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"\u0061"}}`
	f.send(cancel)
	c.expect(cancel)
	check(t, c.AnswerConfirmed(json.RawMessage(`"a"`), 8, []byte(`{"jsonrpc":"2.0","id":"a","result":true}`)))
	f.send(another)
	c.expect(another)
	check(t, c.Answer(json.RawMessage("2"), []byte(reply)))
	f.want(reply + "\n")
}
