package core

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
)

// A mounted record's locks are checked here and done there
// (Plans/R1.0-Release/federation.md#one-way-first). The local table decides
// who holds each lock here, so local holders stay distinct; while any of
// them holds one, the mount's user holds the remote's, and the remote sees
// that one holder throughout. The face takes and gives back the local hold;
// this file is the remote side, one operation at a time for each lock
// (MountedLock).
//
// - A take goes after the local one, with the same ttl, so the remote's
//   lease always ends after the local one. It never waits on the remote:
//   a lock held there by anybody else is busy at once.
// - A local holder handing over to the next one extends the remote lease;
//   a release reaches the remote only when no local holder remains.
// - An outcome that is unknown leaves the lock busy to every local take
//   until the lease it may have made ends, and is never taken for ours.
// - Nothing is kept across a restart: a lease of before stays busy until
//   the remote's own ttl ends it.

// lease is what the mount's user may hold of one remote lock: until is the
// latest its remote lease may end, maybe that the last outcome is unknown,
// and turn lets one operation on the lock reach the remote at a time, taken
// and given back only in MountedLock. refs counts the operations holding or
// waiting for the turn.
type lease struct {
	until time.Time
	maybe bool
	turn  chan struct{}
	refs  int
}

// LockTurn is one operation's turn at the remote side of a mounted record's
// lock, for the function MountedLock runs with it and only while it runs.
type LockTurn struct {
	b    *Bus
	op   *mountOp
	key  string
	name string
	l    *lease
}

// MountedLock runs do with the turn at the remote side of record's lock name
// when record is mounted, and runs nothing for any other record; a mounted
// name whose record is gone is no such record. It routes the operation as a
// call is routed, takes a slot of the mount's max_calls, and waits up to ctx
// for any earlier operation on the same lock to end. The turn is taken and
// given back here and nowhere else, each by the one operation that took it,
// so the next operation always gets it. Caller holds nothing.
func (b *Bus) MountedLock(ctx context.Context, record, name string, do func(*LockTurn) error) error {
	t, err := b.lockEntry(record, name)
	if t == nil {
		return err
	}
	defer t.leave()
	select {
	case t.l.turn <- struct{}{}:
	case <-ctx.Done():
		return notSent(t.op.prefix, "an earlier operation on the lock did not end in time")
	}
	defer func() { <-t.l.turn }()
	return do(t)
}

// lockEntry routes one operation on record's lock name, takes its slot and
// counts it on the lock's lease, made here when the lock has none. A record
// that is not mounted has none. Caller holds nothing.
func (b *Bus) lockEntry(record, name string) (*LockTurn, error) {
	record = LockRecord(record)
	if mountPrefix(record) == "" {
		return nil, nil
	}
	b.mu.Lock()
	defer b.unlock()
	r, live := b.entity(record)
	if !live {
		return nil, ErrUnknown
	}
	op, err := b.mountedOp(r.Name)
	if err != nil {
		return nil, err
	}
	key := strconv.FormatUint(uint64(r.ID), 10) + "/" + name
	if b.leases == nil {
		b.leases = map[string]map[string]*lease{}
	}
	if b.leases[op.prefix] == nil {
		b.leases[op.prefix] = map[string]*lease{}
	}
	l := b.leases[op.prefix][key]
	if l == nil {
		l = &lease{turn: make(chan struct{}, 1)}
		b.leases[op.prefix][key] = l
	}
	l.refs++
	return &LockTurn{b: b, op: op, key: key, name: name, l: l}, nil
}

// leave ends an operation counted by lockEntry: it gives its slot back, and
// a lease that no operation holds or waits for and that has ended is
// forgotten.
func (t *LockTurn) leave() {
	b := t.b
	b.mu.Lock()
	defer b.unlock()
	t.l.refs--
	if t.l.refs == 0 && !time.Now().Before(t.l.until) && b.leases[t.op.prefix][t.key] == t.l {
		delete(b.leases[t.op.prefix], t.key)
		if len(b.leases[t.op.prefix]) == 0 {
			delete(b.leases, t.op.prefix)
		}
	}
	b.unslot(t.op.prefix)
}

// Busy refuses a local take while an unknown outcome may have left the
// remote lock held for an earlier holder: it is never taken for ours.
func (t *LockTurn) Busy() error {
	if t.l.maybe && time.Now().Before(t.l.until) {
		return fmt.Errorf("%w: mount %s's remote may still hold it after an outcome that is unknown, until %s at the latest", ErrBusy, t.op.prefix, t.l.until.UTC().Format(time.RFC3339))
	}
	return nil
}

// Take takes the remote lock for the local holder just granted it, whose
// hold ends at cut. A lease the mount's user still holds for the holder
// before is extended to the new one, so the remote sees no release between
// them; one the remote no longer holds is taken anew. Any failure leaves the
// caller to give the local hold back.
func (t *LockTurn) Take(ctx context.Context, ttl time.Duration, cut time.Time) error {
	if err := t.Busy(); err != nil {
		return err
	}
	ctx, cancel := context.WithDeadline(ctx, cut)
	defer cancel()
	if !t.l.maybe && time.Now().Before(t.l.until) {
		err := t.remote(ctx, ports.LockOpExtend, ttl)
		var no ports.Refusal
		if !errors.As(err, &no) || no.Status != http.StatusNotFound {
			return t.failed(err)
		}
	}
	return t.failed(t.remote(ctx, ports.LockOpTake, ttl))
}

