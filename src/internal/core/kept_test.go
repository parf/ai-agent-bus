package core

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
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

// What a reader was handed and did not confirm survives a restart.
func TestAKeptMessageSurvivesARestart(t *testing.T) {
	st := memory.NewState()
	b := durabilityFixture(t, st)
	for _, body := range []string{"one", "two"} {
		if _, err := b.Send(protocol.Envelope{From: "alice@h", To: "#bob-box@h", Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	one := confirmed(t, b, "#bob-box@h", "")
	wants(t, "first read", one, "one", false)
	if err := b.FlushQueues(true); err != nil {
		t.Fatal(err)
	}
	wants(t, "after a restart", confirmed(t, recoverFrom(t, st), "#bob-box@h", ""), "one", false)
	wants(t, "a read that confirms it", confirmed(t, b, "#bob-box@h", one.ID), "two", false)
	if err := b.FlushQueues(true); err != nil {
		t.Fatal(err)
	}
	wants(t, "after a restart that follows the confirm", confirmed(t, recoverFrom(t, st), "#bob-box@h", ""), "two", false)
}

// A backup holds the kept message in its queue.
func TestABackupHoldsAKeptMessage(t *testing.T) {
	b := newBusWith(t, "#svc@h", "#peer@h")
	sends(t, b, "#svc@h", "one")
	wants(t, "first read", confirmed(t, b, "#svc@h", ""), "one", false)
	saved := b.Snapshot()
	restored := New()
	if err := restored.Restore(saved); err != nil {
		t.Fatal(err)
	}
	if e := plain(t, restored, "#svc@h"); e.Body != "one" {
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
