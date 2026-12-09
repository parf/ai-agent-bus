package core

import (
	"fmt"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// Unregister removes an idle address and everything that kept it reachable.
// A removed name is not reserved and not reclaimable: the address is gone and
// so is the credential the face drops with it. Protecting a removed name is
// [R1.3 work](../../Plans/R1.3/README.md#removed-names), deliberately not
// MVP's. See docs/01-identity-and-authority.md#unregistering.
func (b *Bus) Unregister(name, caller string) error {
	n, err := canon(name)
	if err != nil {
		return err
	}
	who, err := canon(caller)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.unlock()
	n = b.resolve(n)
	r, known := b.entity(n)
	if !known {
		// Unregistering still frees a name declared down or retired: it is
		// the way out that keeps nothing (Plans/R1.2/records.md#retired-is-not-the-reservation-that-was-removed).
		r, known = b.declared(n)
	}
	if !known {
		return fmt.Errorf("%w: %s", ErrUnknown, n)
	}
	if !b.manages(who, r) {
		if err := b.mountGate(who, r); err != nil {
			return err
		}
		return fmt.Errorf("%w: %s", ErrNotOwner, n)
	}
	// A Group is retired by emptying it, never removed: its name is what
	// every list naming it resolves (docs/01-identity-and-authority.md#groups).
	if r.Kind == protocol.KindGroup {
		return fmt.Errorf("%w: %s is a group; retire it by emptying it", ErrNoRemoval, n)
	}
	// A User's own record goes with the User, and a User is never removed
	// (docs/constitution.md#-user).
	if r.Kind == protocol.KindUser {
		return fmt.Errorf("%w: %s is a user's own record, and a user is never removed", ErrBusy, n)
	}
	// Only a User owns records, and a User's own record is never removed, so
	// nothing is ever owned by the name going here.
	if in := b.inboxes[n]; in != nil {
		b.prune(in, time.Now())
		if len(in.queue) != 0 || len(in.waiters) != 0 {
			return fmt.Errorf("%w: %s has %d queued messages and %d waiting readers; drain its queue and stop its readers first", ErrBusy, n, len(in.queue), len(in.waiters))
		}
	}
	b.dropAuth(n)
	b.forgetName(n)
	if err := b.commit(); err != nil {
		return err
	}
	// The record's bigfiles go with it; its ID is never reused, so nothing
	// else could reach them, but their bytes are private mail.
	b.dropBig(r.ID)
	return nil
}

// dropAuth stages the end of everything that authenticates as n, for the
// commit that removes or retires it.
// Caller holds b.mu.
func (b *Bus) dropAuth(n string) {
	// The credential goes with the address, in the removal's own commit: a
	// record deleted and a credential kept is a name answering for nobody, and
	// the old bytes must not answer for whoever registers the name next.
	// See docs/02-access.md#token-lifetime.
	b.stageCredential(n, nil)
	// A local account mapped to the name goes with it, or whoever registered
	// the name next would inherit that account's socket.
	next, dropped := cloneAccounts(b.accounts), false
	for account, principal := range next {
		if principal == n {
			delete(next, account)
			dropped = true
		}
	}
	if dropped {
		b.setAccounts(next)
	}
}

// forgetName takes every trace of a name that is no longer a principal: the
// record, the inbox, and every reference to it — ACL, Maintainer, Group
// member and Deliver-To — in the same write. A freed name is registrable by
// anybody (docs/01-identity-and-authority.md#unregistering), so a reference left
// behind is not a dangling row: it is inherited by whoever takes the name
// next. Caller holds b.mu.
func (b *Bus) forgetName(name string) {
	b.dropRecord(name)
	b.dropInbox(name)
	b.dropReferences(name)
}

// dropReferences takes name out of every other record's allow, Maintainers
// and deliver_to, in the write in progress. Caller holds b.mu.
func (b *Bus) dropReferences(name string) {
	for other, r := range b.records {
		allow, maint, subs := dropACL(r.Allow, name), drop1(r.Maintainers, name), drop1(r.Subs, name)
		if len(allow) != len(r.Allow) || len(maint) != len(r.Maintainers) || len(subs) != len(r.Subs) {
			r.Allow, r.Maintainers, r.Subs = allow, maint, subs
			b.setRecord(other, r)
		}
	}
}

// record is used for ownership, never discovery or routing. Caller holds b.mu.
// A name with no record is owned by nobody: nothing survives unregistering to
// say who held it.
func (b *Bus) record(name string) (protocol.Record, bool) {
	r, ok := b.records[name]
	return r, ok
}
