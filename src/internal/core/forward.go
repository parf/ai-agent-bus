package core

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A message to a mounted name goes to the remote through its mount, as the
// mount's user, and the answer comes back to the one caller who asked
// (Plans/R1.0-Release/federation.md#one-way-first). Remote callers never
// reach this bus: only an answer to a message this bus forwarded is
// delivered here, and only into that message's caller's own inbox.

const (
	// forwardMargin is the part of a caller's wait the mount keeps for the
	// way back: the remote's deadline is the local one less this, so the
	// remote's last answer still reaches the caller in time.
	forwardMargin = time.Second
	// maxRemoteID is the longest remote message id a forward is recorded by.
	maxRemoteID = 64
)

// outbound is what sendHere hands send to forward once the lock is let go:
// the mount as held, incarnation included, and its upstream; the message for
// the remote; the mounted record and the caller, each with its record ID,
// and the caller's own route; the caller's deadline, zero for a message that
// waits for nothing; and whether a slot was taken for its answer.
type outbound struct {
	up       ports.Upstream
	m        ports.Mount
	msg      ports.Outbound
	to       string
	toID     uint32
	caller   string
	callerID uint32
	route    protocol.ReplyTo
	until    time.Time
	slot     bool
}

// forwarded is one message a mount carried that waits for an answer: the
// mount as it was held when the remote took it, the local id it answers to,
// the mounted record and the caller by name and record ID, the caller's own
// route and deadline.
type forwarded struct {
	m        ports.Mount
	id       string
	to       string
	toID     uint32
	caller   string
	callerID uint32
	route    protocol.ReplyTo
	until    time.Time
}

// notSent, refused and unknown are a forward's three failures, in this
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
// and so are a receipt and a re, which would name this bus's messages. A
// message that waits for an answer takes its slot now, before anything is
// sent; forward gives it back.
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
	m, set, remote, err := b.mountRoute(rec.Name)
	if err != nil {
		return nil, err
	}
	caller, ok := b.records[e.From]
	if !ok {
		return nil, fmt.Errorf("no such sender: %s (%w)", e.From, ErrUnknown)
	}
	out := &outbound{
		up:  b.upstream,
		m:   m,
		msg: ports.Outbound{To: remote, Body: e.Body, Topic: e.Topic, Ask: e.Ask, TTL: e.TTL},
		to:  rec.Name, toID: rec.ID, caller: caller.Name, callerID: caller.ID,
		route: route,
		until: e.Deadline,
	}
	if e.Deadline.IsZero() {
		return out, nil
	}
	if time.Until(e.Deadline) <= forwardMargin {
		return nil, notSent(prefix, fmt.Sprintf("too little time left: it keeps %s of a wait for the way back", forwardMargin))
	}
	if err := b.slot(prefix, set); err != nil {
		return nil, err
	}
	out.slot = true
	return out, nil
}

// mountRoute is where an operation on the mounted record name goes: its
// mount as held, that mount's settings, and the remote name it shows there.
// A mount not held, unusable, or no longer showing name sends nothing.
// Caller holds b.mu.
func (b *Bus) mountRoute(name string) (ports.Mount, mountSettings, string, error) {
	prefix := mountPrefix(name)
	m, held := b.held[prefix]
	if !held || b.upstream == nil {
		return ports.Mount{}, mountSettings{}, "", notSent(prefix, "it is not connected")
	}
	mount, ok := b.records[mountTemplate+"/"+prefix]
	if !ok {
		return ports.Mount{}, mountSettings{}, "", notSent(prefix, "it is not connected")
	}
	set, err := readMountSettings(prefix, mount.Config)
	if err != nil {
		return ports.Mount{}, mountSettings{}, "", notSent(prefix, "its settings are not usable")
	}
	remote := mountedSource(prefix, name, set)
	if remote == "" {
		return ports.Mount{}, mountSettings{}, "", notSent(prefix, "it shows nothing at "+name)
	}
	return m, set, remote, nil
}

// slot takes one of the mount's max_calls for an operation on its way.
// max_calls bounds everything the mount holds: its calls waiting for an
// answer, those ended within their wait, whose ids stay spent, the remote
// locks its user may hold, and every call, key-value and lock operation on
// its way. Past it an operation is refused before anything is sent, and
// nothing held is forgotten to make room. unslot gives it back. Caller holds
// b.mu.
func (b *Bus) slot(prefix string, set mountSettings) error {
	now := time.Now()
	b.pruneForwarded(prefix, now)
	b.pruneLeases(prefix, now)
	if len(b.forwards[prefix])+len(b.spent[prefix])+b.forwarding[prefix]+len(b.leases[prefix]) >= set.calls {
		return fmt.Errorf("%w: mount %s holds %d calls and locks, waiting for an answer, ended within their wait or on their way; nothing was sent", ErrFull, prefix, set.calls)
	}
	if b.forwarding == nil {
		b.forwarding = map[string]int{}
	}
	b.forwarding[prefix]++
	return nil
}

