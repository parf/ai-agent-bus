package launcher

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/busclient"
)

func TestNobodyReadsTheName(t *testing.T) {
	defer func(was struct{ every, most time.Duration }) { readerTimes = was }(readerTimes)
	readerTimes.every, readerTimes.most = 10*time.Millisecond, 150*time.Millisecond
	o := newOffice(t)
	h := o.hold("old", nil)
	var mu sync.Mutex
	marked := false
	deaf := func(is bool) { mu.Lock(); defer mu.Unlock(); marked = is }
	var start func(context.Context) error
	watch := func(runtime string) (stop func()) {
		h.Bindings.runtime = runtime
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { h.watchReaders(ctx, start, deaf); close(done) }()
		return func() { cancel(); <-done }
	}
	// is waits for the marker, and for n lines in all.
	is := func(what string, want bool, n int, last string) {
		t.Helper()
		var now bool
		var lines []string
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			mu.Lock()
			now = marked
			mu.Unlock()
			if lines = h.lines(); now == want && len(lines) >= n {
				break
			}
		}
		if now != want || len(lines) != n || n > 0 && !strings.Contains(lines[n-1], last) {
			t.Fatalf("%s: marked %v, %q", what, now, lines)
		}
	}
	quiet := func(what string, want bool, n int) {
		t.Helper()
		time.Sleep(2 * readerTimes.most)
		is(what, want, n, "")
	}
	read := func() (stop func()) {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); h.named.Bus.Consume(ctx, busclient.Read{Wait: time.Minute}) }()
		return func() { cancel(); <-done }
	}

	from := time.Now()
	stop := watch("claude")
	is("nobody", true, 1, "nobody reads "+mine+"; its messages wait")
	if took := time.Since(from); took < readerTimes.most {
		t.Error("said after", took)
	}
	if line := h.lines()[0]; !strings.Contains(line, "/mcp") {
		t.Error("Claude's:", line)
	}
	quiet("said once", true, 1)
	leave := read()
	is("somebody", false, 2, mine+" is read again")
	quiet("somebody still", false, 2)
	leave()
	is("nobody again", true, 3, "nobody reads")
	stop()

	// The next program has its own time, and its own line.
	stop = watch("codex")
	is("a new program", true, 4, "nobody reads")
	if line := h.lines()[3]; strings.Contains(line, "/mcp") {
		t.Error("Codex':", line)
	}
	stop()

	// A runtime that can start them is asked first, once for each loss.
	asked := 0
	start = func(ctx context.Context) error {
		if _, limited := ctx.Deadline(); !limited {
			t.Error("without a limit")
		}
		asked++
		return errors.New("no\nserver")
	}
	stop = watch("codex")
	is("asked first", true, 6, "the bus tools are not started again: no server")
	is("then the person", true, 7, "or resume it there with `ab-codex resume old`")
	quiet("once", true, 7)
	leave = read()
	is("somebody", false, 8, "is read again")
	leave()
	is("a new loss", true, 11, "ab-codex resume old")
	stop()
	if asked != 2 {
		t.Error("asked", asked, "times")
	}
	start = nil

	// A bus that is away says nothing about readers.
	o.fail("/lookup", 0, beforeHow)
	stop = watch("codex")
	quiet("without the bus", false, 11)
	o.fail("", 0, "")
	is("the bus is back", true, 12, "nobody reads")
	stop()

	// The launcher has the message that the light client waits with.
	h.mu.Lock()
	h.held = []Message{{ID: "1"}}
	h.mu.Unlock()
	stop = watch("codex")
	quiet("a message waits", false, 12)
	h.mu.Lock()
	h.held = nil
	h.env["AGENT_BUS_LOST"] = "1"
	h.mu.Unlock()
	quiet("taken over", false, 12)
	stop()
}

func TestTheWayBackNamesNoMadeUpConversation(t *testing.T) {
	h := &Held{Bindings: Bindings{runtime: "agy"}, Cwd: "/work", Session: MadeUp + "abc"}
	if says := h.resuming(); says != "start `ab-agy` again in /work" {
		t.Error("before the first bind:", says)
	}
	h.Session = "11111111-2222-3333-4444-555555555555"
	if says := h.resuming(); !strings.Contains(says, "`ab-agy --conversation "+h.Session+"`") {
		t.Error("after it:", says)
	}
}

// New bus tools have as long as the launcher before this one gave them: 30 seconds
// for each of two steps. Nobody waits for them once the program has ended.
func TestNewBusToolsHaveTime(t *testing.T) {
	defer func(was struct{ every, most time.Duration }) { readerTimes = was }(readerTimes)
	readerTimes.every, readerTimes.most = 10*time.Millisecond, 50*time.Millisecond
	h := newOffice(t).hold("old", nil)
	ctx, ended := context.WithCancel(t.Context())
	left, done := make(chan time.Duration, 1), make(chan struct{})
	go func() {
		defer close(done)
		h.watchReaders(ctx, func(ctx context.Context) error {
			end, _ := ctx.Deadline()
			left <- time.Until(end)
			<-ctx.Done()
			return ctx.Err()
		}, func(bool) {})
	}()
	if has := <-left; has < 59*time.Second {
		t.Error("they have only", has)
	}
	ended()
	if !closed(done, 5*time.Second) {
		t.Error("it waits for them after the program's end")
	}
}

// A long rename keeps the bus tools from reading. They get their time after it.
func TestReadersAfterALongRename(t *testing.T) {
	defer func(was struct{ every, most time.Duration }) { readerTimes = was }(readerTimes)
	readerTimes.every, readerTimes.most = 10*time.Millisecond, 2*time.Second
	h := newOffice(t).hold("old", nil)
	ctx, cancel := context.WithCancel(t.Context())
	done, marked := make(chan struct{}), make(chan bool, 99)
	go func() { h.watchReaders(ctx, nil, func(is bool) { marked <- is }); close(done) }()
	if <-marked {
		t.Error("marked at the start")
	}
	h.mu.Lock() // as Rename does
	time.Sleep(readerTimes.most + 100*time.Millisecond)
	h.mu.Unlock()
	time.Sleep(200 * time.Millisecond)
	cancel()
	<-done
	if len(marked) != 0 || len(h.lines()) != 0 {
		t.Errorf("right after it: %q", h.lines())
	}
}
