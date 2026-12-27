package core

import (
	"context"
	"fmt"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// Look waits until a message is queued in name's inbox and takes nothing
// (docs/04-messaging.md#waiting-without-taking). It answers how many messages
// an unfiltered reader could take now, or the context's error when none came.
// It needs exactly the authority a consume needs. A message handed straight to
// a waiting reader is never queued, so it does not end a look: a look ends when
// no reader was free.
func (b *Bus) Look(ctx context.Context, caller, name string) (int, error) {
	name, err := canon(name)
	if err != nil {
		return 0, err
	}
	if name == DaemonAgent && caller != DaemonAgent {
		return 0, ErrNotAllow
	}
	b.mu.Lock()
	name = b.resolve(name)
	rec, known := b.served(name)
	if !known {
		b.unlock()
		return 0, fmt.Errorf("no inbox for %s: register it first (%w)", name, ErrUnknown)
	}
	if err := b.authorizeConsume(caller, rec); err != nil {
		b.unlock()
		return 0, err
	}
	if !onBus(rec) {
		b.unlock()
		return 0, fmt.Errorf("%w: %s is external and has no queue here to read", ErrKind, name)
	}
	in := b.ensure(name)
	now := time.Now()
	b.prune(in, now)
	if n := in.takeable(now); n > 0 {
		b.unlock()
		return n, nil
	}
	in.purgeGone()
	w := &waiter{filtered: true, looks: true, ch: make(chan protocol.Envelope, 1), ctx: ctx}
	w.alive, _ = ctx.Value(aliveKey{}).(func() bool)
	in.addWaiter(w)
	b.unlock()

	select {
	case <-w.ch:
	case <-ctx.Done():
		if _, woken := b.settle(in, w); !woken {
			return 0, ctx.Err()
		}
	}
	b.mu.Lock()
	defer b.unlock()
	// A reader may have taken it since: the look still ends, saying one came.
	return max(1, in.takeable(time.Now())), nil
}

// takeable counts the queued messages an unfiltered reader could take: a reply
// reserved for its caller's filtered read is not one. Caller holds b.mu.
func (in *inbox) takeable(now time.Time) int {
	n := 0
	for _, e := range in.queue {
		if !in.held(e, now) {
			n++
		}
	}
	return n
}

// wakeLooks ends every look once a message an unfiltered reader could take is
// queued. Caller holds b.mu.
func (in *inbox) wakeLooks(now time.Time) {
	if in.takeable(now) == 0 {
		return
	}
	for i := 0; i < len(in.waiters); {
		w := in.waiters[i]
		if !w.looks {
			i++
			continue
		}
		in.removeWaiter(i)
		w.ch <- protocol.Envelope{}
	}
}
