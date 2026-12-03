package core

import (
	"fmt"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A mount record is the service mount/<prefix>: an upstream mount's address,
// and in its private values the remote's pin, the aliases and the remote
// user's token (Plans/R1.0-Release/federation.md#the-mount-record). Whoever
// writes one picks an address the daemon connects to and a prefix everyone on
// this bus sees, so only the current daemon Owner creates or changes one
// (RD204). The office decides, not the record: its Owner and its Maintainers
// do not, so a daemon-Owner transfer takes every mount with it.
const mountTemplate = "mount"

// isMount says whether a name is a mount record's: mount/<prefix>, with or
// without a realm. An Agent's #mount/… is an ordinary agent.
func isMount(name string) bool {
	n, err := protocol.ParseName(name)
	return err == nil && !n.Agent && n.Template == mountTemplate
}

// mountGate refuses every write to a mount record by anyone but the current
// daemon Owner: a User, a Maintainer of the mount, the record's own Owner
// once the office has moved, and an Agent, whoever it acts for. It is nil
// for every other record. Caller holds b.mu.
func (b *Bus) mountGate(caller string, r protocol.Record) error {
	if !isMount(r.Name) || caller == b.admin {
		return nil
	}
	return fmt.Errorf("%w: %s is a mount, and only the daemon Owner changes one", ErrNotOwner, r.Name)
}
