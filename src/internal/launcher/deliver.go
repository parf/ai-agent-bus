package launcher

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Message is one for a runtime that cannot read a channel, as the session's light
// client gives it to the launcher: Text is all that the conversation gets, the
// sender and where an answer belongs among it. ID and From are of one line each.
type Message struct {
	ID   string `json:"message_id"`
	From string `json:"from"`
	Text string `json:"text"`
}

// What a runtime's Deliver says when the answer is not a clear yes or no.
var (
	ErrNotNow  = errors.New("the conversation takes no message now")
	ErrUnknown = errors.New("the runtime did not say whether the message arrived")
)

// Answering is a Runtime whose Deliver can wait longer for an answer than the end of a
// session or a reset may: at those a message has Answers in all, from when it was given.
type Answering interface{ Answers() time.Duration }

const (
	doneMost     = 100              // ids; a light client has one message in hand for each connector
	deliverTries = 3                // clear refusals of one message by one conversation
	handWait     = 2 * time.Second  // for the message being given when the session ends
	handReset    = 10 * time.Second // and before a reset: it still belongs to the old conversation
)

// pauses are those between two tries: of a message that is not wanted now, longer
// each time, and of one that was refused. ending is how long the session's end may
// follow a message that was cut off. A test waits less.
var pauses = struct{ first, most, refused, ending time.Duration }{250 * time.Millisecond, 5 * time.Second, 5 * time.Second, 10 * time.Second}

// deliveries is what the launcher has of the messages. The connector that brought
// one can end before the conversation has it, at a reset say. So the launcher keeps
// it in memory until then.
type deliveries struct {
	done  []string  // the ids of the last ones that need nothing more: one can come once more, and late
	held  []Message // brought and not settled: after a reset the next one may be here already
	named bool      // the session has ended, and the person was told of all that were held
	since time.Time // when the message that the runtime has was given to it; under mu
	alive time.Time // when the session was seen to go on after a message was cut off, zero once one has arrived; for who has hand
}

// heard is told of each message that the launcher has from then on, for a test.
var heard = func(Message) {}

// Deliver hands m to the conversation, to the next one after a reset, one message
// at a time. It says true when nobody has to come with m again: it has arrived, or
// it is given up and the person is told. That can take hours. Whoever brought it may
// be gone by then: that changes nothing. It says false when the session ends first:
// the bus must not hear then that m is done with, and gives it to the next session.
func (h *Held) Deliver(m Message) bool {
	hand, giving := h.hands()
	h.mu.Lock()
	switch {
	case slices.Contains(h.done, m.ID):
		h.mu.Unlock()
		return true
	case h.named:
		h.mu.Unlock()
		return false
	case !h.holds(m):
		h.held = append(h.held, m) // before the wait: the session can end during it
		heard(m)
	}
	h.mu.Unlock()
	hand <- struct{}{}
	defer func() { <-hand }()
	h.mu.Lock()
	still, done := h.holds(m), slices.Contains(h.done, m.ID)
	h.mu.Unlock()
	if !still { // brought twice, or named meanwhile
		return done
	}
	pause, tries, to := pauses.first, 0, ""
	for {
		giving <- struct{}{}
		ctx, cancel, session := h.mayDeliver()
		if session != to {
			pause, tries, to = pauses.first, 0, session
		}
		wait := pauses.first // until a program runs
		if session != "" {
			err := h.Give(ctx, session, m)
			cancel()
			why, again := "", false
			switch {
			case err == nil:
				h.alive = time.Time{}
			case errors.Is(err, ErrNotNow):
				wait, pause, again = pause, min(2*pause, pauses.most), true
			case errors.Is(err, ErrUnknown), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
				// When the person quits, the runtime can cut a message off a while before its program has ended.
				// One that fails and goes on costs that wait once a minute, not for every message.
				if time.Since(h.alive) > time.Minute {
					<-giving // a reset need not wait for this
					select {
					case <-h.over():
					case <-time.After(pauses.ending):
						h.alive = time.Now()
					}
					giving <- struct{}{}
				}
				why = "may not have arrived, and is not sent again"
				again = h.ending() // the next session is told that it may have been shown already
			default:
				tries++
				if again = tries < deliverTries; again {
					wait = pauses.refused
				} else {
					why = fmt.Sprintf("is dropped after %d tries", tries)
				}
			}
			if !again {
				h.settle(m)
				<-giving
				if why != "" {
					h.Warn(m.called() + " " + why + ": " + oneLine(err.Error()))
				}
				return true
			}
		}
		<-giving
		if h.gone() {
			if h.ending() { // which names it, once the terminal is the person's again
				return false
			}
			h.nameHeld()
			return true
		}
		select {
		case <-time.After(wait):
		case <-h.over():
		}
	}
}

