package core

import (
	"fmt"
	"strings"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// ACL decisions live in one place because every verb goes through them and a
// second copy is how one path stays open.
// See docs/02-access.md#acl.

// may answers whether caller may see and use r. Caller holds the lock.
//
// A record is always its owner's and its own — an agent that could not read
// the inbox it registered would be unable to start. An empty ACL grants nobody
// else access. With an explicit ACL, matching entries may grant access to
// other principals.
func (b *Bus) may(caller string, r protocol.Record) bool {
	if b.resourceManages(caller, r) {
		return true
	}
	// No grants means management access only, including on restored records.
	if len(r.Allow) == 0 {
		return false
	}
	alias := b.alias(caller)
	for _, s := range useActors(r) {
		if s == "*" || s == caller || alias != "" && s == alias || b.runtimeTerm(caller, s, r) || b.member(caller, s) {
			return true
		}
	}
	return false
}

// useActors is the actors an ACL grants use to, for may and admits alike.
// A Group's (secrets) entry reads its private values and grants no use: on a
// Group only its plain terms, its membership, count (docs/02-access.md#acl).
func useActors(r protocol.Record) []string {
	if r.Kind == protocol.KindGroup && r.ParsedAllow != nil {
		return plainTerms(r.Allow)
	}
	return r.ACLActors()
}

// plainTerms is a list without its role-carrying terms.
func plainTerms(list []string) []string {
	out := make([]string, 0, len(list))
	for _, term := range list {
		if !strings.Contains(term, "(") {
			out = append(out, term)
		}
	}
	return out
}

type agentInboxAccessError struct{}

func (agentInboxAccessError) Error() string {
	return "only the Agent, its Owner or its Maintainers may consume its inbox"
}

func (agentInboxAccessError) Unwrap() error { return ErrNotAllow }

// authorizeConsume checks access to an inbox. Caller holds the lock.
// ConsumeAddressed guards the daemon-owned inbox before looking it up.
func (b *Bus) authorizeConsume(caller string, r protocol.Record) error {
	if r.Kind == protocol.KindAgent && r.Name != DaemonAgent {
		if !b.resourceManages(caller, r) {
			return agentInboxAccessError{}
		}
	} else if !b.may(caller, r) {
		return ErrNotAllow
	}
	return nil
}

// sameResourceOwner resolves @owner in the target record's context. Only an
// agent joins its owner's cohort: a queue, a pubsub channel and a user are
// destinations or people rather than callers acting for an owner, and a
// service is external and calls nothing here. Ownership is deliberately one
// step, so an agent owned by another agent does not join through a chain.
// See docs/02-access.md#acl.
func (b *Bus) sameResourceOwner(caller, owner string) bool {
	if caller == owner {
		return true
	}
	r, ok := b.records[caller]
	return ok && r.Owner == owner && r.Kind == protocol.KindAgent
}

// mayDeliverToUser is the User delivery rule: a User's inbox takes a message
// from the User itself, and from an Agent whose own ACL admits that User. It
// takes none from another User and none from anything else.
// See docs/constitution.md#-channels. Caller holds b.mu.
func (b *Bus) mayDeliverToUser(from string, user protocol.Record) error {
	if from == user.Name {
		return nil
	}
	sender, known := b.records[from]
	if !known || sender.Kind != protocol.KindAgent {
		return fmt.Errorf("%s may not send to %s: a user takes messages only from agents it may reach: %w", from, user.Name, ErrNotAllow)
	}
	if !b.may(user.Name, sender) {
		return fmt.Errorf("%s may not send to %s: %s's ACL does not admit %s: %w", from, user.Name, from, user.Name, ErrNotAllow)
	}
	return nil
}