// forward sends what sendHere decided, outside b.mu: a slow or silent
// remote holds up its own caller and nobody else. The remote has until the
// caller's deadline less the margin. A message that waits for an answer is
// recorded the moment the remote takes it, before any answer to it can be
// handed on, and only while the mount is still held as it was.
func (b *Bus) forward(e protocol.Envelope, out *outbound) (protocol.Envelope, error) {
	prefix := out.m.Prefix
	defer func() {
		if out.slot {
			b.mu.Lock()
			b.unslot(prefix)
			b.unlock()
		}
	}()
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
		return b.forwardedAs(id, e, out)
	}
	if err := out.up.Forward(ctx, out.m, out.msg, accepted); err != nil {
		if errors.Is(err, ErrUpstream) {
			return protocol.Envelope{}, err
		}
		return protocol.Envelope{}, fmt.Errorf("%w: mount %s: %w", ErrUpstream, prefix, err)
	}
	b.mu.Lock()
	defer b.unlock()
	b.note(e)
	return e, nil
}

// forwardedAs records that the remote took e as id, when e waits for an
// answer, and holds that answer for the caller's own filtered reader as a
// local one would be (reserve). It refuses an id that is no remote message
// id, and a mount no longer held as the message went through it, or whose
// record now names another: none of these can be told apart from another's
// answer, so none is recorded, and the caller hears the remote may have
// taken it. An id already in use, by a call waiting or by one over before
// its deadline, fails closed: neither call is answered. Caller holds b.mu.
func (b *Bus) forwardedAs(id string, e protocol.Envelope, out *outbound) error {
	if out.until.IsZero() {
		return nil
	}
	prefix := out.m.Prefix
	switch {
	case !remoteID(id):
		b.warnRepeated("mount %s's remote took a message under an id that is not one: its answer would answer nothing", prefix)
		return unknown(prefix, "the remote's id for it is not one")
	case b.held[prefix] != out.m || b.records[out.to].ID != out.toID:
		b.spend(prefix, id, out.until)
		return unknown(prefix, "it changed while the message was on its way")
	case b.forwards[prefix][id] != nil || b.spent[prefix][id].After(time.Now()):
		if f := b.forwards[prefix][id]; f != nil {
			b.endForwarded(prefix, id, f)
		}
		b.spend(prefix, id, out.until)
		b.warnRepeated("mount %s's remote took two messages under one id: neither is answered, and their callers time out", prefix)
		return unknown(prefix, "the remote's id for it is already in use")
	}
	if b.forwards == nil {
		b.forwards = map[string]map[string]*forwarded{}
	}
	if b.forwards[prefix] == nil {
		b.forwards[prefix] = map[string]*forwarded{}
	}
	b.forwards[prefix][id] = &forwarded{m: out.m, id: e.ID, to: out.to, toID: out.toID, caller: out.caller, callerID: out.callerID, route: out.route, until: out.until}
	b.expire(prefix, id, out.until)
	// From here the call counts as waiting, no longer as on its way: never
	// both.
	if out.slot {
		b.unslot(prefix)
		out.slot = false
	}
	b.reserve(e)
	return nil
}

// unslot gives back the slot of a call on its way through a mount, and
// forgets a count that reaches zero. Caller holds b.mu.
func (b *Bus) unslot(prefix string) {
	if b.forwarding[prefix]--; b.forwarding[prefix] <= 0 {
		delete(b.forwarding, prefix)
	}
}

