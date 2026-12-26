package launcher

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func (h *holding) lines() []string {
	h.saying.Lock()
	defer h.saying.Unlock()
	return append([]string(nil), h.said...)
}

var usual = pauses

func init() {
	pauses.first, pauses.most, pauses.refused, pauses.ending = time.Millisecond, 5*time.Millisecond, 20*time.Millisecond, 20*time.Millisecond
}

func TestWhatBecomesOfAMessage(t *testing.T) {
	refusal := errors.New("no such\nconversation")
	for _, c := range []struct {
		what    string
		answers []error // the runtime's, one for each time
		says    string
	}{
		{"yes", []error{nil}, ""},
		{"not now, for long", []error{ErrNotNow, ErrNotNow, ErrNotNow, fmt.Errorf("its first turn: %w", ErrNotNow), ErrNotNow, nil}, ""},
		{"nobody knows", []error{fmt.Errorf("%w: 15 s are over", ErrUnknown)}, "message m1 from #peer may not have arrived, and is not sent again: the runtime did not say whether the message arrived: 15 s are over"},
		{"out of time", []error{context.DeadlineExceeded}, "message m1 from #peer may not have arrived, and is not sent again: context deadline exceeded"},
		{"refused, then yes", []error{refusal, refusal, nil}, ""},
		{"cut off, by a runtime that knows the id again", []error{errors.Join(ErrNotNow, context.Canceled), nil}, ""},
		{"refused", []error{refusal, ErrNotNow, refusal, refusal}, "message m1 from #peer is dropped after 3 tries: no such conversation"},
	} {
		h := newOffice(t).hold("s", nil)
		h.running()
		var given []Message
		h.Give = func(_ context.Context, _ string, m Message) error {
			given = append(given, m)
			return c.answers[len(given)-1]
		}
		m := Message{ID: "m1", From: "#peer", Text: "the secret text"}
		done, again := h.Deliver(m), h.Deliver(m) // brought once more, it is known
		if !done || !again || len(given) != len(c.answers) || given[0] != m {
			t.Errorf("%s: done %v, then %v; given %d times, or changed", c.what, done, again, len(given))
		}
		h.nameHeld()
		if said := strings.Join(h.lines(), "|"); said != c.says {
			t.Errorf("%s: it says %q", c.what, said)
		}
		// The refusals of one do not count for the next.
		n, began := 0, time.Now()
		h.Give = func(context.Context, string, Message) error { n++; return refusal }
		h.Deliver(Message{ID: "m2", Text: "x"})
		if n != deliverTries || time.Since(began) < 2*pauses.refused {
			t.Errorf("%s: the next one was tried %d times in %s", c.what, n, time.Since(began))
		}
	}
	// So that a short hiccup of the runtime drops nothing.
	if spread := (deliverTries - 1) * usual.refused; spread < 9*time.Second || spread > 15*time.Second {
		t.Error("the refusals are spread over", spread)
	}
}

// brings has m delivered, and says when that is done.
func (h *holding) brings(id string) <-chan struct{} {
	done := make(chan struct{})
	go func() { h.Deliver(Message{ID: id, From: "#peer", Text: "x"}); close(done) }()
	return done
}