// Extend extends the remote lease for the local holder whose hold ends at
// cut, and answers when it was sent: the local hold may run to that plus
// ttl, which the remote's lease outlasts. A refusal means the remote no
// longer holds it for this mount, and the caller ends the local hold.
func (t *LockTurn) Extend(ctx context.Context, ttl time.Duration, cut time.Time) (time.Time, error) {
	ctx, cancel := context.WithDeadline(ctx, cut)
	defer cancel()
	sent := time.Now()
	return sent, t.failed(t.remote(ctx, ports.LockOpExtend, ttl))
}

// GiveBack gives a mounted record's remote lock back after a local release,
// once no local holder remains: holding says whether one does, asked
// holding the lock's turn, so a holder handed the lock meanwhile keeps the
// remote lease and the remote sees no release between them. A failure is
// journalled and left to the remote's ttl, since the local hold is already
// given back. Nothing happens for a record that is not mounted.
func (b *Bus) GiveBack(ctx context.Context, record, name string, holding func() bool) {
	err := b.MountedLock(ctx, record, name, func(t *LockTurn) error {
		if holding() || !time.Now().Before(t.l.until) {
			return nil
		}
		if err := t.remote(ctx, ports.LockOpRelease, 0); err != nil {
			b.mu.Lock()
			b.warnRepeated("mount %s could not give back a lock its user may hold on the remote: %s; the remote's ttl ends it", t.op.prefix, t.failed(err).Error())
			b.unlock()
		}
		return nil
	})
	if err != nil && !errors.Is(err, ErrUnknown) {
		b.mu.Lock()
		b.warnRepeated("mount %s could not give back a lock its user may hold on the remote: %s; the remote's ttl ends it", mountPrefix(LockRecord(record)), err.Error())
		b.unlock()
	}
}

// Mounted says whether record names a mounted record, whose locks and
// key-value store are its remote's.
func Mounted(record string) bool {
	return mountPrefix(LockRecord(record)) != ""
}

// remote sends one lock operation and keeps what it means for the lease: a
// yes is a lease to now plus ttl at the latest, a refusal is none, an
// unknown outcome may be either until then, and nothing sent changes
// nothing.
func (t *LockTurn) remote(ctx context.Context, op string, ttl time.Duration) error {
	err := t.op.up.Lock(ctx, t.op.m, ports.LockOp{Op: op, Record: t.op.remote, Name: t.name, TTL: ttl})
	now := time.Now()
	b := t.b
	b.mu.Lock()
	defer b.unlock()
	switch {
	case err == nil && op == ports.LockOpRelease, errors.Is(err, ports.ErrRefused):
		t.l.until, t.l.maybe = time.Time{}, false
	case err == nil:
		t.l.until, t.l.maybe = now.Add(ttl), false
		b.leaseEnds(t.op.prefix, t.key, t.l.until)
	case errors.Is(err, ports.ErrOutcomeUnknown) && op != ports.LockOpRelease:
		if end := now.Add(ttl); end.After(t.l.until) {
			t.l.until = end
			b.leaseEnds(t.op.prefix, t.key, end)
		}
		t.l.maybe = true
	}
	return err
}

// failed says a remote's failure of a lock operation in this daemon's
// words: busy is a lock held there by another, or by this mount from before
// a restart; not found is no such lock or record there; any other is the
// mount's.
func (t *LockTurn) failed(err error) error {
	var no ports.Refusal
	switch {
	case err == nil:
		return nil
	case !errors.As(err, &no):
	case no.Status == http.StatusConflict && no.Kind == "busy":
		return fmt.Errorf("%w: mount %s's remote holds it for another; %w", ErrBusy, t.op.prefix, ports.ErrRefused)
	case no.Status == http.StatusNotFound && no.Kind == "not_found":
		return fmt.Errorf("%w: mount %s's remote holds no such lock, or no such record; %w", ErrUnknown, t.op.prefix, ports.ErrRefused)
	}
	return mountFailed(t.op.prefix, err)
}

// leaseEnds records when a lease may end, for pruneLeases. Caller holds
// b.mu.
func (b *Bus) leaseEnds(prefix, key string, until time.Time) {
	if b.leaseExpiry == nil {
		b.leaseExpiry = map[string]*deadlines{}
	}
	h := b.leaseExpiry[prefix]
	if h == nil {
		h = &deadlines{}
		b.leaseExpiry[prefix] = h
	}
	heap.Push(h, deadline{id: key, until: until})
}

// pruneLeases forgets each lease that has ended and that no operation
// holds, earliest first, without looking at the rest. Caller holds b.mu.
func (b *Bus) pruneLeases(prefix string, now time.Time) {
	h := b.leaseExpiry[prefix]
	for h != nil && h.Len() > 0 && !now.Before((*h)[0].until) {
		d := heap.Pop(h).(deadline)
		if l := b.leases[prefix][d.id]; l != nil && l.refs == 0 && !now.Before(l.until) {
			delete(b.leases[prefix], d.id)
		}
	}
	if h != nil && h.Len() == 0 {
		delete(b.leaseExpiry, prefix)
	}
	if len(b.leases[prefix]) == 0 {
		delete(b.leases, prefix)
	}
}
