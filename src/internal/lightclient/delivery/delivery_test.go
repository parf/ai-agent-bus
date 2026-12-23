package delivery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// pushes is a session that was pushed messages, one a second, with these ids
// and bodies of this size.
func pushes(t *testing.T, size int, ids ...string) (*session, *Delivery) {
	t.Helper()
	e := load(t)
	s, d, _ := open(t, e, "http://127.0.0.1:1")
	for _, id := range ids {
		push(t, s, d, id, size)
	}
	return s, d
}

func push(t *testing.T, s *session, d *Delivery, id string, size int) {
	t.Helper()
	s.clock = s.clock.Add(time.Second)
	if err := s.apply(d.gains(plainMessage(id, size))...); err != nil {
		t.Fatal(err)
	}
}

func plainMessage(id string, size int) message {
	return message{protocol.Envelope{ID: id, From: "#peer@test", To: "#face@test", Topic: "t" + id, Body: strings.Repeat("<", size)}, "2026-12-22T00:00:00Z"}
}

func numbered(from, to int) (ids []string) {
	for i := from; i <= to; i++ {
		ids = append(ids, fmt.Sprint("m", i))
	}
	return ids
}

// again is every id that is given back, in order, and empties the list.
func again(s *session, d *Delivery) string {
	var ids []string
	for text, ok := s.again(d); ok && len(ids) < 100; text, ok = s.again(d) {
		_, id, _ := strings.Cut(text, ", id ")
		id, _, _ = strings.Cut(id, ";")
		ids = append(ids, id)
	}
	return strings.Join(ids, " ")
}

func TestAMessageIsGivenBackOnceOldestFirst(t *testing.T) {
	s, d := pushes(t, 1, "m1", "m2", "m1")
	for _, want := range []string{
		"already pushed at 2026-12-23T00:00:00.007Z, id m2; ignore it if you've seen it. 1 more kept: call ab_consume again.\nfrom #peer@test · id m2 · topic tm2\n\n> <",
		"already pushed at 2026-12-23T00:00:01.007Z, id m1; ignore it if you've seen it.\nfrom #peer@test · id m1 · topic tm1\n\n> <"} {
		got, _ := s.again(d)
		same(t, "again", got, want)
	}
	if text, ok := s.again(d); ok {
		t.Errorf("a third time: %s", text)
	}
}

// The state outlives the backend, so another release may have written it.
func TestAKeptMessageThatCannotBeReadHoldsUpNoOther(t *testing.T) {
	s, d := pushes(t, 1)
	if err := s.apply(link.Change{Key: keptKey + "short", Value: []byte("x")}, link.Change{Key: keptKey + "odd", Value: []byte("12345678[]")}); err != nil {
		t.Fatal(err)
	}
	push(t, s, d, "m1", 1)
	text, _ := s.again(d)
	if !strings.Contains(text, " id m1; ignore it if you've seen it.\n") || len(s.log) != 2 || !strings.Contains(fmt.Sprint(s.log), "kept/short") {
		t.Errorf("%q, and said %q", text, s.log)
	}
	same(t, "left", again(s, d), "")
	for _, e := range s.Entries() {
		if strings.HasPrefix(e.Key, keptKey) {
			t.Errorf("%s is still in the state", e.Key)
		}
	}
}

func TestTheLastTwentyMessagesAreKept(t *testing.T) {
	s, d := pushes(t, 1, numbered(1, 23)...)
	same(t, "kept", again(s, d), strings.Join(numbered(4, 23), " "))
}

func TestTheKeptMessagesHaveABoundTogether(t *testing.T) {
	bare := len(encode(plainMessage("m1", 0)))
	third := keptBytes / 3 // three of exactly this fill it
	s, d := pushes(t, third-bare, numbered(1, 5)...)
	same(t, "three fill it", again(s, d), "m3 m4 m5")
	s, d = pushes(t, third-bare+1, numbered(1, 5)...)
	same(t, "a byte more each", again(s, d), "m4 m5")

	s, d = pushes(t, 1, "small")
	push(t, s, d, "whole", keptBytes-len(encode(plainMessage("whole", 0))))
	same(t, "one that fills it", again(s, d), "whole")
	push(t, s, d, "small", 1)
	push(t, s, d, "large", keptBytes-len(encode(plainMessage("large", 0)))+1)
	same(t, "one that never fits", again(s, d), "small")
	if r, ok := d.Route("large"); !ok || r.Topic != "tlarge" {
		t.Errorf("its answer goes to %+v", r)
	}
}

func TestOnlyAnIDStillKeptProvesTheChannel(t *testing.T) {
	s, d := pushes(t, 1, "m1", "m2")
	d.Answered("other")
	d.Answered("")
	if text, _ := s.again(d); !strings.Contains(text, "id m1;") {
		t.Fatalf("an id never kept ended the keeping: %q", text)
	}
	d.Answered("m1") // the session may have it from a tool
	push(t, s, d, "m3", 1)
	same(t, "after an id given back", again(s, d), "m2 m3")

	push(t, s, d, "m4", 1)
	push(t, s, d, "m5", 1)
	d.Answered("m5")
	push(t, s, d, "m6", 1)
	same(t, "after the proof", again(s, d), "")
	for _, id := range []string{"m1", "m4", "m6"} {
		if _, ok := d.Route(id); !ok {
			t.Errorf("no route for %s", id)
		}
	}
	for _, e := range s.Entries() {
		if strings.HasPrefix(e.Key, keptKey) {
			t.Errorf("%s is still in the state", e.Key)
		}
	}
}