func TestWhenASessionTakesNoMessage(t *testing.T) {
	h := newOffice(t).hold("s", nil)
	to := make(chan string, 9)
	h.Give = func(_ context.Context, session string, _ Message) error { to <- session; return nil }
	waits := func(when string, change func()) {
		t.Helper()
		done := h.brings(when)
		if closed(done, 50*time.Millisecond) {
			t.Error(when, "it was taken")
		}
		change()
		if !closed(done, 5*time.Second) {
			t.Fatal(when, "it never came")
		}
		if got := <-to; got != h.conversation() {
			t.Error(when, "it went to", got)
		}
	}
	waits("before the program runs", func() { h.running() })
	h.mu.Lock()
	h.committed = &armedReset{}
	h.mu.Unlock()
	waits("once a reset is certain", func() {
		h.stopped()
		time.Sleep(20 * time.Millisecond) // between two conversations
		if len(to) != 0 {
			t.Error("given between two conversations")
		}
		if _, err := h.move(context.Background()); err != nil {
			t.Error(err)
		}
		h.running()
	})
	if err := h.Rebind(night); err != nil {
		t.Error(err)
	}
	waits2 := h.brings("once its own id is known")
	if !closed(waits2, 5*time.Second) || <-to != night {
		t.Error("not given to", night)
	}
	h.mu.Lock()
	h.env["AGENT_BUS_LOST"] = "1"
	h.mu.Unlock()
	if !closed(h.brings("lost"), 5*time.Second) || len(to) != 0 || strings.Join(h.lines(), "") != "message lost from #peer may not have been delivered; ask its sender to send it again" {
		t.Errorf("after a take-over: given %d times, %q", len(to), h.lines())
	}
}

// What nobody took is named at the end, once the terminal is the person's again.
func TestAMessageThatNobodyTook(t *testing.T) {
	h := newOffice(t).hold("s", nil)
	h.running()
	h.Give = func(context.Context, string, Message) error { return ErrNotNow }
	was := pauses
	defer func() { pauses = was }()
	pauses.first = time.Minute // the end is not kept waiting by it
	done := h.brings("m1")
	time.Sleep(20 * time.Millisecond)
	h.End()
	if !closed(done, 5*time.Second) || len(h.lines()) != 0 {
		t.Error("the end did not end it, or spoke too early:", h.lines())
	}
	h.nameHeld()
	h.nameHeld()
	if said := strings.Join(h.lines(), "|"); said != "message m1 from #peer"+goesOn {
		t.Error(said)
	}
}

const goesOn = " may not have been delivered; the next session of this name gets it"

// The bus keeps a message until the light client hears that it is done with (204), and
// gives it to the next session otherwise. So while a session ends, only what has arrived
// is done with, however often the light client comes.
func TestTheEndLeavesTheBusWhatNobodyHas(t *testing.T) {
	was := pauses
	defer func() { pauses = was }()
	pauses.refused, pauses.ending = time.Minute, time.Minute
	for _, c := range []struct {
		what   string
		give   func(context.Context) error
		status int
		says   string
	}{
		{"not wanted now", func(context.Context) error { return ErrNotNow }, 503, "message m1 from p" + goesOn},
		{"refused", func(context.Context) error { return errors.New("no") }, 503, "message m1 from p" + goesOn},
		{"cut off, and perhaps there", func(ctx context.Context) error { <-ctx.Done(); return ErrUnknown }, 503, "message m1 from p" + goesOn},
		{"cut off a while before the end", func(context.Context) error { return ErrUnknown }, 503, "message m1 from p" + goesOn},
		{"it arrives in time", func(context.Context) error { time.Sleep(50 * time.Millisecond); return nil }, 204, ""},
	} {
		h := newOffice(t).hold("s", nil)
		h.running()
		there, first := make(chan struct{}, 999), make(chan int, 1)
		h.Give = func(ctx context.Context, _ string, _ Message) error { there <- struct{}{}; return c.give(ctx) }
		bring := func(id string) int {
			status, _ := h.post("/deliver", "Bearer "+h.control.key, `{"message_id":"`+id+`","from":"p","text":"the secret"}`)
			return status
		}
		go func() { first <- bring("m1") }()
		<-there
		time.Sleep(20 * time.Millisecond)
		h.End()
		got := []int{<-first, bring("m1")}
		h.nameHeld()
		if got = append(got, bring("m1"), bring("m2")); !slices.Equal(got, []int{c.status, c.status, c.status, 503}) {
			t.Errorf("%s: the light client hears %d", c.what, got)
		}
		if said := strings.Join(h.lines(), "|"); said != c.says {
			t.Errorf("%s: %q", c.what, said)
		}
	}
}

