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
// nor is a realm a directory backs, whose names are enrolled, not registered.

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
		n.Realm = ""
	case "":
		n.Realm = own
	default:
		return ""
	}
	return n.String()
}

// resolve is the record key name finds: name itself when a record holds it,
// else its other spelling when a record holds that, else name. Caller holds
// b.mu.
func (b *Bus) resolve(name string) string {
	if _, ok := b.records[name]; ok {
		return name
	}
	if alt := b.otherSpelling(name); alt != "" {
		if _, ok := b.records[alt]; ok {
			return alt
		}
	}
	return name
}

// spells says whether an ACL entry names caller: by caller's own spelling, or
// by its other one when no record holds that spelling for itself. Caller holds
// b.mu.
func (b *Bus) spells(entry, caller string) bool {
	if entry == caller {
		return true
	}
	if _, own := b.records[entry]; own {
		return false
	}
	return entry == b.otherSpelling(caller)
}

// secondSpelling refuses registering name when a record already holds its
// other spelling: that is the same record, never a second one. Caller holds
// b.mu.
func (b *Bus) secondSpelling(name string) error {
	if _, ok := b.records[name]; ok {
		return nil
	}
	if alt := b.otherSpelling(name); alt != "" {
		if _, ok := b.records[alt]; ok {
			return fmt.Errorf("%w: %s is already registered as %s, its other spelling on this node", ErrExists, name, alt)
		}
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
