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

const (
	doneMost     = 100              // ids; a light client has one message in hand for each connector
	deliverTries = 3                // clear refusals of one message by one conversation
	handWait     = 2 * time.Second  // for the message being given when the session ends
	handReset    = 10 * time.Second // and before a reset: it still belongs to the old conversation
)

// pauses are those between two tries: of a message that is not wanted now, longer
// each time, and of one that was refused. A test waits less.
var pauses = struct{ first, most, refused time.Duration }{250 * time.Millisecond, 5 * time.Second, 5 * time.Second}

// deliveries is what the launcher has of the messages. The bus has given them away
// already, and the light client's part in them ends with its connector, at a reset
// say. So the launcher keeps one in memory until the conversation has it.
type deliveries struct {
	done  []string  // the ids of the last ones that need nothing more: one can come once more, and late
	held  []Message // brought and not settled: after a reset the next one may be here already
	named bool      // the session has ended, and the person was told of all that were held
}

// heard is told of each message that the launcher has from then on, for a test.
var heard = func(Message) {}

// Deliver hands m to the conversation, to the next one after a reset, one message
// at a time. It returns when nobody has to come with m again: it has arrived, or it
// is given up and the person is told. That can take hours. Whoever brought it may
// be gone by then: that changes nothing. One that comes while the session ends is
// named with the others: the bus has given it away, and nobody else gets it.
func (h *Held) Deliver(m Message) {
	hand, giving := h.hands()
	h.mu.Lock()
	switch {
	case slices.Contains(h.done, m.ID):
		h.mu.Unlock()
		return
	case h.named:
		h.finish(m)
		h.mu.Unlock()
		h.Warn(m.unsure())
		return
	case !h.holds(m):
		h.held = append(h.held, m) // before the wait: the session can end during it
		heard(m)
	}
	h.mu.Unlock()
	hand <- struct{}{}
	defer func() { <-hand }()
	h.mu.Lock()
	still := h.holds(m)
	h.mu.Unlock()
	if !still { // brought twice, or named meanwhile
		return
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
			why, refused := "", false
			switch {
			case err == nil:
			case errors.Is(err, ErrNotNow):
				wait, pause = pause, min(2*pause, pauses.most)
			case errors.Is(err, ErrUnknown), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
				why = "may not have arrived, and is not sent again"
			default:
				tries++
				if refused = tries < deliverTries; refused {
					wait = pauses.refused
				} else {
					why = fmt.Sprintf("is dropped after %d tries", tries)
				}
			}
			if !refused && !errors.Is(err, ErrNotNow) {
				h.settle(m)
				<-giving
				if why != "" {
					h.Warn(m.called() + " " + why + ": " + oneLine(err.Error()))
				}
				return
			}
		}
		<-giving
		if h.gone() {
			if !h.ending() { // else the end does it, once the terminal is the person's again
				h.nameHeld()
			}
			return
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

func (m Message) unsure() string {
	return m.called() + " may not have been delivered; ask its sender to send it again"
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

// nameHeld names what the bus has given away and no conversation has got. It is for
// when the session gets nothing more and the person can read it.
func (h *Held) nameHeld() {
	h.mu.Lock()
	held := h.held
	h.held, h.named = nil, h.ending()
	for _, m := range held {
		h.finish(m)
	}
	h.mu.Unlock()
	for _, m := range held {
		h.Warn(m.unsure())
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
	h.giveUp = cancel
	return ctx, cancel, h.Session
}

// rest returns when no message is being given any more. What takes longer than wait,
// or than ctx, is told to stop. Whoever calls it has seen to it that no other one is
// begun.
func (h *Held) rest(ctx context.Context, wait time.Duration) {
	_, giving := h.hands()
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
