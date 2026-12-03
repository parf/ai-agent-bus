package core

import (
	"context"
	"fmt"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A message to a mounted name goes to the remote through its mount, as the
// mount's user, and the answer comes back to the one caller who asked
// (Plans/R1.0-Release/federation.md#one-way-first). Remote callers never
// reach this bus: only an answer to a message this bus forwarded is
// delivered here, and only to that message's caller.

const (
	// forwardMargin is the part of a caller's wait the mount keeps for the
	// way back: the remote's deadline is the local one less this, so the
	// remote's last answer still reaches the caller in time.
	forwardMargin = time.Second
	// maxForwarded bounds the messages one mount holds open for an answer;
	// past it a call is refused, never forgotten.
	maxForwarded = 1000
)

// outbound is what sendHere hands send to forward once the lock is let go:
// the mount and its upstream, the message for the remote, where its answer
// goes here, and the caller's deadline, zero for a message that waits for
// nothing.
type outbound struct {
	up    ports.Upstream
	m     ports.Mount
	msg   ports.Outbound
	route protocol.ReplyTo
	until time.Time
}

// forwarded is one message a mount carried that waits for an answer: the
// mount generation it went through, the local id it answers to, the mounted
// name it went to, the caller's own route and deadline.
type forwarded struct {
	gen   uint32
	id    string
	from  string
	route protocol.ReplyTo
	until time.Time
}

// notSent and unknown are two of a forward's three failures, in this
// daemon's words: the text names the mount and says which it was.
func notSent(prefix, why string) error {
	return fmt.Errorf("%w: mount %s: %s; %w", ErrUpstream, prefix, why, ports.ErrNotSent)
}

func unknown(prefix, why string) error {
	return fmt.Errorf("%w: mount %s: %s; %w", ErrUpstream, prefix, why, ports.ErrOutcomeUnknown)
}

// outbound decides, with b.mu held, what a send to the mounted record rec
// forwards. The remote hears the remote name, the body or ask, the topic and
// the ttl; never the caller's name, its message id or its tag. An answer
// comes back only to the caller, so a reply_to naming anyone else is refused,
// and so are a receipt and a re, which would name this bus's messages.
func (b *Bus) outbound(rec protocol.Record, e protocol.Envelope) (*outbound, error) {
	prefix := mountPrefix(rec.Name)
	if e.Receipt != "" || e.Re != "" {
		return nil, fmt.Errorf("%w: %s is a mounted name: it takes no receipt and no re, which name messages of this bus", ErrKind, rec.Name)
	}
	route := protocol.ReplyTo{Name: e.From, Topic: e.Topic, Tag: e.Tag}
	if e.ReplyTo != nil {
		if e.ReplyTo.Name != e.From {
			return nil, fmt.Errorf("%w: an answer from mounted %s goes only to its caller, not to %s", ErrKind, rec.Name, e.ReplyTo.Name)
		}
		route = *e.ReplyTo
	}
	m, held := b.held[prefix]
	if !held || b.upstream == nil {
		return nil, notSent(prefix, "it is not connected")
	}
	mount, ok := b.records[mountTemplate+"/"+prefix]
	if !ok {
		return nil, notSent(prefix, "it is not connected")
	}
	set, err := readMountSettings(prefix, mount.Config)
	if err != nil {
		return nil, notSent(prefix, "its settings are not usable")
	}
	remote := mountedSource(prefix, rec.Name, set)
	if remote == "" {
		return nil, notSent(prefix, "it shows nothing at "+rec.Name)
	}
	if !e.Deadline.IsZero() {
		b.pruneForwarded(prefix, time.Now())
		if len(b.forwards[prefix]) >= maxForwarded {
			return nil, fmt.Errorf("%w: mount %s holds %d calls waiting for an answer; nothing was sent", ErrFull, prefix, maxForwarded)
		}
	}
	return &outbound{
		up:    b.upstream,
		m:     m,
		msg:   ports.Outbound{To: remote, Body: e.Body, Topic: e.Topic, Ask: e.Ask, TTL: e.TTL},
		route: route,
		until: e.Deadline,
	}, nil
}

// forward sends what sendHere decided, outside b.mu: a slow or silent
// remote holds up its own caller and nobody else. The remote has until the
// caller's deadline less the margin; with no more than the margin left,
// nothing is sent. A message that waits for an answer is recorded the
// moment the remote takes it, before any answer to it can be handed on.
func (b *Bus) forward(e protocol.Envelope, out *outbound) (protocol.Envelope, error) {
	prefix := out.m.Prefix
	ctx, cancel := context.Background(), context.CancelFunc(func() {})
	if !out.until.IsZero() {
		wait := time.Until(out.until) - forwardMargin
		if wait <= 0 {
			return protocol.Envelope{}, notSent(prefix, fmt.Sprintf("too little time left: it keeps %s of a wait for the way back", forwardMargin))
		}
		out.msg.Wait = wait
		ctx, cancel = context.WithDeadline(ctx, out.until.Add(-forwardMargin))
	}
	defer cancel()
	accepted := func(id string) error {
		b.mu.Lock()
		defer b.unlock()
		b.forwardedAs(prefix, id, e, out)
		return nil
	}
	if err := out.up.Forward(ctx, out.m, out.msg, accepted); err != nil {
		return protocol.Envelope{}, fmt.Errorf("%w: mount %s: %w", ErrUpstream, prefix, err)
	}
	b.mu.Lock()
	defer b.unlock()
	b.note(e)
	return e, nil
}

// forwardedAs records that the remote took e as id, when e waits for an
// answer, and holds that answer for the caller's own filtered reader as a
// local one would be (reserve). Caller holds b.mu.
func (b *Bus) forwardedAs(prefix, id string, e protocol.Envelope, out *outbound) {
	if out.until.IsZero() || id == "" {
		return
	}
	if b.forwards == nil {
		b.forwards = map[string]map[string]*forwarded{}
	}
	if b.forwards[prefix] == nil {
		b.forwards[prefix] = map[string]*forwarded{}
	}
	b.forwards[prefix][id] = &forwarded{gen: out.m.Gen, id: e.ID, from: e.To, route: out.route, until: out.until}
	b.reserve(e)
}

// pruneForwarded forgets the messages of a mount whose caller's deadline has
// passed: an answer after it answers nothing. Caller holds b.mu.
func (b *Bus) pruneForwarded(prefix string, now time.Time) {
	for id, f := range b.forwards[prefix] {
		if !now.Before(f.until) {
			delete(b.forwards[prefix], id)
		}
	}
}

// MountAnswered takes one message the mount's user received on the remote
// under the mount's tag (ports.Upstream). It is delivered only when it
// answers a message this mount generation forwarded and its caller still
// waits for: to that caller alone, on the caller's own route, from the
// mounted name, as the answer to the caller's own message. Anything else is
// dropped, and the journal hears that and how often, never the remote's
// words.
func (b *Bus) MountAnswered(m ports.Mount, a ports.Answer) {
	b.mu.Lock()
	defer b.unlock()
	now := time.Now()
	b.pruneForwarded(m.Prefix, now)
	f := b.forwards[m.Prefix][a.Re]
	if f == nil || f.gen != m.Gen || a.Ask || (a.Receipt != "" && a.Receipt != protocol.ReceiptAck && a.Receipt != protocol.ReceiptDone) {
		b.warnRepeated("mount %s dropped a message in its user's remote inbox: it answers nothing this bus forwarded", m.Prefix)
		return
	}
	e := protocol.Envelope{
		ID: newID(), At: now,
		From: f.from, To: f.route.Name, Topic: f.route.Topic, Tag: f.route.Tag,
		Re: f.id, Body: a.Body, Receipt: a.Receipt,
	}
	// The answer comes from the mounted name, so its caller's rules are asked
	// of that name: a User takes it while the record still admits the User.
	rec, err := b.answerFrom(f.from, f.route.Name)
	if err == nil {
		if d, lerr := life(rec.TTL, ""); lerr == nil && d > 0 {
			e.Expires = e.At.Add(d)
		}
		b.fanouts = 0
		err = b.route(rec, e)
	}
	if err != nil {
		b.warnRepeated("mount %s could not hand an answer from %s to %s: %v", m.Prefix, f.from, f.route.Name, err)
		return
	}
	b.note(e)
}

// answerFrom is the target an answer from the mounted name from goes to: a
// known caller with a queue here, and a User only while from may reach it,
// as a User takes messages only from agents it may reach. Caller holds b.mu.
func (b *Bus) answerFrom(from, to string) (protocol.Record, error) {
	rec, known := b.entity(to)
	if !known {
		return protocol.Record{}, fmt.Errorf("no such receiver: %s (%w)", to, ErrUnknown)
	}
	if rec.Kind == protocol.KindUser {
		if err := b.mayDeliverToUser(from, rec); err != nil {
			return protocol.Record{}, err
		}
	}
	if !onBus(rec) {
		return protocol.Record{}, fmt.Errorf("%w: %s is external and takes no answer over this bus", ErrKind, to)
	}
	return rec, nil
}
