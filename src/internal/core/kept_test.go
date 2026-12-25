package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
	"github.com/parf/ai-agent-bus/internal/store/sqlite"
)

// confirmed is one read by a reader that confirms id, or nothing in a moment.
func confirmed(t *testing.T, b *Bus, name, id string) Delivery {
	t.Helper()
	ctx, cancel := context.WithTimeout(WithConfirm(context.Background(), id), 100*time.Millisecond)
	defer cancel()
	d, err := b.ConsumeAddressed(ctx, name, name, "", "", "", false, false)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	return d
}

func plain(t *testing.T, b *Bus, name string) protocol.Envelope {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	e, err := b.Consume(ctx, name, "", "", false, false)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	return e
}

func sends(t *testing.T, b *Bus, to string, bodies ...string) {
	t.Helper()
	for _, body := range bodies {
		if _, err := b.Send(protocol.Envelope{From: "#peer@h", To: to, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
}

func wants(t *testing.T, what string, d Delivery, body string, again bool) {
	t.Helper()
	if d.Body != body || d.Again != again {
		t.Fatalf("%s: handed %q (again %v), want %q (again %v)", what, d.Body, d.Again, body, again)
	}
}

// A reader that confirms is handed its last message again until a read of its
// names it, and only then the next.
func TestAConfirmingReaderGetsItsUnconfirmedMessageAgain(t *testing.T) {
	b := newBusWith(t, "#svc@h", "#peer@h")
	sends(t, b, "#svc@h", "one", "two")
	one := confirmed(t, b, "#svc@h", "")
	wants(t, "first read", one, "one", false)
	wants(t, "a read that names nothing", confirmed(t, b, "#svc@h", ""), "one", true)
	wants(t, "a read that names another", confirmed(t, b, "#svc@h", "not-it"), "one", true)
	two := confirmed(t, b, "#svc@h", one.ID)
	wants(t, "a read that confirms it", two, "two", false)
	wants(t, "a read that confirms the last", confirmed(t, b, "#svc@h", two.ID), "", false)
	if err := b.Confirm("#svc@h", "#svc@h", two.ID); err != nil {
		t.Fatal(err)
	}
}

// Every other reader takes each message once, as before; a plain read leaves the
// kept message to its reader for a while, and then finds it back in the queue.
func TestAPlainReaderIsNotHandedAKeptMessageTwice(t *testing.T) {
	b := newBusWith(t, "#svc@h", "#peer@h")
	sends(t, b, "#svc@h", "one", "two", "three")
	if e := plain(t, b, "#svc@h"); e.Body != "one" {
		t.Fatalf("a plain read took %q", e.Body)
	}
	wants(t, "a confirming read", confirmed(t, b, "#svc@h", ""), "two", false)
	if e := plain(t, b, "#svc@h"); e.Body != "three" {
		t.Fatalf("a plain read beside a kept message took %q, want three", e.Body)
	}
	b.mu.Lock()
	k := b.inboxes["#svc@h"].kept
	if k != nil {
		k.at = time.Now().Add(-keptFor)
	}
	b.mu.Unlock()
	if k == nil {
		t.Fatal("nothing is kept for the confirming reader")
	}
	if e := plain(t, b, "#svc@h"); e.Body != "two" {
		t.Fatalf("a plain read after the kept time took %q, want two", e.Body)
	}
	if e := plain(t, b, "#svc@h"); e.Body != "" {
		t.Fatalf("then %q as well", e.Body)
	}
}

// stopped is a graceful stop of a daemon over the database at path, and what a
// start there finds: the bus and its store, which the test closes.
func stopped(t *testing.T, b *Bus, st *sqlite.Store, path string) (*Bus, *sqlite.Store) {
	t.Helper()
	if err := b.FlushQueues(true); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := sqlite.Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	started := recoverFrom(t, again)
	if err := started.Persistence(again); err != nil {
		t.Fatal(err)
	}
	return started, again
}

func counted(t *testing.T, b *Bus, name string, in, out, queued int) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	q := b.inboxes[name]
	if q.in != in || q.out != out || len(q.queue) != queued {
		t.Errorf("in %d, out %d, queued %d; want %d, %d, %d", q.in, q.out, len(q.queue), in, out, queued)
	}
}

// What a reader was handed and did not confirm survives a restart.
func TestAKeptMessageSurvivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bus.db")
	st, err := sqlite.Open(path, true)
	if err != nil {
		t.Fatal(err)
	}
	b := durabilityFixture(t, st)
	for _, body := range []string{"one", "two"} {
		if _, err := b.Send(protocol.Envelope{From: "alice@h", To: "#bob-box@h", Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	wants(t, "first read", confirmed(t, b, "#bob-box@h", ""), "one", false)
	b, st = stopped(t, b, st, path)
	counted(t, b, "#bob-box@h", 2, 0, 2)
	one := confirmed(t, b, "#bob-box@h", "")
	wants(t, "after a restart", one, "one", false)
	wants(t, "a read that confirms it", confirmed(t, b, "#bob-box@h", one.ID), "two", false)
	b, _ = stopped(t, b, st, path)
	counted(t, b, "#bob-box@h", 2, 1, 1)
	wants(t, "after a restart that follows the confirm", confirmed(t, b, "#bob-box@h", ""), "two", false)
}

// A backup of a stopped daemon's database holds the kept message in its queue.
func TestABackupHoldsAKeptMessage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bus.db")
	st, err := sqlite.Open(path, true)
	if err != nil {
		t.Fatal(err)
	}
	b := durabilityFixture(t, st)
	if _, err := b.Send(protocol.Envelope{From: "alice@h", To: "#bob-box@h", Body: "one"}); err != nil {
		t.Fatal(err)
	}
	wants(t, "first read", confirmed(t, b, "#bob-box@h", ""), "one", false)
	if err := b.FlushQueues(true); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(dir, "backup.db")
	if err := os.WriteFile(backup, data, 0o600); err != nil {
		t.Fatal(err)
	}
	restored, err := sqlite.Open(backup, false)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if e := plain(t, recoverFrom(t, restored), "#bob-box@h"); e.Body != "one" {
		t.Fatalf("the backup's inbox gives %q", e.Body)
	}
}

// A reader that dies with the message it waited for leaves it to the reader that
// takes its place.
func TestAReaderThatTakesOverGetsWhatTheDeadOneWasHanded(t *testing.T) {
	b := newBusWith(t, "#svc@h", "#peer@h")
	got := make(chan Delivery, 1)
	go func() {
		ctx, cancel := context.WithTimeout(WithConfirm(context.Background(), ""), 2*time.Second)
		defer cancel()
		d, _ := b.ConsumeAddressed(ctx, "#svc@h", "#svc@h", "", "", "", false, false)
		got <- d
	}()
	for waiting := false; !waiting; time.Sleep(time.Millisecond) {
		b.mu.Lock()
		waiting = len(b.ensure("#svc@h").waiters) == 1
		b.mu.Unlock()
	}
	sends(t, b, "#svc@h", "one")
	wants(t, "the reader that dies", <-got, "one", false)
	wants(t, "the reader that takes over", confirmed(t, b, "#svc@h", ""), "one", true)
}

// A kept message that outlives its TTL is not handed out again.
func TestAKeptMessageExpires(t *testing.T) {
	b := newBusWith(t, "#svc@h", "#peer@h")
	if _, err := b.Send(protocol.Envelope{From: "#peer@h", To: "#svc@h", Body: "brief", TTL: "50ms"}); err != nil {
		t.Fatal(err)
	}
	wants(t, "first read", confirmed(t, b, "#svc@h", ""), "brief", false)
	time.Sleep(80 * time.Millisecond)
	wants(t, "after its TTL", confirmed(t, b, "#svc@h", ""), "", false)
	b.mu.Lock()
	expired := b.inboxes["#svc@h"].expired
	b.mu.Unlock()
	if expired != 1 {
		t.Fatalf("%d counted as expired", expired)
	}
	counted(t, b, "#svc@h", 1, 0, 0)
}

// The kept message is not in the queue: it takes no room there, and a full
// queue loses nothing of it.
func TestAKeptMessageAndAFullQueue(t *testing.T) {
	b := New()
	known(t, b, "#peer@h")
	provision(t, b, nil, protocol.Record{Kind: protocol.KindAgent, Name: "#svc@h", Allow: []string{"#peer@h"}, Bound: 2, Full: protocol.OverflowStrict})
	sends(t, b, "#svc@h", "one", "two")
	one := confirmed(t, b, "#svc@h", "")
	sends(t, b, "#svc@h", "three")
	if _, err := b.Send(protocol.Envelope{From: "#peer@h", To: "#svc@h", Body: "four"}); !errors.Is(err, ErrFull) {
		t.Fatalf("a fourth into a queue of two with one kept: %v", err)
	}
	wants(t, "again", confirmed(t, b, "#svc@h", ""), "one", true)
	two := confirmed(t, b, "#svc@h", one.ID)
	wants(t, "next", two, "two", false)
	wants(t, "last", confirmed(t, b, "#svc@h", two.ID), "three", false)
}

func flushedBus(t *testing.T, st *slowSave) *Bus {
	t.Helper()
	b := newBusWith(t, "#svc@h", "#peer@h")
	if err := b.Persistence(st); err != nil {
		t.Fatal(err)
	}
	return b
}

func storedBodies(t *testing.T, st *slowSave) (out []string) {
	t.Helper()
	s, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range s.Queues {
		if q.Name == "#svc@h" {
			for _, m := range q.Messages {
				out = append(out, m.Body)
			}
		}
	}
	return out
}

// A message confirmed while a flush is writing is gone from the store after
// the next flush. (#ab-w2b's reproduction.)
func TestAMessageConfirmedDuringAFlushLeavesTheStore(t *testing.T) {
	st := &slowSave{State: memory.NewState(), entered: make(chan struct{}), release: make(chan struct{})}
	b := flushedBus(t, st)
	sends(t, b, "#svc@h", "one")
	one := confirmed(t, b, "#svc@h", "")
	done := make(chan error, 1)
	go func() { done <- b.FlushQueues(false) }()
	<-st.entered
	if err := b.Confirm("#svc@h", "#svc@h", one.ID); err != nil {
		t.Fatal(err)
	}
	close(st.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := b.FlushQueues(true); err != nil {
		t.Fatal(err)
	}
	if q := storedBodies(t, st); len(q) != 0 {
		t.Fatalf("after a clean stop the store still queues the confirmed %q", q)
	}
}

// A message handed to a waiting reader is in the store as kept, also when a
// flush came between the hand-over and the keep. (#ab-w2b's reproduction.)
func TestAKeptMessageIsStoredWhenAFlushCameBeforeTheKeep(t *testing.T) {
	lost := 0
	const n = 300
	for range n {
		st := &slowSave{State: memory.NewState(), entered: make(chan struct{}), release: make(chan struct{})}
		close(st.release)
		b := flushedBus(t, st)
		got := make(chan Delivery, 1)
		go func() {
			ctx, cancel := context.WithTimeout(WithConfirm(context.Background(), ""), 3*time.Second)
			defer cancel()
			d, _ := b.ConsumeAddressed(ctx, "#svc@h", "#svc@h", "", "", "", false, false)
			got <- d
		}()
		for waiting := false; !waiting; time.Sleep(10 * time.Microsecond) {
			b.mu.Lock()
			in := b.inboxes["#svc@h"]
			waiting = in != nil && len(in.waiters) > 0
			b.mu.Unlock()
		}
		sends(t, b, "#svc@h", "one")
		if err := b.FlushQueues(false); err != nil {
			t.Fatal(err)
		}
		if d := <-got; d.Body != "one" {
			t.Fatalf("handed %q", d.Body)
		}
		if err := b.FlushQueues(true); err != nil {
			t.Fatal(err)
		}
		if len(storedBodies(t, st)) != 1 {
			lost++
		}
	}
	if lost > 0 {
		t.Fatalf("%d of %d: kept, unconfirmed, and not in the store after a clean stop", lost, n)
	}
}