// The one being given hangs beyond the end, and the next one waits for it: neither is
// done with.
func TestAMessageBehindOneThatHangs(t *testing.T) {
	h := newOffice(t).hold("s", nil)
	h.running()
	there, free, got := make(chan struct{}), make(chan struct{}), make(chan bool, 2)
	h.Give = func(context.Context, string, Message) error { close(there); <-free; return ErrUnknown }
	bring := func(id string) { got <- h.Deliver(Message{ID: id, From: "p", Text: "x"}) }
	go bring("m1")
	<-there
	go bring("m2")
	time.Sleep(20 * time.Millisecond)
	h.End()
	h.nameHeld()
	close(free)
	if <-got || <-got {
		t.Error("one is done with")
	}
	if said := strings.Join(h.lines(), "|"); said != "message m1 from p"+goesOn+"|message m2 from p"+goesOn {
		t.Error(said)
	}
}

// One that comes between the end and the last words is named with the others.
func TestAMessageThatComesAtTheEnd(t *testing.T) {
	h := newOffice(t).hold("s", nil)
	h.running()
	h.Give = func(context.Context, string, Message) error { t.Error("given"); return nil }
	h.End()
	if !closed(h.brings("m1"), 5*time.Second) || len(h.lines()) != 0 {
		t.Error("it waits, or is named while the program may have the terminal:", h.lines())
	}
	h.nameHeld()
	h.Deliver(Message{ID: "m1", Text: "x"})
	if said := h.lines(); len(said) != 1 || !strings.HasPrefix(said[0], "message m1 from #peer may not") {
		t.Error(said)
	}
}

// A connector has brought it and died before it could say so. The one who brings it
// again may come after the next message: it is shown once all the same.
func TestAMessageBroughtAgainLate(t *testing.T) {
	h := newOffice(t).hold("s", nil)
	h.running()
	given := make(chan string, 9)
	h.Give = func(_ context.Context, _ string, m Message) error { given <- m.ID; return nil }
	for _, id := range []string{"m1", "m2", "m3", "m1", "m2"} {
		if !closed(h.brings(id), 5*time.Second) {
			t.Fatal(id, "is not done")
		}
	}
	if len(given) != 3 {
		t.Error("given", len(given), "times")
	}
}

// One at a time; a second one waits, and one that comes twice is given once.
func TestMessagesOneAtATime(t *testing.T) {
	h := newOffice(t).hold("s", nil)
	h.running()
	free, there := make(chan struct{}), make(chan struct{}, 9)
	var now, most, n atomic.Int32
	h.Give = func(context.Context, string, Message) error {
		n.Add(1)
		most.Store(max(most.Load(), now.Add(1)))
		defer now.Add(-1)
		there <- struct{}{}
		<-free
		return nil
	}
	first := h.brings("a")
	<-there
	again := h.brings("a")
	time.Sleep(100 * time.Millisecond) // for one that does not wait
	other := h.brings("b")
	time.Sleep(50 * time.Millisecond)
	close(free)
	for _, done := range []<-chan struct{}{first, again, other} {
		if !closed(done, 5*time.Second) {
			t.Fatal("one is not done")
		}
	}
	if most.Load() != 1 || n.Load() != 2 {
		t.Errorf("%d at once, %d in all", most.Load(), n.Load())
	}
}

// The end and a reset wait for a message that is being given, but not for ever.
func TestAMessageInHandAtTheEnd(t *testing.T) {
	for _, long := range []bool{false, true} {
		h := newOffice(t).hold("s", nil)
		h.running()
		there := make(chan struct{})
		h.Give = func(ctx context.Context, _ string, _ Message) error {
			close(there)
			if long {
				<-ctx.Done()
				return ctx.Err()
			}
			time.Sleep(100 * time.Millisecond)
			return nil
		}
		done := h.brings("m")
		<-there
		began := time.Now()
		h.End()
		took := time.Since(began)
		h.nameHeld()
		if !closed(done, time.Second) {
			t.Error("the end did not wait for it")
		} else if said := h.lines(); (len(said) == 1) != long {
			t.Error(long, said)
		}
		if long != (took >= handWait) || took > 2*handWait {
			t.Errorf("%v: the end took %s", long, took)
		}
	}
}