// remoteID says whether id is a message id as this protocol writes one:
// lower-case hex, no longer than maxRemoteID.
func remoteID(id string) bool {
	if id == "" || len(id) > maxRemoteID {
		return false
	}
	for i := 0; i < len(id); i++ {
		if c := id[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// endForwarded ends a waiting call: its id stays spent until the call's
// deadline, so the remote using it again within that time is a duplicate,
// never another call's answer. Caller holds b.mu.
func (b *Bus) endForwarded(prefix, id string, f *forwarded) {
	delete(b.forwards[prefix], id)
	if len(b.forwards[prefix]) == 0 {
		delete(b.forwards, prefix)
	}
	b.spend(prefix, id, f.until)
}

// spend keeps id as used by a call of the mount until at least until.
// Caller holds b.mu.
func (b *Bus) spend(prefix, id string, until time.Time) {
	if b.spent == nil {
		b.spent = map[string]map[string]time.Time{}
	}
	if b.spent[prefix] == nil {
		b.spent[prefix] = map[string]time.Time{}
	}
	if until.After(b.spent[prefix][id]) {
		b.spent[prefix][id] = until
		b.expire(prefix, id, until)
	}
}

// deadline is when a mount's call, waiting or ended, is over: its id and
// its caller's deadline.
type deadline struct {
	id    string
	until time.Time
}

// deadlines is a mount's deadline heap, earliest first (container/heap).
type deadlines []deadline

func (d deadlines) Len() int           { return len(d) }
func (d deadlines) Less(i, j int) bool { return d[i].until.Before(d[j].until) }
func (d deadlines) Swap(i, j int)      { d[i], d[j] = d[j], d[i] }
func (d *deadlines) Push(x any)        { *d = append(*d, x.(deadline)) }
func (d *deadlines) Pop() any {
	old := *d
	x := old[len(old)-1]
	*d = old[:len(old)-1]
	return x
}

// expire puts id's deadline on the mount's heap, so pruning finds it
// without a scan. Caller holds b.mu.
func (b *Bus) expire(prefix, id string, until time.Time) {
	if b.expiry == nil {
		b.expiry = map[string]*deadlines{}
	}
	if b.expiry[prefix] == nil {
		b.expiry[prefix] = &deadlines{}
	}
	heap.Push(b.expiry[prefix], deadline{id, until})
}

// pruneForwarded forgets what of a mount's calls is over, earliest first
// off the mount's deadline heap and each by its key: a waiting call past its
// caller's deadline, whose answer would now answer nothing, and a spent id
// whose time is over. Empty tables go too. Caller holds b.mu.
func (b *Bus) pruneForwarded(prefix string, now time.Time) {
	h := b.expiry[prefix]
	for h != nil && h.Len() > 0 && !now.Before((*h)[0].until) {
		d := heap.Pop(h).(deadline)
		if f := b.forwards[prefix][d.id]; f != nil && !now.Before(f.until) {
			delete(b.forwards[prefix], d.id)
		}
		if until, ok := b.spent[prefix][d.id]; ok && !now.Before(until) {
			delete(b.spent[prefix], d.id)
		}
	}
	if h != nil && h.Len() == 0 {
		delete(b.expiry, prefix)
	}
	if len(b.forwards[prefix]) == 0 {
		delete(b.forwards, prefix)
	}
	if len(b.spent[prefix]) == 0 {
		delete(b.spent, prefix)
	}
}

// retireForwarded ends every waiting call that went through a mount no
// longer held as it was: its id stays spent until the call's deadline, the
// journal counts them, and their callers time out, since no answer can be
// told to be theirs. Every waiting call of a prefix went through the
// incarnation held when the remote took it, so one look per prefix tells.
// Called by holdMounts, b.mu held.
func (b *Bus) retireForwarded() {
	for prefix, waiting := range b.forwards {
		var through ports.Mount
		for _, f := range waiting {
			through = f.m
			break
		}
		if b.held[prefix] == through {
			continue
		}
		for id, f := range waiting {
			b.spend(prefix, id, f.until)
		}
		delete(b.forwards, prefix)
		b.report(ports.Warning, "mount %s dropped %d calls waiting for an answer: the mount changed, and their callers will time out", prefix, len(waiting))
	}
}

// MountAnswered takes one message the mount's user received on the remote
// under the mount's tag (ports.Upstream). It is delivered only when it
// answers a message this mount, as it is held now, forwarded and whose
// caller still waits: straight into that caller's own inbox, from the
// mounted name, as the answer to the caller's own message, and never on
// through a route or a copy. The caller and the mounted record must be the
// records the message went between, not others under their names. A body
// answer or a done ends the call, and a later one answers nothing; an ack
// keeps it open. Anything else is dropped, and the journal hears that and
// how often, never the remote's words.
func (b *Bus) MountAnswered(m ports.Mount, a ports.Answer) {
	b.mu.Lock()
	defer b.unlock()
	now := time.Now()
	b.pruneForwarded(m.Prefix, now)
	f := b.forwards[m.Prefix][a.Re]
	if f == nil || !now.Before(f.until) || f.m != m || b.held[m.Prefix] != m || a.Ask || (a.Receipt != "" && a.Receipt != protocol.ReceiptAck && a.Receipt != protocol.ReceiptDone) {
		b.warnRepeated("mount %s dropped a message in its user's remote inbox: it answers nothing this bus forwarded", m.Prefix)
		return
	}
	if a.Receipt != protocol.ReceiptAck {
		b.endForwarded(m.Prefix, a.Re, f)
	}
	to, toOK := b.records[f.to]
	caller, callerOK := b.entity(f.caller)
	if !toOK || to.ID != f.toID || !callerOK || caller.ID != f.callerID {
		b.endForwarded(m.Prefix, a.Re, f)
		b.warnRepeated("mount %s dropped an answer: the record it answers is gone, or another now holds its name", m.Prefix)
		return
	}
	e := protocol.Envelope{
		ID: newID(), At: now,
		From: f.to, To: f.caller, Topic: f.route.Topic, Tag: f.route.Tag,
		Re: f.id, Body: a.Body, Receipt: a.Receipt,
	}
	if d, err := life(caller.TTL, ""); err == nil && d > 0 {
		e.Expires = e.At.Add(d)
	}
	if err := b.deliver(caller, b.ensure(caller.Name), e); err != nil {
		b.warnRepeated("mount %s could not hand an answer from %s to %s: %v", m.Prefix, f.to, f.caller, err)
		return
	}
	b.note(e)
}
