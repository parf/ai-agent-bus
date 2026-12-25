// The locks API: named locks on a record, one holder at a time, a TTL on every
// one, memory only. The record is the namespace, and its Owner and Maintainers
// are who may use its locks — management and liveness come from the registry,
// the table from the locks package, and this file is the wiring between them
// (docs/01-identity-and-authority.md#shared-locks).
package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/locks"
	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

const maxLockWait = 60 * time.Second

// held is the codes-table sentinel for any HeldBy: a lock somebody else holds
// is the one refusal that is neither authority nor shape, and the dashboard
// counts it apart (docs/05-discovery.md#refusals).
var held = &locks.HeldBy{}

// selfTake is the codes-table sentinel for a holder re-taking their own lock.
var selfTake = &locks.SelfTake{}

func (s *Server) lockArgs(w http.ResponseWriter, r *http.Request) (record, name string, ttl time.Duration, ok bool) {
	var in struct {
		Record string `json:"record"`
		Name   string `json:"name"`
		TTL    string `json:"ttl"`
	}
	if !s.read(w, r, &in) {
		return "", "", 0, false
	}
	// A lock name follows a key-value name's rule: it is held in memory for
	// as long as its ttl (issues/done/2026-10/2026-10-17.md#E9).
	if in.Name == "" || len(in.Name) > core.KVMaxName || !utf8.ValidString(in.Name) {
		s.reply(w, nil, fmt.Errorf("%w: a lock name is 1 to %d bytes of UTF-8", core.ErrBadName, core.KVMaxName))
		return "", "", 0, false
	}
	d, err := time.ParseDuration(in.TTL)
	if err != nil || d <= 0 || d > 24*time.Hour {
		s.reply(w, nil, fmt.Errorf("%w, at most 24h", core.ErrTTL))
		return "", "", 0, false
	}
	return in.Record, in.Name, d, true
}

// gateLock answers the two registry questions every lock call asks: is the
// record there and active, and does the caller manage it. Refusals are the
// registry's own words: unknown and inactive read the same, as they do
// everywhere.
//
// It answers the record as the lock table keys it, for the call to use from
// then on: one record is one namespace however it was spelled.
func (s *Server) gateLock(w http.ResponseWriter, caller protocol.Name, record string) (string, bool) {
	record = s.bus.LockRecordOf(record)
	live, may := s.bus.LockAccess(caller.String(), record)
	if !live {
		s.reply(w, nil, core.ErrUnknown)
		return record, false
	}
	if !may {
		s.reply(w, nil, core.ErrNotOwner)
		return record, false
	}
	return record, true
}

func (s *Server) lockTake(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	record, name, ttl, ok := s.lockArgs(w, r)
	if !ok {
		return
	}
	var wait time.Duration
	if v := r.URL.Query().Get("wait"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 || d > maxLockWait {
			s.reply(w, nil, fmt.Errorf("%w, at most %ds", core.ErrWait, int(maxLockWait.Seconds())))
			return
		}
		wait = d
	}
	if r.URL.Path == "/try-lock" {
		wait = 0
	}
	record, ok = s.gateLock(w, caller, record)
	if !ok {
		return
	}
	granted, who, err := s.locks.Acquire(r.Context(), record, name, caller.String(), ttl, wait)
	if err != nil {
		if errors.Is(err, locks.ErrRecordGone) {
			err = core.ErrUnknown
		}
		s.reply(w, nil, err)
		return
	}
	if !granted {
		if who == caller.String() {
			s.reply(w, lockAnswer{Record: record, Name: name, Holder: who}, selfTake)
			return
		}
		s.reply(w, lockAnswer{Record: record, Name: name, Holder: who}, &locks.HeldBy{Holder: who})
		return
	}
	if err := s.mountedTake(r.Context(), record, name, caller.String(), ttl); err != nil {
		s.reply(w, nil, err)
		return
	}
	s.reply(w, lockAnswer{Record: record, Name: name, Holder: caller.String()}, nil)
}

// A mounted record's locks are checked here and done there: the local table
// keeps its holders distinct, and while any of them holds a lock the
// mount's user holds the remote's (core's MountedLock,
// Plans/R1.0-Release/federation.md#one-way-first).

// mountedTake takes a mounted record's remote lock for the local hold just
// granted to holder, and gives the local hold back in the same operation
// when that fails or its outcome is unknown, so no local holder is ever left
// without the remote's lease. Any other record has nothing to take.
func (s *Server) mountedTake(ctx context.Context, record, name, holder string, ttl time.Duration) error {
	if !core.Mounted(record) {
		return nil
	}
	err := func() error {
		l, ok := s.locks.Held(record, name)
		if !ok || l.Holder != holder {
			return fmt.Errorf("%w: the local hold ended before the mount's turn; %w", core.ErrUpstream, ports.ErrNotSent)
		}
		ctx, cancel := context.WithDeadline(ctx, l.Expires)
		defer cancel()
		return s.bus.MountedLock(ctx, record, name, func(turn *core.LockTurn) error {
			if now, ok := s.locks.Held(record, name); !ok || now != l {
				return fmt.Errorf("%w: the local hold ended before the mount's turn; %w", core.ErrUpstream, ports.ErrNotSent)
			}
			return turn.Take(ctx, ttl, l.Expires)
		})
	}()
	if err != nil {
		_ = s.locks.Release(record, name, holder, false)
	}
	return err
}

