package core

import (
	"fmt"
	"slices"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A management write is validated, committed to the store as one
// transaction, and only then answered. It is staged in the live maps under
// b.mu, which every reader also takes, so nobody sees it before the commit;
// if the commit fails, the staged entities are put back from the undo log and
// nothing was ever visible (docs/constitution.md#persistence-and-loading).
//
// Every write to a durable map goes through the helpers below, which is what
// lets a commit name exactly the entities it changed: an edit of one record
// writes one record, never the registry.

// staged is the undo log of the write in progress: each entity's value before
// its first change, or absent when it did not exist.
type staged struct {
	records    map[string]*protocol.Record
	users      map[string]*protocol.User
	inboxes    map[string]*inbox
	owner      *string
	accounts   map[string]string
	accountsOn bool
	// The ID high-water marks before the write, when it moved them.
	nextRecordID, nextUserID uint32
	idsOn                    bool
	// creds is the write's credential half: a new pair, or nil to remove.
	// Nothing in memory moves until the commit lands (credentials.go).
	creds map[string]*ports.CredentialPair
}

func (s *staged) empty() bool {
	return len(s.records) == 0 && len(s.users) == 0 &&
		len(s.inboxes) == 0 && s.owner == nil && !s.accountsOn && !s.idsOn && len(s.creds) == 0
}

func (b *Bus) stage() *staged {
	if b.staging == nil {
		b.staging = &staged{
			records: map[string]*protocol.Record{},
			users:   map[string]*protocol.User{},
			inboxes: map[string]*inbox{},
		}
	}
	return b.staging
}

// setRecord and the helpers beside it are the only writers of durable maps
// outside Restore. Caller holds b.mu.
func (b *Bus) setRecord(name string, r protocol.Record) {
	s := b.stage()
	old, had := b.records[name]
	if _, seen := s.records[name]; !seen {
		if had {
			s.records[name] = &old
		} else {
			s.records[name] = nil
		}
	}
	// An existing record keeps its identity and its birth; a new one is
	// given the next ID, which is never handed out again.
	if had {
		r.ID, r.Created = old.ID, old.Created
	} else {
		r.ID = b.takeID(&b.nextRecordID)
		r.Created = time.Now()
		// A record born under a name owns no credential yet. One may still be
		// stored there for an ignored record the name used to belong to; it
		// goes in this commit, or its old pair would block the new holder.
		b.stageCredential(name, nil)
		// Nor any standing: what other records grant the name was granted to
		// the ignored record that held it, and a reused name inherits nothing
		// (docs/constitution.md#persistence-and-loading). A name never held
		// keeps what names it in advance, as an unknown group reference does.
		if b.ignored[name] {
			b.dropReferences(name)
		}
	}
	if r.Created.IsZero() {
		r.Created = time.Now()
	}
	// The owner is stored by user_id too: names are reused, IDs never are.
	if u, ok := b.users[r.Owner]; ok {
		r.OwnerID = u.ID
	}
	if had && slices.Equal(r.Allow, old.Allow) {
		r.ParsedAllow = old.ParsedAllow
	} else {
		// All writers validate first; parsing cannot fail on the final record.
		var err error
		r.ParsedAllow, err = protocol.CompileACL(r.Allow)
		if err != nil {
			b.report(ports.Error, "record %s reached storage with an invalid ACL: %s", name, err)
		}
	}
	b.records[name] = r
	b.recordByID[r.ID] = name
}

// takeID hands out the next ID from a high-water mark and moves the mark,
// staging the old value so a failed write gives it back. The mark never
// wraps: past the last ID there are no more.
func (b *Bus) takeID(next *uint32) uint32 {
	s := b.stage()
	if !s.idsOn {
		s.nextRecordID, s.nextUserID, s.idsOn = b.nextRecordID, b.nextUserID, true
	}
	id := *next
	if id == 0 || id == ^uint32(0) {
		b.idsExhausted = true
		return 0
	}
	*next = id + 1
	return id
}

func (b *Bus) dropRecord(name string) {
	if _, had := b.records[name]; !had {
		return
	}
	s := b.stage()
	old := b.records[name]
	if _, seen := s.records[name]; !seen {
		s.records[name] = &old
	}
	delete(b.recordByID, old.ID)
	delete(b.records, name)
}

// dropInbox removes a name's queue with its durable state.
func (b *Bus) dropInbox(name string) {
	in, had := b.inboxes[name]
	if !had {
		return
	}
	s := b.stage()
	if _, seen := s.inboxes[name]; !seen {
		s.inboxes[name] = in
	}
	delete(b.inboxes, name)
}

func (b *Bus) setUser(name string, u protocol.User) {
	s := b.stage()
	old, had := b.users[name]
	if _, seen := s.users[name]; !seen {
		if had {
			s.users[name] = &old
		} else {
			s.users[name] = nil
		}
	}
	now := time.Now()
	if had {
		u.ID, u.Created = old.ID, old.Created
	} else {
		u.ID = b.takeID(&b.nextUserID)
		u.Created = now
	}
	u.Updated = now
	b.users[name] = u
	b.userByID[u.ID] = name
}

// setGroup writes a Group's membership, its allow list, creating the Group's
// record owned by owner when there is none: a Group is an ordinary record
// (docs/constitution.md#-group). Caller holds b.mu.
func (b *Bus) setGroup(name, owner string, members []string) {
	r, had := b.records[name]
	if !had {
		r = protocol.Record{Name: name, Kind: protocol.KindGroup, Owner: owner}
	}
	r.Allow = append([]string{}, members...)
	r.At = time.Now()
	b.setRecord(name, r)
}

func (b *Bus) setOwner(owner string) {
	s := b.stage()
	if s.owner == nil {
		old := b.admin
		s.owner = &old
	}
	b.admin = owner
}

func (b *Bus) setAccounts(accounts map[string]string) {
	s := b.stage()
	if !s.accountsOn {
		s.accounts, s.accountsOn = cloneAccounts(b.accounts), true
	}
	b.accounts = accounts
}

// commit writes the staged entities as one transaction. On failure they are
// put back, so the error is the whole outcome: nothing changed. Without a
// store (tests, embedding) the write simply stands. Caller holds b.mu.
func (b *Bus) commit() error { return b.commitTransfer(nil, nil, nil) }

func (b *Bus) commitTransfer(values map[string]ports.Credential, kv map[uint32][]ports.StoredKV, schedules map[uint32][]ports.Schedule) error {
	// A mount's records follow its change in the same write, or the write
	// does not happen.
	followed, err := b.followMounts()
	if err != nil {
		if s := b.staging; s != nil {
			b.staging = nil
			b.rollback(s)
		}
		return err
	}
	s := b.staging
	b.staging = nil
	if s == nil {
		return nil
	}
	if s.empty() {
		return nil
	}
	if b.idsExhausted {
		b.idsExhausted = false
		b.rollback(s)
		return ErrExhausted
	}
	c := b.change(s)
	c.ImportKV, c.ImportSchedules, c.ImportCredentials = kv, schedules, values
	var retired []uint32
	for name, old := range s.records {
		if current, exists := b.records[name]; old != nil && (!exists || current.ID != old.ID) {
			retired = append(retired, old.ID)
		}
	}
	write := func() error {
		apply := func() error {
			if b.store != nil {
				return b.store.Commit(c)
			}
			return nil
		}
		// Lock order: registry b.mu -> alert commit gate -> engine catalog.
		// The timer and Close never enter the registry; pull/clean/expiry
		// finish their authority callback before taking the commit gate.
		// Store adapters never call back into core while holding that gate.
		if b.events != nil {
			return b.events.CommitRetirement(retired, apply)
		}
		return apply()
	}
	if values != nil {
		importer, ok := b.creds.(ports.CredentialImport)
		if !ok {
			b.rollback(s)
			return fmt.Errorf("credential import is not supported")
		}
		err = importer.CommitImport(values, s.creds, write)
	} else {
		err = write()
	}
	if err != nil {
		b.rollback(s)
		// Import errors can originate from adapters; never echo private payloads.
		if values != nil {
			b.report(ports.Error, "record import did not commit; nothing changed")
			return fmt.Errorf("record import did not commit; nothing changed")
		}
		b.report(ports.Error, "a management write was not committed and nothing changed: %s", err)
		return fmt.Errorf("persist administrative state: %w", err)
	}

	for name, old := range s.records {
		if current, exists := b.records[name]; old != nil && (!exists || current.ID != old.ID) {
			b.forgetSubs(old.ID)
		}
	}
	for name, in := range s.inboxes {
		in.name = "" // only retire the old inbox once rollback is impossible
		if b.store != nil {
			delete(b.flushed, name)
			b.overtake(name)
		}
	}
	if values == nil {
		b.publishCredentials(s.creds)
	}
	for _, line := range followed {
		b.report(ports.Warning, "%s", line)
	}
	// A committed change to a mount, or to a User, who may own one, is what
	// the upstream holds from now, and only once it has committed.
	hold := len(s.users) > 0
	for name := range s.records {
		if isMount(name) {
			hold = true
			break
		}
	}
	if hold {
		b.holdMounts()
	}
	return nil
}

// change is what the staged entities are now.
func (b *Bus) change(s *staged) ports.Change {
	var c ports.Change
	if len(s.records) > 0 {
		c.Records = map[string]*protocol.Record{}
		for name := range s.records {
			if r, has := b.records[name]; has {
				r := r
				clearLiveRecord(&r)
				c.Records[name] = &r
			} else {
				c.Records[name] = nil
			}
		}
	}
	if len(s.users) > 0 {
		c.Users = map[string]*protocol.User{}
		for name := range s.users {
			if u, has := b.users[name]; has {
				u := u
				c.Users[name] = &u
			} else {
				c.Users[name] = nil
			}
		}
	}
	for name := range s.inboxes {
		if _, back := b.inboxes[name]; !back {
			c.DropQueues = append(c.DropQueues, name)
		}
	}
	// A record born in this write owns no stored queue. One may still be on
	// disk under its name, left by an ignored record the name used to belong
	// to, and the next start would hand that one's messages to the new owner.
	// Its own in-memory inbox, if it has one yet, is written by the next flush.
	for name, before := range s.records {
		_, now := b.records[name]
		if _, dropping := s.inboxes[name]; before == nil && now && !dropping {
			c.DropQueues = append(c.DropQueues, name)
		}
	}
	if len(s.creds) > 0 {
		c.Credentials = s.creds
	}
	if s.owner != nil {
		owner := b.admin
		c.Owner = &owner
	}
	if s.accountsOn {
		c.Accounts = cloneAccounts(b.accounts)
	}
	if s.idsOn {
		nextRecord, nextUser := b.nextRecordID, b.nextUserID
		c.NextRecordID, c.NextUserID = &nextRecord, &nextUser
	}
	return c
}

// rollback restores every staged entity to its value before the write.
func (b *Bus) rollback(s *staged) {
	for name, old := range s.records {
		if now, has := b.records[name]; has {
			delete(b.recordByID, now.ID)
		}
		if old == nil {
			delete(b.records, name)
		} else {
			b.records[name] = *old
			b.recordByID[old.ID] = name
		}
	}
	for name, old := range s.users {
		if now, has := b.users[name]; has {
			delete(b.userByID, now.ID)
		}
		if old == nil {
			delete(b.users, name)
		} else {
			b.users[name] = *old
			b.userByID[old.ID] = name
		}
	}
	if s.idsOn {
		b.nextRecordID, b.nextUserID = s.nextRecordID, s.nextUserID
	}
	for name, in := range s.inboxes {
		b.inboxes[name] = in
	}
	if s.owner != nil {
		b.admin = *s.owner
	}
	if s.accountsOn {
		b.accounts = s.accounts
	}
}

// discard drops a staged write that failed validation before it reached the
// store, putting everything back. Caller holds b.mu.
func (b *Bus) discard() {
	if s := b.staging; s != nil {
		b.staging = nil
		b.rollback(s)
	}
}

// Journal binds where the bus reports warnings, errors and alerts.
func (b *Bus) Journal(j ports.Journal) {
	b.mu.Lock()
	defer b.unlock()
	b.journal = j
}

// report writes one warning, error or alert. Caller may hold b.mu: the journal
// never calls back into the bus.
func (b *Bus) report(sev ports.Severity, format string, args ...any) {
	if b.journal != nil {
		b.journal.Report(sev, fmt.Sprintf(format, args...))
	}
}

// repeatEvery is how often one warning raised by traffic is written: a lasting
// state — a paused subscriber, a broken route — would otherwise write a line
// per message.
const repeatEvery = time.Minute

type repeat struct {
	at   time.Time
	held int
}

// warnRepeated writes a warning raised by traffic at most once a minute per
// format and string subjects (caller-controlled counts cannot create warning keys), saying how many were held back since. Called with b.mu held.
func (b *Bus) warnRepeated(format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	msg, now := text, b.clock()
	key := format
	for _, arg := range args {
		if name, ok := arg.(string); ok {
			key += "\x00" + name
		}
	}
	r := b.repeated[key]
	if r != nil && now.Sub(r.at) < repeatEvery {
		r.held++
		return
	}
	if r != nil && r.held > 0 {
		msg += fmt.Sprintf(" (and %d more like it since %s)", r.held, r.at.Format(time.RFC3339))
	}
	if b.repeated == nil {
		b.repeated = map[string]*repeat{}
	}
	if r == nil && len(b.repeated) >= 1024 {
		var oldest string
		for key, old := range b.repeated {
			if oldest == "" || old.at.Before(b.repeated[oldest].at) {
				oldest = key
			}
		}
		delete(b.repeated, oldest)
	}
	b.repeated[key] = &repeat{at: now}
	b.report(ports.Warning, "%s", msg)
}
