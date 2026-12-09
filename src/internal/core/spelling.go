package core

import (
	"fmt"
	"strings"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A name in the node's own realm and the same name without a realm are one
// record: whichever spelling the record was registered under, the other finds
// it (Plans/issues/2026-12/2026-12-06.md J212). An exact match always wins, so
// two records that already hold both spellings each keep their own; a
// foreign realm, a mounted name and a node with no realm are never paired,
// nor is a realm a directory backs, whose names are enrolled, not registered,
// nor a name whose instance itself ends in "@something": bare, it would name
// a record in that other realm.
// Users are never paired either: `alice` and `alice@team` stay two people.

// otherSpelling is name's other spelling on this node, or "" when it has
// none. Caller holds b.mu.
func (b *Bus) otherSpelling(name string) string {
	if strings.HasPrefix(name, "@") {
		return ""
	}
	n, err := protocol.ParseName(name)
	if err != nil || n.Mount != "" {
		return ""
	}
	own := busRealm(b.records[DaemonAgent].Config)
	if own == "" {
		return ""
	}
	if _, backed := b.dirs[own]; backed {
		return ""
	}
	switch n.Realm {
	case own:
		// An instance ending in "@something" would read, once bare, as a name
		// in that realm: such a name has no other spelling.
		full := n.String()
		if bare := protocol.WithoutRealm(full, own); bare != full {
			return bare
		}
		return ""
	case "":
		n.Realm = own
	default:
		return ""
	}
	return n.String()
}

// pairedWith is the record holding name's other spelling, or "" when none
// does, name is a User's, or that record is one. Caller holds b.mu.
func (b *Bus) pairedWith(name string) string {
	if _, user := b.users[name]; user {
		return ""
	}
	alt := b.otherSpelling(name)
	if alt == "" {
		return ""
	}
	if r, ok := b.records[alt]; !ok || r.Kind == protocol.KindUser {
		return ""
	}
	return alt
}

// resolve is the record key name finds: name itself when a record holds it,
// else the record holding its other spelling, else name. Caller holds b.mu.
func (b *Bus) resolve(name string) string {
	if _, ok := b.records[name]; ok {
		return name
	}
	if alt := b.pairedWith(name); alt != "" {
		return alt
	}
	return name
}

// alias is caller's other spelling for matching ACL entries: "" when caller
// is a User, has none, or a record holds that spelling for itself. Asked once
// per check, not once per entry. Caller holds b.mu.
func (b *Bus) alias(caller string) string {
	if _, user := b.users[caller]; user {
		return ""
	}
	alt := b.otherSpelling(caller)
	if _, own := b.records[alt]; own {
		return ""
	}
	return alt
}

// secondSpelling refuses registering name when a record already holds its
// other spelling: that is the same record, never a second one. Caller holds
// b.mu.
func (b *Bus) secondSpelling(name string) error {
	if _, ok := b.records[name]; ok {
		return nil
	}
	if alt := b.pairedWith(name); alt != "" {
		return fmt.Errorf("%w: %s is already registered as %s, its other spelling on this node", ErrExists, name, alt)
	}
	return nil
}

// LockRecordOf is LockRecord for a record this node holds: the spelling the
// record is registered under, so one record is one lock namespace however it
// is named. Caller holds nothing.
func (b *Bus) LockRecordOf(record string) string {
	record = LockRecord(record)
	b.mu.Lock()
	defer b.unlock()
	return b.resolve(record)
}