func (m Message) called() string {
	return oneLine(fmt.Sprintf("message %.40s from %.100s", m.ID, m.From))
}

// holds is for under mu.
func (h *Held) holds(m Message) bool {
	return slices.ContainsFunc(h.held, func(one Message) bool { return one.ID == m.ID })
}

func (h *Held) settle(m Message) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.finish(m)
	h.held = slices.DeleteFunc(h.held, func(one Message) bool { return one.ID == m.ID })
}

// finish is for under mu.
func (h *Held) finish(m Message) {
	h.done = append(h.done, m.ID)
	h.done = h.done[max(0, len(h.done)-doneMost):]
}

// gone says whether this session gets no message any more.
func (h *Held) gone() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ending() || h.env["AGENT_BUS_LOST"] == "1"
}

// nameHeld names what this session has got and no conversation, and says who gets it:
// the next session, but nobody once the name was taken over. It is for when the session
// gets nothing more and the person can read it.
func (h *Held) nameHeld() {
	h.mu.Lock()
	held, next := h.held, "the next session of this name gets it"
	h.held, h.named = nil, h.ending()
	if h.env["AGENT_BUS_LOST"] == "1" {
		next = "ask its sender to send it again"
		for _, m := range held {
			h.finish(m)
		}
	}
	h.mu.Unlock()
	for _, m := range held {
		h.Warn(m.called() + " may not have been delivered; " + next)
	}
}

// hands are two rooms for one: hand for the message that Deliver is about, giving
// while the runtime has it.
func (h *Held) hands() (hand, giving chan struct{}) {
	h.handMade.Do(func() { h.hand, h.giving = make(chan struct{}, 1), make(chan struct{}, 1) })
	return h.hand, h.giving
}

// mayDeliver gives the time that a message has, which rest ends, and the
// conversation it is for: "" when that takes none. It does only while its program
// runs and it is not about to be left.
func (h *Held) mayDeliver() (ctx context.Context, cancel context.CancelFunc, session string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stop == nil || h.committed != nil || h.ending() || h.env["AGENT_BUS_LOST"] == "1" {
		return nil, nil, ""
	}
	ctx, cancel = context.WithCancel(context.Background())
	h.giveUp, h.since = cancel, time.Now()
	return ctx, cancel, h.Session
}

// rest returns when no message is being given any more. What takes longer than wait,
// or than ctx, is told to stop. Whoever calls it has seen to it that no other one is
// begun.
func (h *Held) rest(ctx context.Context, wait time.Duration) {
	_, giving := h.hands()
	if h.Answers > 0 {
		h.mu.Lock()
		wait = min(wait, time.Until(h.since.Add(h.Answers)))
		h.mu.Unlock()
	}
	select {
	case giving <- struct{}{}:
	case <-time.After(wait):
		if !h.stopGiving(giving) {
			return
		}
	case <-ctx.Done():
		if !h.stopGiving(giving) {
			return
		}
	}
	<-giving
}

// stopGiving waits a little for a runtime that is told to stop. One that does not
// listen holds up nothing.
func (h *Held) stopGiving(giving chan struct{}) bool {
	h.mu.Lock()
	giveUp := h.giveUp
	h.mu.Unlock()
	if giveUp != nil {
		giveUp()
	}
	select {
	case giving <- struct{}{}:
		return true
	case <-time.After(handWait):
		return false
	}
}
