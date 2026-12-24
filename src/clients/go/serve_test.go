package bus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type queueFixture struct {
	mu         sync.Mutex
	queue      []map[string]any
	sent       []map[string]any
	unfiltered chan struct{}
}

func (q *queueFixture) handler(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/status":
		statusReply(w)
	case "/send":
		v := acceptance(w, r)
		q.mu.Lock()
		q.sent = append(q.sent, v)
		q.mu.Unlock()
	case "/consume":
		if r.URL.Query().Get("tag") == "" {
			select {
			case q.unfiltered <- struct{}{}:
			default:
			}
		}
		q.mu.Lock()
		for i, m := range q.queue {
			if tag := r.URL.Query().Get("tag"); tag != "" && tag != m["tag"] {
				continue
			}
			q.queue = append(q.queue[:i], q.queue[i+1:]...)
			q.mu.Unlock()
			json.NewEncoder(w).Encode(m)
			return
		}
		q.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		w.WriteHeader(204)
	default:
		io.WriteString(w, `{}`)
	}
}
func (q *queueFixture) push(m map[string]any) {
	q.mu.Lock()
	q.queue = append(q.queue, m)
	q.mu.Unlock()
}
func TestServeEmptyAnswerDoneFailureAndRawReaderExclusion(t *testing.T) {
	q := &queueFixture{unfiltered: make(chan struct{}, 100)}
	b := fakeBus(t, q.handler)
	for _, body := range []string{"empty", "done", "fail"} {
		q.push(map[string]any{"message_id": body, "from": "#caller", "to": "#me", "body": body, "tag": body})
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	var handled atomic.Int32
	go func() {
		result <- b.Serve(ctx, func(_ context.Context, m Envelope) (*string, error) {
			handled.Add(1)
			switch m.Body {
			case "empty":
				v := ""
				return &v, nil
			case "fail":
				return nil, errors.New("failed")
			default:
				return Done, nil
			}
		}, WithWorkers(2))
	}()
	<-q.unfiltered
	if _, e := b.Consume(context.Background()); !errors.Is(e, ErrReaderInUse) {
		t.Fatal(e)
	}
	deadline := time.After(time.Second)
	for {
		q.mu.Lock()
		writes := len(q.sent)
		q.mu.Unlock()
		if writes >= 5 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("completion messages missing")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	e := <-result
	var serve *ServeError
	if !errors.As(e, &serve) || serve.Failed != 1 || handled.Load() != 3 {
		t.Fatal(e, handled.Load())
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	answers, done, acks := 0, 0, 0
	for _, m := range q.sent {
		switch m["receipt"] {
		case "ack":
			acks++
		case "done":
			done++
		default:
			answers++
			if m["body"] != "" || m["re"] != "empty" {
				t.Fatalf("empty reply changed: %#v", m)
			}
		}
	}
	if answers != 1 || done != 1 || acks != 3 {
		t.Fatal(answers, done, acks)
	}
}
func TestServeStopsIntakeDrainsWithIndependentHandlerContext(t *testing.T) {
	q := &queueFixture{unfiltered: make(chan struct{}, 100)}
	b := fakeBus(t, q.handler)
	q.push(map[string]any{"message_id": "work", "from": "#caller", "to": "#me", "body": "x"})
	started := make(chan context.Context, 1)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		result <- b.Serve(ctx, func(ctx context.Context, m Envelope) (*string, error) {
			started <- ctx
			<-ctx.Done()
			return nil, ctx.Err()
		}, WithDrainTimeout(40*time.Millisecond))
	}()
	handlerCtx := <-started
	cancel()
	select {
	case <-handlerCtx.Done():
		t.Fatal("handler canceled at intake stop")
	case <-time.After(10 * time.Millisecond):
	}
	select {
	case e := <-result:
		var s *ServeError
		if !errors.As(e, &s) || s.Unfinished != 1 {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("drain unbounded")
	}
	select {
	case <-handlerCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("handler context not canceled at drain deadline")
	}
}
func TestLegacyLateCallAnswersNeverBecomeWorkAndRolesAreCopy(t *testing.T) {
	q := &queueFixture{unfiltered: make(chan struct{}, 100)}
	b := fakeBus(t, func(w http.ResponseWriter, r *http.Request) {
		q.handler(w, r)
		if r.URL.Path == "/send" {
			q.mu.Lock()
			call := q.sent[len(q.sent)-1]
			q.mu.Unlock()
			if call["to"] == "#other" {
				q.push(map[string]any{"message_id": "first-answer", "from": "#other", "to": "#me", "topic": call["topic"], "tag": call["tag"], "body": "initial"})
			}
		}
	})
	// Establish a completed call before injecting late duplicates. A short
	// deadline can end before any request exists, even against a local fake.
	_, e := b.Call(context.Background(), "#other", "x", WithTimeout(2*time.Second))
	if e != nil {
		t.Fatal(e)
	}
	q.mu.Lock()
	tag := q.sent[0]["tag"]
	topic := q.sent[0]["topic"]
	q.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	var count atomic.Int32
	handled := make(chan struct{}, 1)
	go func() {
		result <- b.Serve(ctx, func(_ context.Context, m Envelope) (*string, error) {
			count.Add(1)
			if m.Body != "normal" {
				t.Errorf("late call answer ran as work: %s", m.Body)
			}
			if roles := m.Roles(); len(roles) > 0 {
				roles[0] = "fake"
				if m.Roles()[0] != "owner" {
					t.Error("roles mutated")
				}
			}
			if m.Body == "normal" {
				handled <- struct{}{}
			}
			return Done, nil
		})
	}()
	<-q.unfiltered
	for _, re := range []string{"", "old"} {
		q.push(map[string]any{"message_id": "late", "from": "#other", "to": "#me", "topic": topic, "tag": tag, "body": "late", "re": re, "forwards": 1})
	}
	q.push(map[string]any{"message_id": "work", "from": "#caller", "to": "#me", "body": "normal", "roles": []string{"owner"}})
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("normal work missing")
	}
	time.Sleep(30 * time.Millisecond)
	cancel()
	if e = <-result; e != nil {
		t.Fatal(e)
	}
	if count.Load() != 1 {
		t.Fatal("late reply became work", count.Load())
	}
}
func TestServingReservesCapacityBeforeConsuming(t *testing.T) {
	q := &queueFixture{unfiltered: make(chan struct{}, 100)}
	b := fakeBus(t, q.handler)
	for _, id := range []string{"one", "two", "three"} {
		q.push(map[string]any{"message_id": id, "from": "#caller", "to": "#me", "body": id})
	}
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		result <- b.Serve(ctx, func(_ context.Context, m Envelope) (*string, error) {
			started <- struct{}{}
			<-release
			return Done, nil
		}, WithWorkers(1))
	}()
	<-started
	time.Sleep(30 * time.Millisecond)
	q.mu.Lock()
	left := len(q.queue)
	q.mu.Unlock()
	cancel()
	close(release)
	if e := <-result; e != nil {
		t.Fatal(e)
	}
	if left != 2 {
		t.Fatalf("consumed beyond available capacity: remaining %d want 2", left)
	}
}

// serveAnswers serves a queue of a deferred answer to this Bus's own send, a late answer to one of its calls, and
// one request, and returns what the reply handler and the request handler saw and what the Bus sent.
func serveAnswers(t *testing.T, withReply bool) (replies, handled []string, sent []map[string]any) {
	t.Helper()
	q := &queueFixture{unfiltered: make(chan struct{}, 100)}
	b := fakeBus(t, q.handler)
	q.push(map[string]any{"message_id": "answer", "from": "#other", "to": "#me", "body": "deferred", "re": "asked", "topic": "long", "tag": "q1"})
	q.push(map[string]any{"message_id": "late", "from": "#other", "to": "#me", "body": "late", "re": "called", "topic": "call", "tag": b.prefix + "gone"})
	q.push(map[string]any{"message_id": "work", "from": "#caller", "to": "#me", "body": "work", "tag": "w"})
	var mu sync.Mutex
	opts := []Option{WithWorkers(2)}
	if withReply {
		opts = append(opts, WithOnReply(func(_ context.Context, m Envelope) error {
			mu.Lock()
			replies = append(replies, m.Body)
			mu.Unlock()
			return nil
		}))
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		result <- b.Serve(ctx, func(_ context.Context, m Envelope) (*string, error) {
			mu.Lock()
			handled = append(handled, m.Body)
			mu.Unlock()
			return Done, nil
		}, opts...)
	}()
	deadline := time.After(2 * time.Second)
	for {
		q.mu.Lock()
		left, writes := len(q.queue), len(q.sent)
		q.mu.Unlock()
		if left == 0 && writes >= 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("the queue was not served")
		case <-time.After(time.Millisecond):
		}
	}
	time.Sleep(20 * time.Millisecond)
	cancel()
	if e := <-result; e != nil {
		t.Fatal(e)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	return replies, handled, q.sent
}

func answeredIDs(sent []map[string]any) []any {
	ids := []any{}
	for _, m := range sent {
		ids = append(ids, m["re"])
	}
	return ids
}

func TestServeOnReplyGetsAnUnclaimedAnswerExactlyOnceAndAnswersNothing(t *testing.T) {
	replies, handled, sent := serveAnswers(t, true)
	if len(replies) != 1 || replies[0] != "deferred" {
		t.Fatalf("the reply handler must get the deferred answer exactly once, and never the late call answer: %q", replies)
	}
	if len(handled) != 1 || handled[0] != "work" {
		t.Fatalf("the request handler gets the work only: %q", handled)
	}
	// As when it is dropped: only the work is acknowledged and done; nothing answers either answer.
	if ids := answeredIDs(sent); len(ids) != 2 || ids[0] != "work" || ids[1] != "work" {
		t.Fatalf("only the work is answered: %v", ids)
	}
}

func TestServeWithoutOnReplyDropsAnAnswerAsBefore(t *testing.T) {
	replies, handled, sent := serveAnswers(t, false)
	if len(handled) != 1 || handled[0] != "work" || len(replies) != 0 {
		t.Fatalf("an answer never reaches the request handler: %q", handled)
	}
	if ids := answeredIDs(sent); len(ids) != 2 || ids[0] != "work" || ids[1] != "work" {
		t.Fatalf("only the work is answered: %v", ids)
	}
}

func TestCallRefusesAWaitOption(t *testing.T) {
	q := &queueFixture{unfiltered: make(chan struct{}, 100)}
	b := fakeBus(t, q.handler)
	_, e := b.Call(context.Background(), "#other", "x", WithTimeout(time.Second), WithWait(30*time.Second))
	if e == nil || !strings.Contains(e.Error(), "timeout is the wait") {
		t.Fatalf("a wait option is refused: %v", e)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.sent) != 0 {
		t.Fatalf("nothing is sent: %v", q.sent)
	}
}

// servedWithLog serves until count requests were handled; it answers their bodies, the lines logged and Serve's error.
func servedWithLog(t *testing.T, b *Bus, count int, answer *string) ([]string, []string, error) {
	t.Helper()
	var out bytes.Buffer
	flags, writer := log.Flags(), log.Writer()
	log.SetFlags(0)
	log.SetOutput(&out)
	defer func() { log.SetFlags(flags); log.SetOutput(writer) }()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var mu sync.Mutex
	var handled []string
	err := b.Serve(ctx, func(_ context.Context, m Envelope) (*string, error) {
		mu.Lock()
		defer mu.Unlock()
		if handled = append(handled, m.Body); len(handled) >= count {
			cancel()
		}
		return answer, nil
	})
	return handled, strings.Split(strings.TrimSpace(out.String()), "\n"), err
}

func TestRealDaemonARefusedResponseIsLoggedAndTheHandlerRunsOnce(t *testing.T) {
	addr, tokens := realFixture(t)
	bus := func(name string) *Bus { return fixtureBus(t, addr, tokens[name], name) }
	owner, outsider, caller, worker := bus("owner@fixture"), bus("#outsider@fixture"), bus("#caller@fixture"), bus("#worker@fixture")
	ctx := context.Background()
	if _, e := owner.Record("#outsider@fixture").Manage(ctx, map[string]any{"allow": []string{"#caller@fixture"}}); e != nil {
		t.Fatal(e)
	}
	text := "text"
	for _, c := range []struct {
		name, what string
		answer     *string
		from       *Bus
		opts       []Option
	}{
		{"answer", "answer", &text, outsider, nil},
		{"done", "done", Done, outsider, nil},
		// The answer goes to the reply-to when there is one: that agent's Allow counts.
		{"reply-to", "answer", &text, caller, []Option{WithReplyTo(ReplyTo{Name: "#outsider@fixture"})}},
	} {
		t.Run(c.name, func(t *testing.T) {
			quiet, e := c.from.Send(ctx, "#worker@fixture", "quiet", c.opts...)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = caller.Send(ctx, "#worker@fixture", "next", WithTag(c.name)); e != nil {
				t.Fatal(e)
			}
			handled, lines, err := servedWithLog(t, worker, 2, c.answer)
			if strings.Join(handled, ",") != "quiet,next" {
				t.Errorf("handled %q", handled)
			}
			line := func(what string) string {
				return "agent-bus: could not send the " + what + " for message " + quiet.ID +
					": refused; to allow it, add #worker@fixture to the Allow of #outsider@fixture"
			}
			if want := []string{line("ack"), line(c.what)}; strings.Join(lines, "\n") != strings.Join(want, "\n") {
				t.Errorf("logged %q, want %q", lines, want)
			}
			var serve *ServeError
			if !errors.As(err, &serve) || serve.Failed != 1 {
				t.Errorf("one failed request expected: %v", err)
			}
			for _, want := range []string{"ack", map[bool]string{true: "done"}[c.answer == nil]} {
				if m, e := caller.Consume(ctx, WithTag(c.name), WithWait(time.Second)); e != nil || m == nil || m.Receipt != want {
					t.Errorf("the next sender wants receipt %q: %+v %v", want, m, e)
				}
			}
		})
	}
}

func TestAnAckThatBreaksIsLoggedByItsTypeAndTheHandlerRunsOnce(t *testing.T) {
	refuse := func(status int, kind string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			w.WriteHeader(status)
			io.WriteString(w, `{"error":"private words","kind":"`+kind+`"}`)
		}
	}
	for name, c := range map[string]struct {
		ack    func(http.ResponseWriter)
		logged string
	}{
		"hangup": {func(http.ResponseWriter) { panic(http.ErrAbortHandler) }, "bus.UncertainOutcome"},
		"503":    {refuse(503, "unavailable"), "bus.BusError"},
		"403":    {refuse(403, "other"), "bus.BusError"},
		"late": {func(w http.ResponseWriter) {
			time.Sleep(400 * time.Millisecond)
			io.WriteString(w, `{"message_id":"sent"}`)
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			q := &queueFixture{unfiltered: make(chan struct{}, 100)}
			b := fakeBus(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/send" {
					body, _ := io.ReadAll(r.Body)
					if r.Body = io.NopCloser(bytes.NewReader(body)); bytes.Contains(body, []byte(`"receipt":"ack"`)) {
						c.ack(w)
						return
					}
				}
				q.handler(w, r)
			})
			// The "late" ack ends after this deadline, which no longer matters: the message is taken.
			q.push(map[string]any{"message_id": "m1", "from": "#caller", "to": "#me", "body": "work",
				"deadline": time.Now().Add(300 * time.Millisecond).Format(time.RFC3339Nano)})
			answer := "ok"
			handled, lines, err := servedWithLog(t, b, 1, &answer)
			if len(handled) != 1 || handled[0] != "work" {
				t.Errorf("handled %q", handled)
			}
			want := ""
			if c.logged != "" {
				want = "agent-bus: could not send the ack for message m1: " + c.logged
			}
			var serve *ServeError
			if errors.As(err, &serve) {
				t.Errorf("a failed ack alone counts as a failed request: %v", err)
			}
			if got := strings.Join(lines, "\n"); got != want {
				t.Errorf("logged %q, want %q", got, want)
			}
			q.mu.Lock()
			defer q.mu.Unlock()
			if len(q.sent) != 1 || q.sent[0]["body"] != "ok" {
				t.Errorf("the answer is still sent: %v", q.sent)
			}
		})
	}
}
