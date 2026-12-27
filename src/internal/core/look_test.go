package core

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A look waits for a message nobody was free to take, and leaves it queued.
func TestLookWaitsAndTakesNothing(t *testing.T) {
	b := newBusWith(t, "#svc@h", "#other@h", "#peer@h")
	send := func() { t.Helper(); sends(t, b, "#svc@h", "x") }
	type result struct {
		n   int
		err error
	}
	look := func(wait time.Duration) chan result {
		out := make(chan result, 1)
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		go func() {
			defer cancel()
			n, err := b.Look(ctx, "#svc@h", "#svc@h")
			out <- result{n, err}
		}()
		return out
	}
	waiting := func(n int) {
		t.Helper()
		for range 500 {
			b.mu.Lock()
			in := b.inboxes["#svc@h"]
			got := in != nil && len(in.waiters) == n
			b.unlock()
			if got {
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatalf("never %d waits on the inbox", n)
	}

	if _, err := b.Look(context.Background(), "#other@h", "#svc@h"); !errors.Is(err, ErrNotAllow) && !errors.Is(err, ErrNotOwner) {
		t.Fatalf("another agent's look: %v, want the refusal a consume gets", err)
	}

	// A reader that waits gets the message; the look goes on.
	first := look(400 * time.Millisecond)
	waiting(1)
	read := make(chan error, 1)
	go func() {
		_, err := b.Consume(context.Background(), "#svc@h", "", "", false, false)
		read <- err
	}()
	waiting(2)
	send()
	if err := <-read; err != nil {
		t.Fatal(err)
	}
	if r := <-first; !errors.Is(r.err, context.DeadlineExceeded) {
		t.Fatalf("a look beside a free reader: %+v, want its deadline", r)
	}

	// With no reader it ends, and the message is still there.
	second := look(5 * time.Second)
	waiting(1)
	send()
	if r := <-second; r.err != nil || r.n != 1 {
		t.Fatalf("a look with a message queued: %+v", r)
	}
	if r := <-look(5 * time.Second); r.err != nil || r.n != 1 {
		t.Fatalf("a look begun after the message: %+v, want it at once", r)
	}
	if e, err := b.Consume(context.Background(), "#svc@h", "", "", false, false); err != nil || e.Body != "x" {
		t.Fatalf("the message after the looks: %+v %v", e, err)
	}
}