func TestAMessageInHandAtAReset(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		h := newOffice(t).hold("s", nil)
		h.running()
		there, given := make(chan struct{}), atomic.Bool{}
		h.Give = func(ctx context.Context, _ string, _ Message) error {
			close(there)
			select {
			case <-time.After(200 * time.Millisecond):
			case <-ctx.Done():
			}
			given.Store(true)
			return ctx.Err()
		}
		was := h.New
		h.New = func(ctx context.Context, old string) (Session, error) {
			if !given.Load() {
				t.Error("a new conversation while the old one gets a message")
			}
			return was(ctx, old)
		}
		done := h.brings("m")
		<-there
		h.mu.Lock()
		h.committed = &armedReset{}
		h.mu.Unlock()
		h.stopped()
		ctx, cancel := context.WithCancel(t.Context())
		if stopped { // Ctrl-C ends the wait
			cancel()
		}
		began := time.Now()
		h.move(ctx)
		cancel()
		if took := time.Since(began); stopped != (took < 100*time.Millisecond) || !closed(done, time.Second) {
			t.Errorf("stopped %v: it took %s", stopped, took)
		}
	}
}

// The launcher waits for the end after a message that was cut off. A reset does not.
func TestAMessageCutOffAtAReset(t *testing.T) {
	was := pauses
	defer func() { pauses = was }()
	pauses.ending = time.Second
	h := newOffice(t).hold("s", nil)
	h.running()
	cut := make(chan struct{})
	h.Give = func(context.Context, string, Message) error { close(cut); return ErrUnknown }
	done := h.brings("m")
	<-cut
	h.mu.Lock()
	h.committed = &armedReset{}
	h.mu.Unlock()
	h.stopped()
	began := time.Now()
	if _, err := h.move(t.Context()); err != nil || time.Since(began) > 500*time.Millisecond {
		t.Error("the reset took", time.Since(began), err)
	}
	if !closed(done, 5*time.Second) || !strings.Contains(strings.Join(h.lines(), "|"), "message m from #peer may not have arrived, and is not sent again") {
		t.Error(h.lines())
	}
}

// A runtime that cuts off one message after another and goes on holds up the next ones once
// a minute, and again after one has arrived.
func TestMessagesCutOffInARow(t *testing.T) {
	was := pauses
	defer func() { pauses = was }()
	pauses.ending = time.Second
	h := newOffice(t).hold("s", nil)
	h.running()
	for i, c := range []struct {
		err   error
		later time.Duration
		waits bool
	}{{ErrUnknown, 0, true}, {ErrUnknown, 0, false}, {context.DeadlineExceeded, 0, false}, {nil, 0, false}, {ErrUnknown, 0, true}, {ErrUnknown, 40 * time.Second, false}, {ErrUnknown, 21 * time.Second, true}} {
		h.alive = h.alive.Add(-c.later)
		h.Give = func(context.Context, string, Message) error { return c.err }
		began := time.Now()
		h.Deliver(Message{ID: fmt.Sprint("m", i), From: "p", Text: "x"})
		if took := time.Since(began); (took >= pauses.ending) != c.waits || !c.waits && took > pauses.ending/2 {
			t.Errorf("message %d took %s", i, took)
		}
	}
	if said := h.lines(); len(said) != 6 || strings.Count(strings.Join(said, "|"), "may not have arrived, and is not sent again") != 6 {
		t.Error(said)
	}
}

