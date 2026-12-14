package core

import (
	"fmt"
	"strings"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// Every User is active or inactive, and every record active, down or retired.
// A record that is not live grants nothing, receives nothing new and keeps
// its name reserved. One declared down or retired is listed with its state
// and refuses a send in its own words, 409 or 410; one live but for its
// suspended User is no such entity, and comes back with its User. The way
// back from a declared state is a status edit by whoever manages the record,
// never re-creation. See docs/constitution.md#common-record-fields and
// Plans/R1.2/records.md#down-and-retired.

// userActive is a User's own status. A name that is no User is not active.
// Caller holds b.mu.
func (b *Bus) userActive(name string) bool {
	// Field reads rather than a copy: this runs several times on every call,
	// and a User is a large value.
	if _, ok := b.users[name]; !ok {
		return false
	}
	return b.users[name].Status != protocol.StatusInactive
}

// live says whether a record is an entity: its own status active and its
// Owner an active User. A User's own record lives exactly as its User does.
// Caller holds b.mu.
func (b *Bus) live(r protocol.Record) bool {
	return ownActive(r) && b.userActive(r.Owner)
}

// ownActive says the record itself is declared nothing: neither down nor
// retired. An empty status is a record written before it had one.
func ownActive(r protocol.Record) bool {
	return r.Status == "" || r.Status == protocol.StatusActive
}

// declared is the record under name when it holds a declared state, down or
// retired, and its User is active: a record that answers for itself rather
// than as no such name. Caller holds b.mu.
func (b *Bus) declared(name string) (protocol.Record, bool) {
	r, ok := b.records[b.resolve(name)]
	if !ok || ownActive(r) || !b.userActive(r.Owner) {
		return protocol.Record{}, false
	}
	return r, true
}

// served is the record under name for everything but a new send or call:
// live, or declared down or retired, which serves an authorized caller
// exactly as an active record does — its configuration, secret, stores,
// locks, schedules and backlog — and refuses only what is new
// (Plans/R1.2/records.md#down-and-retired). Caller holds b.mu.
func (b *Bus) served(name string) (protocol.Record, bool) {
	if r, ok := b.entity(name); ok {
		return r, true
	}
	return b.declared(name)
}

// stateErr is a declared record's refusal: down and retired are each their
// own answer (Plans/R1.2/records.md#down-and-retired).
func stateErr(r protocol.Record) error {
	if r.Status == protocol.StatusRetired {
		return fmt.Errorf("%s: %w", r.Name, ErrRetired)
	}
	return fmt.Errorf("%s: %w", r.Name, ErrDown)
}

// mayTarget is the ACL half of a send: asked before a declared state is told,
// so a caller who may not send never learns it. Caller holds b.mu.
func (b *Bus) mayTarget(from string, r protocol.Record) error {
	if !b.may(from, r) {
		return fmt.Errorf("%s may not send to %s: %w", from, r.Name, ErrNotAllow)
	}
	return nil
}

// entity is the record under name when it is live. Every path that serves a
// name asks this rather than the map, so an inactive record and an absent one
// are the same answer. Caller holds b.mu.
func (b *Bus) entity(name string) (protocol.Record, bool) {
	r, ok := b.records[b.resolve(name)]
	if !ok || !b.live(r) {
		return protocol.Record{}, false
	}
	return r, true
}

// callerActive says why a known principal may not act, or nil: a User must be
// active, and an Agent live — its own status and its Owner's. The answer is
// `403 suspended`, never unknown: the caller is somebody, and is told it is
// the one refused. Caller holds b.mu.
func (b *Bus) callerActive(name string) error {
	if _, user := b.users[name]; user {
		if !b.userActive(name) {
			return fmt.Errorf("%w: %s is inactive", ErrInactive, name)
		}
		return nil
	}
	if _, ok := b.records[name]; !ok {
		return nil
	}
	if r := b.records[name]; !ownActive(r) {
		return fmt.Errorf("%w: %s is %s", ErrInactive, name, r.Status)
	}
	if owner := b.records[name].Owner; !b.userActive(owner) {
		return fmt.Errorf("%w: %s is owned by %s, who is inactive", ErrInactive, name, owner)
	}
	return nil
}

// validStatus checks a record's status write: empty keeps what there is.
func validStatus(s string) error {
	if s != "" && s != protocol.StatusActive && s != protocol.StatusDown && s != protocol.StatusRetired {
		return fmt.Errorf("%w: a record's status is active, down or retired, not %q", ErrBadName, s)
	}
	return nil
}

// groupMembers is a live Group's membership, its allow list; an absent or
// inactive Group has none and grants nothing (docs/constitution.md#-group).
// A secrets entry reads the Group's private values and is no member.
// Caller holds b.mu.
func (b *Bus) groupMembers(name string) ([]string, bool) {
	r, ok := b.records[name]
	if !ok || r.Kind != protocol.KindGroup || !b.live(r) {
		return nil, false
	}
	if r.ParsedAllow == nil {
		return r.Allow, true
	}
	members := make([]string, 0, len(r.Allow))
	for _, term := range r.Allow {
		if !strings.Contains(term, "(") {
			members = append(members, term)
		}
	}
	return members, true
}
