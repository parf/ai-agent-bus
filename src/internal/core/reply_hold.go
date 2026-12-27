package core

import (
	"fmt"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A caller that waits for its own answer names its own inbox as the reply
// route. Between its send and its filtered read, and again after each receipt,
// no filtered read is outstanding, and the answer would go to whatever
// unfiltered reader the inbox has (a push adapter) and be lost to the caller.
// So the bus holds that reply — only that one — for filtered readers until the
// caller's deadline. It never drops or refuses: a held message is queued, and
// the unfiltered reader gets it when the hold ends.
// See docs/04-messaging.md#request-and-reply.

const (
	// maxHolds bounds the reservations one inbox keeps; a send past it
	// behaves as before, it is not refused.
	maxHolds = 64
	// maxHold bounds how long one reservation lasts, whatever the wait.
	maxHold = 10 * time.Minute
)

// hold is one reservation on a caller's own inbox: the replies to one request.
type hold struct {
	from                   []string // the name the request went to, and each one it was forwarded on to
	topic, tag             string
	until                  time.Time
	timer                  *time.Timer
	requestID, destination string
	selfAsk                bool
	sentAt                 time.Time
	full                   int // messages in the caller's inbox when it refused the answer; 0 if it did not
}

// reserve makes the reservation a send with a wait asks for, when it names
// its own reply route: reply_to is the sender itself, with a topic and a tag.
// A reply_to naming anyone else reserves nothing, since the sender is then not
// the one reading the answer. Caller holds b.mu.
func (b *Bus) reserve(e protocol.Envelope, destination string) {
	if e.ReplyTo == nil || e.ReplyTo.Name != e.From ||
		e.Topic == "" || e.Tag == "" || e.Deadline.IsZero() {
		return
	}
	self := e.To == e.From
	if self {
		// A self-ask's reply uses a separate route in the same inbox. The
		// unfiltered reader keeps getting the request and its other work.
		if e.Ask == "" || e.ReplyTo.Topic == "" || e.ReplyTo.Tag == "" ||
			e.ReplyTo.Topic == e.Topic || e.ReplyTo.Tag == e.Tag {
			return
		}
	} else if e.ReplyTo.Topic != e.Topic || e.ReplyTo.Tag != e.Tag {
		return
	}
	// Only a name with a queue here keeps reservations.
	if rec, known := b.entity(e.From); !known || !onBus(rec) {
		return
	}
	now := e.At
	until := e.Deadline
	if limit := now.Add(maxHold); until.After(limit) {
		until = limit
	}
	if !until.After(now) {
		return
	}
	in := b.ensure(e.From)
	in.holds = liveHolds(in.holds, now)
	if len(in.holds) >= maxHolds {
		return
	}
	// The answer comes from the name the request was addressed to, or from
	// whichever one a forwarding route carried it to.
	from := []string{e.To}
	for name := e.To; len(from) <= maxForwards; {
		name = b.resolve(name)
		rec, ok := b.entity(name)
		if !ok || (rec.Kind != protocol.KindAgent && rec.Kind != protocol.KindQueue) || len(rec.Subs) != 1 {
			break
		}
		name = rec.Subs[0]
		from = append(from, name)
	}
	h := &hold{from: from, topic: e.ReplyTo.Topic, tag: e.ReplyTo.Tag, until: until,
		requestID: e.ID, destination: destination, sentAt: e.At, selfAsk: self}
	h.timer = time.AfterFunc(until.Sub(now), func() { b.release(e.From, h) })
	in.holds = append(in.holds, h)
}

func (h *hold) sender(name string) bool {
	for _, f := range h.from {
		if f == name {
			return true
		}
	}
	return false
}

// liveHolds drops the reservations whose moment has passed.
func liveHolds(hs []*hold, now time.Time) []*hold {
	kept := hs[:0]
	for _, h := range hs {
		if now.Before(h.until) {
			kept = append(kept, h)
			continue
		}
		h.timer.Stop()
	}
	for i := len(kept); i < len(hs); i++ {
		hs[i] = nil
	}
	return kept
}

// holds says whether e is a reply this reservation keeps for its caller's own
// filtered reader: from a name the request was sent or forwarded to, on its
// topic and tag.
func (h *hold) holds(e protocol.Envelope, now time.Time) bool {
	return now.Before(h.until) && h.sender(e.From) && e.Topic == h.topic && e.Tag == h.tag &&
		(!h.selfAsk || e.Re == h.requestID)
}

func (in *inbox) held(e protocol.Envelope, now time.Time) bool {
	for _, h := range in.holds {
		if h.holds(e, now) {
			return true
		}
	}
	return false
}

// refusedReply notes that a full inbox refused the answer its caller waits for.
// It happens only between that caller's reads: a waiting one is handed the
// answer past the queue. Caller holds b.mu.
func (in *inbox) refusedReply(e protocol.Envelope, now time.Time) {
	if e.Receipt == protocol.ReceiptAck {
		return
	}
	for _, h := range in.holds {
		if h.holds(e, now) {
			h.full = len(in.queue)
		}
	}
}

// replyRefused is how many messages filled the inbox when it refused the answer
// on this topic and tag, or 0. Caller holds b.mu.
func (in *inbox) replyRefused(topic, tag string, now time.Time) int {
	for _, h := range in.holds {
		if h.full > 0 && h.topic == topic && h.tag == tag && now.Before(h.until) {
			return h.full
		}
	}
	return 0
}

// ownInboxFull is ErrFull for the caller whose own inbox refused the answer:
// it holds n messages.
type ownInboxFull struct {
	name string
	n    int
}

func (e ownInboxFull) Error() string {
	return fmt.Sprintf("the answer came, but your own inbox %[1]s is full (%[2]d messages), so it was refused and is lost. "+
		"The request may have been carried out, so check before you send it again. "+
		"Empty the inbox first: agent-bus consume --inbox='%[1]s' --follow (Ctrl-C once nothing more comes)", e.name, e.n)
}
func (ownInboxFull) Unwrap() error { return ErrFull }

// served ends the reservation e answers, when a filtered reader takes it: the
// first message that is not a receipt is the answer, and what follows on the
// same topic and tag is nobody's reply. Caller holds b.mu.
func (in *inbox) served(e protocol.Envelope, now time.Time) {
	if e.Receipt != "" {
		return
	}
	for i, h := range in.holds {
		if h.holds(e, now) {
			h.timer.Stop()
			in.holds = append(in.holds[:i], in.holds[i+1:]...)
			// Kept for the one case the reply does not reach its reader: a
			// requeue puts the reservation back (restore).
			for id, t := range in.taken {
				if !now.Before(t.until) {
					delete(in.taken, id)
				}
			}
			if in.taken == nil {
				in.taken = map[string]*hold{}
			}
			if len(in.taken) < maxHolds {
				in.taken[e.ID] = h
			}
			return
		}
	}
}

// restore puts back the reservation a filtered read ended by taking e, when e
// goes back to the inbox unread: otherwise the caller's answer would go to the
// unfiltered reader. Caller holds b.mu.
func (b *Bus) restore(name string, in *inbox, e protocol.Envelope, now time.Time) {
	h := in.taken[e.ID]
	if h == nil {
		return
	}
	delete(in.taken, e.ID)
	in.holds = liveHolds(in.holds, now)
	if !now.Before(h.until) || len(in.holds) >= maxHolds {
		return
	}
	h.timer = time.AfterFunc(h.until.Sub(now), func() { b.release(name, h) })
	in.holds = append(in.holds, h)
}

// release ends a reservation at its moment and offers what it kept back to an
// unfiltered reader that is blocked on the inbox. Without it a held reply on a
// quiet inbox would wait for the next send.
func (b *Bus) release(name string, h *hold) {
	b.mu.Lock()
	defer b.unlock()
	in := b.inboxes[name]
	if in == nil {
		return
	}
	for i, x := range in.holds {
		if x == h {
			in.holds = append(in.holds[:i], in.holds[i+1:]...)
			break
		}
	}
	now := time.Now()
	b.prune(in, now)
	for i := 0; i < len(in.queue); {
		e := in.queue[i]
		if in.held(e, now) {
			i++
			continue
		}
		w := in.unfilteredWaiter()
		if w == nil {
			in.wakeLooks(now)
			return
		}
		in.queue = take(in.queue, i)
		in.out++
		in.deleteWaiter(w)
		w.ch <- e
	}
}

func (in *inbox) unfilteredWaiter() *waiter {
	for _, w := range in.waiters {
		if !w.filtered {
			return w
		}
	}
	return nil
}