func TestOnlyTheSessionBringsMessages(t *testing.T) {
	h := newOffice(t).hold("s", nil)
	h.running()
	n, before := 0, 0
	h.Give = func(context.Context, string, Message) error { n++; return nil }
	big := strings.Repeat("x", 2<<20) // over every other request's limit
	for _, c := range []struct {
		key, body string
		status    int
		given     int
	}{
		{"", `{"message_id":"a","from":"p","text":"t"}`, 401, 0},
		{h.control.key + "x", `{"message_id":"a","from":"p","text":"t"}`, 401, 0},
		{h.control.key, `{"message_id":"a","from":"p","text":"t"}`, 204, 1},
		{h.control.key, `{"message_id":"b","from":"p","text":"` + big + `"}`, 204, 1},
		{h.control.key, `{"message_id":"c","from":"p","text":"` + strings.Repeat("x", mailBody) + `"}`, 0, 0}, // 400, or cut off before it is read
		{h.control.key, `{"from":"p","text":"t"}`, 400, 0},
		{h.control.key, `{"message_id":"d","from":"p"}`, 400, 0},
		{h.control.key, `secret text`, 400, 0},
	} {
		n = 0
		r, _ := http.NewRequest(http.MethodPost, h.control.addr+"/deliver", strings.NewReader(c.body))
		r.Header.Set("Authorization", "Bearer "+c.key)
		resp, err := http.DefaultClient.Do(r)
		got := 0
		if err == nil {
			resp.Body.Close()
			got = resp.StatusCode
		}
		said := h.lines()
		if len(said) > before != (c.key == h.control.key && c.given == 0) || strings.Contains(strings.Join(said, ""), "secret") {
			t.Errorf("%.60s: the screen has %q", c.body, said)
		}
		before = len(said)
		if got != c.status && (c.status != 0 || got != 400) || n != c.given {
			t.Errorf("%.60s: %d, %v, given %d times", c.body, got, err, n)
		}
	}
	// No other request takes as much.
	r, _ := http.NewRequest(http.MethodPost, h.control.addr+"/take-over", strings.NewReader(`{"name":"`+big+`"}`))
	r.Header.Set("Authorization", "Bearer "+h.control.key)
	if resp, err := http.DefaultClient.Do(r); err == nil && resp.StatusCode != 409 {
		t.Error("a large /take-over:", resp.StatusCode)
	}
}

// The next message can be here while one waits, brought by the connector after a
// reset. Each is named once at the end, also one that was brought twice.
func TestMessagesThatWaitForAnother(t *testing.T) {
	for _, lost := range []bool{false, true} {
		h := newOffice(t).hold("s", nil)
		h.running()
		h.Give = func(context.Context, string, Message) error { return ErrNotNow }
		var all []<-chan struct{}
		for _, id := range []string{"m1", "m2", "m1", "m2", "m3"} {
			all = append(all, h.brings(id))
			time.Sleep(20 * time.Millisecond)
		}
		if lost {
			h.mu.Lock()
			h.env["AGENT_BUS_LOST"] = "1"
			h.mu.Unlock()
		} else {
			h.End()
		}
		for _, done := range all {
			if !closed(done, 5*time.Second) {
				t.Fatal("one is not done")
			}
		}
		h.nameHeld()
		want, what := "", goesOn
		if lost {
			what = " may not have been delivered; ask its sender to send it again"
		}
		for _, id := range []string{"m1", "m2", "m3"} {
			want += "message " + id + " from #peer" + what + "|"
		}
		if said := strings.Join(h.lines(), "|") + "|"; said != want {
			t.Error(lost, said)
		}
	}
}