// mountedExtend extends a mounted record's lock for its local holder: the
// remote lease first, then the local hold to no later than the remote's.
// When the remote no longer holds it for the mount, the local hold ends
// too; when nothing was sent, or the outcome is unknown, the local hold
// stays as it was, within the lease it had.
func (s *Server) mountedExtend(ctx context.Context, record, name, holder string, ttl time.Duration) error {
	l, ok := s.locks.Held(record, name)
	switch {
	case !ok:
		return locks.ErrNotHeld
	case l.Holder != holder:
		return &locks.HeldBy{Holder: l.Holder}
	}
	ctx, cancel := context.WithDeadline(ctx, l.Expires)
	defer cancel()
	return s.bus.MountedLock(ctx, record, name, func(turn *core.LockTurn) error {
		l, ok := s.locks.Held(record, name)
		if !ok || l.Holder != holder {
			return locks.ErrNotHeld
		}
		sent, err := turn.Extend(ctx, ttl, l.Expires)
		switch {
		case err == nil:
			if left := time.Until(sent.Add(ttl)); left > 0 {
				return s.locks.Extend(record, name, holder, left)
			}
			_ = s.locks.Release(record, name, holder, false)
			return fmt.Errorf("%w: its ttl ran out on the way to the remote; %w", core.ErrUpstream, ports.ErrOutcomeUnknown)
		case errors.Is(err, ports.ErrRefused):
			_ = s.locks.Release(record, name, holder, false)
		}
		return err
	})
}

// mountedGiveBack gives a mounted record's remote lock back after a local
// release, unless a local holder was handed it meanwhile.
func (s *Server) mountedGiveBack(ctx context.Context, record, name string) {
	if !core.Mounted(record) {
		return
	}
	s.bus.GiveBack(ctx, record, name, func() bool {
		_, held := s.locks.Held(record, name)
		return held
	})
}

func (s *Server) lockRelease(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	var in struct {
		Record string `json:"record"`
		Name   string `json:"name"`
	}
	if !s.read(w, r, &in) {
		return
	}
	record, name := in.Record, in.Name
	record, ok := s.gateLock(w, caller, record)
	if !ok {
		return
	}
	err := s.locks.Release(record, name, caller.String(), false)
	if err == nil {
		s.mountedGiveBack(r.Context(), record, name)
	}
	var by *locks.HeldBy
	if errors.As(err, &by) {
		s.reply(w, lockAnswer{Record: record, Name: name, Holder: by.Holder}, err)
		return
	}
	s.reply(w, lockAnswer{Record: record, Name: name}, err)
}

func (s *Server) lockExtend(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	record, name, ttl, ok := s.lockArgs(w, r)
	if !ok {
		return
	}
	record, ok = s.gateLock(w, caller, record)
	if !ok {
		return
	}
	var err error
	if core.Mounted(record) {
		err = s.mountedExtend(r.Context(), record, name, caller.String(), ttl)
	} else {
		err = s.locks.Extend(record, name, caller.String(), ttl)
	}
	var by *locks.HeldBy
	if errors.As(err, &by) {
		s.reply(w, lockAnswer{Record: record, Name: name, Holder: by.Holder}, err)
		return
	}
	s.reply(w, lockAnswer{Record: record, Name: name, Holder: caller.String()}, err)
}

func (s *Server) lockHolders(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	record := r.URL.Query().Get("record")
	if record == "" {
		s.reply(w, s.everyLock(caller), nil)
		return
	}
	record, ok := s.gateLock(w, caller, record)
	if !ok {
		return
	}
	s.reply(w, lockHolders{Record: record, Locks: s.locks.Holders(record)}, nil)
}

type lockAnswer struct {
	Record string `json:"record"`
	Name   string `json:"name,omitempty"`
	Holder string `json:"holder,omitempty"`
}

type lockHolders struct {
	Record string                `json:"record"`
	Locks  map[string]locks.Lock `json:"locks"`
}

// lockReleaseForce is --force as its own operation: any member may release a
// lock somebody else holds, and the audit says who displaced whom. The plain
// release stays unaudited, as any ordinary act of one's own does.
func (s *Server) lockReleaseForce(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	var in struct {
		Record string `json:"record"`
		Name   string `json:"name"`
	}
	if !s.read(w, r, &in) {
		return
	}
	record, ok := s.gateLock(w, caller, in.Record)
	if !ok {
		return
	}
	in.Record = record
	err := s.locks.Release(in.Record, in.Name, caller.String(), true)
	var displaced *locks.Displaced
	if err == nil || errors.As(err, &displaced) {
		s.mountedGiveBack(r.Context(), in.Record, in.Name)
	}
	if errors.As(err, &displaced) {
		s.reply(w, lockAnswer{Record: in.Record, Name: in.Name, Holder: displaced.Previous}, nil)
		return
	}
	s.reply(w, lockAnswer{Record: in.Record, Name: in.Name}, err)
}

// heldLock is one row of the listing of every lock the caller may use.
type heldLock struct {
	Record  string    `json:"record"`
	Kind    string    `json:"kind"`
	Name    string    `json:"name"`
	Holder  string    `json:"holder"`
	Expires time.Time `json:"expires"`
}

// everyLock is /holders with no record: every lock on the records the caller
// may use, sorted by record and name (docs/01-identity-and-authority.md#shared-locks).
func (s *Server) everyLock(caller protocol.Name) []heldLock {
	out := []heldLock{}
	for record, names := range s.locks.All() {
		kind, may := s.bus.LockKind(caller.String(), record)
		if !may {
			continue
		}
		for name, l := range names {
			out = append(out, heldLock{Record: record, Kind: kind, Name: name, Holder: l.Holder, Expires: l.Expires})
		}
	}
	slices.SortFunc(out, func(a, b heldLock) int { return cmp.Or(cmp.Compare(a.Record, b.Record), cmp.Compare(a.Name, b.Name)) })
	return out
}
