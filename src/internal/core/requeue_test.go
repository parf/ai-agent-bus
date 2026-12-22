package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

func TestRequeueThroughOtherSpelling(t *testing.T) {
	b := spellingFixture(t)
	for _, c := range []struct{ registered, read string }{
		{"#tg", "#tg@node.example"},
		{"#rt@node.example", "#rt"},
	} {
		t.Run(c.read, func(t *testing.T) {
			sent, err := b.Send(protocol.Envelope{From: "alice@h", To: c.registered, Body: "keep"})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			taken, err := b.ConsumeAddressed(ctx, "alice@h", c.read, "", "", "", false, false)
			if err != nil || taken.ID != sent.ID {
				t.Fatalf("consume via %s got %q, %v", c.read, taken.ID, err)
			}
			b.Requeue(taken)
			if r, ok := b.Lookup("alice@h", c.registered); !ok || r.Queued != 1 || r.Out != 0 {
				t.Fatalf("after disconnect via %s, %s has queued=%d out=%d, want 1 and 0", c.read, c.registered, r.Queued, r.Out)
			}
			if got := readOne(t, b, c.registered); got.ID != sent.ID {
				t.Fatalf("next reader took %q, want %q", got.ID, sent.ID)
			}
		})
	}
}

func TestRequeueAfterNameReuse(t *testing.T) {
	b := spellingFixture(t)
	const name = "#tg"
	sent, err := b.Send(protocol.Envelope{From: "alice@h", To: name, Body: "private"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	taken, err := b.ConsumeAddressed(ctx, "alice@h", name, "", "", "", false, false)
	if err != nil || taken.ID != sent.ID {
		t.Fatalf("first owner's read got %q, %v", taken.ID, err)
	}
	if err := b.Unregister(name, "alice@h"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: name, Owner: "next@h"}); err != nil {
		t.Fatal(err)
	}
	// Give the new holder a live inbox before the old connection drops.
	fresh, err := b.Send(protocol.Envelope{From: "next@h", To: name, Body: "new"})
	if err != nil {
		t.Fatal(err)
	}
	b.Requeue(taken)
	if got := readOne(t, b, name); got.ID != fresh.ID {
		t.Fatalf("new holder received %q, want only its own message", got.Body)
	}
	if r, ok := b.Lookup("next@h", name); !ok || r.Queued != 0 || r.In != 1 || r.Out != 1 {
		t.Fatalf("new inbox has queued=%d in=%d out=%d, want 0, 1, 1", r.Queued, r.In, r.Out)
	}
}

// A failed removal keeps the same inbox, including a waiting reader's
// handover that the transport has yet to finish.
func TestRequeueAfterUnregisterRollsBack(t *testing.T) {
	b := spellingFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	taken := make(chan Delivery, 1)
	go func() {
		d, err := b.ConsumeAddressed(ctx, "alice@h", "#tg@node.example", "", "", "", false, false)
		if err != nil {
			t.Errorf("waiting read: %v", err)
		}
		taken <- d
	}()
	waitForWaiters(t, b, "#tg", 1)
	sent, err := b.Send(protocol.Envelope{From: "alice@h", To: "#tg", Body: "keep"})
	if err != nil {
		t.Fatal(err)
	}
	d := <-taken
	if d.ID != sent.ID {
		t.Fatalf("waiting reader got %q, want %q", d.ID, sent.ID)
	}
	b.store = &failingStore{Store: b.store, fail: true}
	if err := b.Unregister("#tg", "alice@h"); err == nil || !strings.Contains(err.Error(), "sentinel-store-down") {
		t.Fatalf("unregister got %v, want the store failure", err)
	}
	b.Requeue(d)
	if r, ok := b.Lookup("alice@h", "#tg"); !ok || r.Queued != 1 || r.Out != 0 {
		t.Fatalf("after rollback, queued=%d out=%d, want 1 and 0", r.Queued, r.Out)
	}
}
