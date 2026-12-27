package core

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// Look waits until a message is queued in name's inbox and takes nothing
// (docs/04-messaging.md#waiting-without-taking). It answers nil once there is
// one an unfiltered reader could take, or the context's error when none came.
// It needs exactly the authority a consume needs. A message handed straight to
// a waiting reader is never queued, so it does not end a look: a look ends when
// no reader was free.
func (b *Bus) Look(ctx context.Context, caller, name string) error {
	name, err := canon(name)
	if err != nil {
		return err
	}
	if name == DaemonAgent && caller != DaemonAgent {
		return ErrNotAllow
	}
	b.mu.Lock()
	name = b.resolve(name)
	rec, known := b.served(name)
	if !known {
		b.unlock()
		return fmt.Errorf("no inbox for %s: register it first (%w)", name, ErrUnknown)
	}
	if err := b.authorizeConsume(caller, rec); err != nil {
		b.unlock()
		return err
	}
	if !onBus(rec) {
		b.unlock()
		return fmt.Errorf("%w: %s is external and has no queue here to read", ErrKind, name)
	}
	in := b.ensure(name)
	now := time.Now()
	b.prune(in, now)
	if in.takeable(now) {
		b.unlock()
		return nil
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
			return ctx.Err()
		}
	}
	return nil
}

// takeable is whether a message an unfiltered reader could take is queued: a
// reply reserved for its caller's filtered read is not one. Caller holds b.mu.
func (in *inbox) takeable(now time.Time) bool {
	return slices.ContainsFunc(in.queue, func(e protocol.Envelope) bool { return !in.held(e, now) })
}

// wakeLooks ends every look once a message an unfiltered reader could take is
// queued. It runs at each queued message, so it reads the queue only when
// somebody looks. Caller holds b.mu.
func (in *inbox) wakeLooks(now time.Time) {
	if !slices.ContainsFunc(in.waiters, func(w *waiter) bool { return w.looks }) || !in.takeable(now) {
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