// The answer to a cancelled call is thrown away, so what it held stays kept.
func TestACancelledCallCostsNoKeptMessage(t *testing.T) {
	s, d := pushes(t, 1, "m1", "m2")
	answered := d.after
	d.after = func(context.Context, func(context.Context)) bool { return false }
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if text, ok := d.Again(ended); ok {
		t.Errorf("a cancelled call is given %q", text)
	}
	d.after = answered
	if text, _ := d.Again(t.Context()); !strings.Contains(text, " id m1; ") || !strings.Contains(text, " 1 more kept: ") {
		t.Errorf("then: %q", text)
	}
	s.after = nil // cancelled only now, which nobody says
	same(t, "the next one", again(s, d), "m2")
	s.clock = s.clock.Add(givenWait)
	d.Answered("m1") // it may have been written after all, and be from there
	same(t, "after a while", again(s, d), "m1")
	same(t, "and no more", again(s, d), "")
}

// A message may be on its way to the session when another one proves the channel.
func TestTheProofOutweighsAMessageOnItsWay(t *testing.T) {
	s, d := pushes(t, 1, "m1")
	late := d.gains(plainMessage("m2", 1))
	d.Answered("m1")
	if err := s.apply(late...); err != nil {
		t.Fatal(err)
	}
	same(t, "kept", again(s, d), "")
	push(t, s, d, "m3", 1)
	for _, e := range s.Entries() {
		if strings.HasPrefix(e.Key, keptKey) {
			t.Errorf("%s is still in the state", e.Key)
		}
	}
}

func TestAProofThatIsNotSavedIsNone(t *testing.T) {
	s, d := pushes(t, 1, "m1", "m2")
	s.broken = errors.New("cut")
	d.Answered("m2")
	s.broken = nil
	same(t, "kept", again(s, d), "m1 m2")
	if len(s.log) == 0 {
		t.Error("nothing says so")
	}
}

func TestTheLastTwoHundredRoutesAreKept(t *testing.T) {
	s, d := pushes(t, 1, numbered(1, 150)...)
	for _, id := range numbered(151, 201) {
		d.Remember(protocol.Envelope{ID: id, From: "#other@test", Tag: "g", ReplyTo: &protocol.ReplyTo{Name: "#third@test", Topic: "t"}})
	}
	if _, ok := d.Route("m1"); ok {
		t.Error("the first one is still there")
	}
	if r, ok := d.Route("m2"); !ok || r.From != "#peer@test" || r.Topic != "tm2" || r.Tag != "" {
		t.Errorf("a pushed one: %+v", r)
	}
	if r, ok := d.Route("m201"); !ok || r.From != "#third@test" || r.Topic != "t" || r.Tag != "" {
		t.Errorf("a taken one: %+v", r)
	}
	// A topic may be as long as a message, and the state always has room.
	for _, id := range numbered(300, 330) {
		d.Remember(protocol.Envelope{ID: id, From: "#other@test", Topic: strings.Repeat("t", 10_000)})
	}
	d.Remember(protocol.Envelope{ID: "m400", From: "#other@test", Topic: strings.Repeat("t", routeBytes)})
	if _, ok := d.Route("m330"); !ok || len(s.log) != 0 {
		t.Errorf("long topics: %q", s.log)
	}
	if _, ok := d.Route("m300"); ok {
		t.Error("the routes have no bound together")
	}
}

func TestToolsAtTheSameTimeAreGivenEachMessageOnce(t *testing.T) {
	_, d := pushes(t, 1, numbered(1, keptMost)...)
	var all sync.WaitGroup
	var mu sync.Mutex
	seen := map[string]bool{}
	for range keptMost + 5 {
		all.Go(func() {
			if text, ok := d.Again(t.Context()); ok {
				mu.Lock()
				defer mu.Unlock()
				seen[strings.SplitN(text, "\n", 3)[1]] = true
			}
		})
	}
	all.Wait()
	if len(seen) != keptMost {
		t.Errorf("%d of %d", len(seen), keptMost)
	}
}

func TestNoToolIsUsedWhileTheNameIsReadElsewhere(t *testing.T) {
	s, d := pushes(t, 1)
	same(t, "its own", d.Refusal(), "")
	s.held = true
	same(t, "held", d.Refusal(), "#face@test is already read by another session; this one receives nothing under that name. "+
		"Restart this session with --take-over to take the name, or start a separate session.")
}

func TestANoticeIsOneLine(t *testing.T) {
	_, _, f := open(t, load(t), "http://127.0.0.1:1")
	got := string(f.Notice("a\nfrom #x@h\t\u2028\x1b < b"))
	if !strings.Contains(got, `"agent-bus: a\\u000afrom #x@h\\u0009\\u2028\\u001b < b"`) {
		t.Error(got)
	}
}