// One that comes twice while others wait is given once, though it is not the last.
func TestAMessageBroughtTwiceAmongOthers(t *testing.T) {
	h := newOffice(t).hold("s", nil)
	h.running()
	free := make(chan struct{})
	given := make(chan string, 9)
	h.Give = func(_ context.Context, _ string, m Message) error { <-free; given <- m.ID; return nil }
	var all []<-chan struct{}
	for _, id := range []string{"m1", "m2", "m1"} {
		all = append(all, h.brings(id))
		time.Sleep(20 * time.Millisecond)
	}
	close(free)
	for _, done := range all {
		if !closed(done, 5*time.Second) {
			t.Fatal("one is not done")
		}
	}
	if len(given) != 2 {
		t.Error("given", len(given), "times")
	}
}

// The new conversation has not refused anything yet.
func TestRefusalsAreCountedForEachConversation(t *testing.T) {
	h := newOffice(t).hold("s", nil)
	h.running()
	to := map[string]int{}
	h.Give = func(_ context.Context, session string, _ Message) error {
		if to[session]++; to[session] == deliverTries-1 && session != night {
			if err := h.Rebind(night); err != nil {
				t.Error(err)
			}
		}
		return errors.New("no")
	}
	h.Deliver(Message{ID: "m", Text: "x"})
	if len(to) != 2 || to[night] != deliverTries {
		t.Error("tries:", to)
	}
}

// A request that breaks off is no message to drop: it comes again.
func TestAMessageThatIsCutOff(t *testing.T) {
	h := newOffice(t).hold("s", nil)
	h.running()
	c, err := net.Dial("tcp", strings.TrimPrefix(h.control.addr, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "POST /deliver HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Length: 100\r\n\r\n{", h.control.key)
	c.(*net.TCPConn).CloseWrite()
	a, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	a.Body.Close()
	if a.StatusCode != 503 || len(h.lines()) != 0 {
		t.Error(a.StatusCode, h.lines())
	}
}

// The launcher knows the last hundred, and no more.
func TestHowManyMessagesAreKnown(t *testing.T) {
	h := newOffice(t).hold("s", nil)
	h.running()
	given := map[string]int{}
	h.Give = func(_ context.Context, _ string, m Message) error { given[m.ID]++; return nil }
	bring := func(id string) { h.Deliver(Message{ID: id, From: "p", Text: "x"}) }
	for i := range 100 {
		bring(fmt.Sprint(i))
	}
	bring("0")
	if given["0"] != 1 {
		t.Error("the oldest of 100 is given", given["0"], "times")
	}
	bring("100")
	if len(h.done) != 100 {
		t.Error(len(h.done), "are kept")
	}
}

// answers is a runtime that waits for an answer to a message: for 30 seconds, and
// for ten in all once it is told to stop.
func answers(ctx context.Context, _ string, _ Message) error {
	from := time.Now()
	select {
	case <-time.After(30 * time.Second):
	case <-ctx.Done():
		time.Sleep(time.Until(from.Add(10 * time.Second)))
	}
	return ErrUnknown
}

// The end of a session and a reset wait for a message as long as they did when the
// runtime gave it up after ten seconds.
func TestTheEndDoesNotWaitForALongAnswer(t *testing.T) {
	for _, c := range []struct{ age, end, reset time.Duration }{
		{time.Second, 4 * time.Second, 9 * time.Second},
		{7 * time.Second, 3 * time.Second, 3 * time.Second},
		{12 * time.Second, 0, 0},
		{25 * time.Second, 0, 0},
	} {
		for _, reset := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				h := &Held{Answers: 10 * time.Second, Give: answers, Session: "s", Warn: func(string) {}}
				h.running()
				go h.Deliver(Message{ID: "m"})
				time.Sleep(c.age)
				began, want := time.Now(), c.end
				if reset {
					want = c.reset
					h.mu.Lock()
					h.committed = &armedReset{}
					h.mu.Unlock()
					h.rest(t.Context(), handReset)
				} else {
					h.End()
				}
				if took := time.Since(began); took != want {
					t.Errorf("reset %v, given %s ago: it took %s, not %s", reset, c.age, took, want)
				}
				h.End()
				time.Sleep(time.Minute)
			})
		}
	}
}
