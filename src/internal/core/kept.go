package core

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A reader that asks to confirm (docs/04-messaging.md#confirmed-hand-over) has
// the one message it was last handed kept for it, until a later read of its
// names that message. A read of its that names another, or none, is handed the
// kept one again first: the reader that took it may have died with it. It is
// for the unfiltered reader of an inbox alone, and only for one that does not
// share it, so one message per inbox is all there is to keep.
//
// The kept message is outside the queue, as a message on its way is. A flush
// saves it in the queue at its arrival place, so a restart or a backup hands it
// out again like any queued message; nothing stored tells it apart.

// keptFor is how long a reader that does not confirm leaves the kept message
// alone: the one that does reads again as soon as it has shown it. After that
// the message goes back into the queue for whoever reads.
const keptFor = time.Minute

type keptMessage struct {
	protocol.Envelope
	at time.Time // when it was last handed out
}

type confirmKey struct{}

// WithConfirm says that this read confirms: id is the message its reader's
// session has, or empty.
func WithConfirm(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, confirmKey{}, id)
}

func confirming(ctx context.Context) (id string, asks bool) {
	id, asks = ctx.Value(confirmKey{}).(string)
	return id, asks
}

// fromKept settles the kept message before an unfiltered read looks at the
// queue, and says what that read is handed of it. Caller holds b.mu.
func (b *Bus) fromKept(in *inbox, ctx context.Context, share bool, now time.Time) (protocol.Envelope, bool) {
	k := in.kept
	if k == nil {
		return protocol.Envelope{}, false
	}
	id, asks := confirming(ctx)
	switch {
	case asks && !share && id == k.ID:
		b.unkeep(in)
	case !k.Expires.IsZero() && now.After(k.Expires):
		in.out-- // never handed out once more (docs/04-messaging.md#message-ttl)
		in.expired++
		b.unkeep(in)
	case asks && !share:
		k.at = now
		return k.Envelope, true
	case now.Sub(k.at) >= keptFor:
		in.out--
		b.unkeep(in)
		b.requeueAt(in, k.Envelope)
	}
	return protocol.Envelope{}, false
}

// keep notes what an unfiltered read that confirms was handed.
func (b *Bus) keep(ctx context.Context, d Delivery, filtered, share bool) {
	if _, asks := confirming(ctx); !asks || filtered || share || d.inbox == nil || d.ID == "" {
		return
	}
	b.mu.Lock()
	defer b.unlock()
	if d.inbox.name != "" {
		d.inbox.kept = &keptMessage{d.Envelope, time.Now()}
		b.unflushed(d.inbox.name) // a flush since the hand-over wrote the queue without it
	}
}

// unkeep forgets the kept message, and has the next flush write the queue
// without it. Caller holds b.mu.
func (b *Bus) unkeep(in *inbox) {
	in.kept = nil
	b.unflushed(in.name)
}

// unflushed has the next flush write name's queue, also when one that is
// writing now ends after this: a kept message moves no counter. Caller holds b.mu.
func (b *Bus) unflushed(name string) {
	delete(b.flushed, name)
	b.overtake(name)
}

// requeueAt puts e back where its arrival puts it. Caller holds b.mu.
func (b *Bus) requeueAt(in *inbox, e protocol.Envelope) {
	at := 0
	for at < len(in.queue) && !in.queue[at].At.After(e.At) {
		at++
	}
	in.queue = slices.Insert(in.queue, at, e)
}

// saved is what a flush writes of an inbox: its queue, with the kept message
// at its arrival place. Caller holds b.mu.
func (in *inbox) saved() []protocol.Envelope {
	q := append([]protocol.Envelope(nil), in.queue...)
	if in.kept == nil {
		return q
	}
	at := 0
	for at < len(q) && !q[at].At.After(in.kept.At) {
		at++
	}
	return slices.Insert(q, at, in.kept.Envelope)
}

// savedOut is what has left the inbox, as a flush writes it: the kept message
// is written in the queue. Caller holds b.mu.
func (in *inbox) savedOut() int {
	if in.kept != nil {
		return in.out - 1
	}
	return in.out
}

// Confirm tells the bus that the session of name's reader has message id, and
// takes nothing. A reader that ends confirms this way.
func (b *Bus) Confirm(caller, name, id string) error {
	name, err := canon(name)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.unlock()
	name = b.resolve(name)
	rec, known := b.served(name)
	if !known {
		return fmt.Errorf("no inbox for %s: register it first (%w)", name, ErrUnknown)
	}
	if err := b.authorizeConsume(caller, rec); err != nil {
		return err
	}
	if in := b.inboxes[name]; in != nil && in.kept != nil && in.kept.ID == id {
		b.unkeep(in)
	}
	return nil
}
