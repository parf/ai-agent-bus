package core

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

const noReadersGrace = 30 * time.Second

var ErrNoReaders = errors.New("no readers")

type noReadersError string

func (e noReadersError) Error() string { return protocol.NoReadWaiting(string(e)) }
func (e noReadersError) Unwrap() error { return ErrNoReaders }

type callIDKey struct{}

// WithCallID watches a call only on its own reserved reply read. Ordinary
// consumes, including a later manual read of the same reply, do not watch it.
func WithCallID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, callIDKey{}, id)
}

func (in *inbox) addWaiter(w *waiter) {
	if len(in.waiters) == 0 {
		in.notifyReaderWatch()
	}
	in.waiters = append(in.waiters, w)
}

func (in *inbox) removeWaiter(index int) {
	in.waiters = drop(in.waiters, index)
	if len(in.waiters) == 0 {
		in.zeroReadersSince = time.Now()
		in.notifyReaderWatch()
	}
}

func (in *inbox) deleteWaiter(w *waiter) {
	if index := slices.Index(in.waiters, w); index >= 0 {
		in.removeWaiter(index)
	}
}

// A watch allocates a channel only while a call is looking. Closing it under
// the bus lock wakes any observers without losing even a brief attach/detach.
func (in *inbox) notifyReaderWatch() {
	if in.readerChanged != nil {
		close(in.readerChanged)
		in.readerChanged = nil
	}
}

func (b *Bus) waitCallReply(ctx context.Context, name string, w *waiter, h *hold) (protocol.Envelope, error) {
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for {
		until, changed, stopped := b.checkCallReaders(ctx, name, w, h)
		if stopped {
			return protocol.Envelope{}, noReadersError(h.from[0])
		}
		if changed == nil {
			return b.waitReply(ctx, name, w)
		}
		var tick <-chan time.Time
		if !until.IsZero() {
			timer.Reset(time.Until(until))
			tick = timer.C
		}
		select {
		case <-changed:
			timer.Stop()
		case <-tick:
		case e := <-w.ch:
			return b.handed(name, w, e, ctx)
		case <-ctx.Done():
			if e, delivered := b.settle(name, w); delivered {
				return b.handed(name, w, e, ctx)
			}
			return protocol.Envelope{}, ctx.Err()
		}
	}
}

// The queue test keeps an already picked-up request on its ordinary deadline.
// The final zero check and removing the reply waiter are one operation. A
// reply handed over first wins, and the request itself is never removed here.
func (b *Bus) checkCallReaders(ctx context.Context, name string, w *waiter, h *hold) (time.Time, <-chan struct{}, bool) {
	b.mu.Lock()
	defer b.unlock()
	now := time.Now()
	in := b.inboxes[h.destination]
	if in == nil || !now.Before(h.until) || len(w.ch) != 0 || ctx.Err() != nil {
		return time.Time{}, nil, false
	}
	in.purgeGone()
	if in.readerChanged == nil {
		in.readerChanged = make(chan struct{})
	}
	if len(in.waiters) != 0 || !slices.ContainsFunc(in.queue, func(e protocol.Envelope) bool {
		return e.ID == h.requestID && (e.Expires.IsZero() || now.Before(e.Expires))
	}) {
		return time.Time{}, in.readerChanged, false
	}
	since := h.sentAt
	if in.zeroReadersSince.After(since) {
		since = in.zeroReadersSince
	}
	end := since.Add(noReadersGrace)
	if now.After(end) {
		if replyInbox := b.inboxes[name]; replyInbox != nil {
			replyInbox.deleteWaiter(w)
		}
		return time.Time{}, nil, true
	}
	return end.Add(time.Nanosecond), in.readerChanged, false
}
