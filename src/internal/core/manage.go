package core

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// Manage changes only explicitly supplied properties, under the ownership lock.
// Unlike registration it cannot erase a concurrently changed configuration.
type Management struct {
	Name  string    `json:"name"`
	Descr *string   `json:"descr,omitempty"`
	Addr  *string   `json:"addr,omitempty"`
	Proto *string   `json:"protocol,omitempty"`
	Allow *[]string `json:"allow,omitempty"`
	// Subs is the 📣 Deliver-To list: who receives a copy, which the ACL
	// above no longer decides. See docs/04-messaging.md#deliver-to.
	Subs *[]string `json:"subs,omitempty"`
	// Add, AddToSet and Remove are deltas on the lists, applied to the record
	// as it is when the write holds the registry, so concurrent writers never
	// lose one another's terms (docs/constitution.md#persistence-and-loading).
	Add      *ListDelta `json:"add,omitempty"`
	AddToSet *ListDelta `json:"add_to_set,omitempty"`
	Remove   *ListDelta `json:"remove,omitempty"`
	// Status is active, down or retired; the one edit a record declared down
	// or retired takes (Plans/R1.2/records.md#down-and-retired).
	Status      *string                  `json:"status,omitempty"`
	Maintainers *protocol.MaintainerList `json:"maintainers,omitempty"`
	Owner       *string                  `json:"owner,omitempty"`
	TTL         *string                  `json:"ttl,omitempty"`
	Bound       *int                     `json:"bound,omitempty"`
	Full        *string                  `json:"overflow,omitempty"`
	// Roles replaces an Agent's list of the roles it understands.
	Roles *[]string `json:"roles,omitempty"`
	Tags  *[]string `json:"tags,omitempty"`
}

// SetDaemonOwner establishes an owner in an in-memory or embedded bus. The
// installed daemon uses EstablishDaemonOwner so a startup seed cannot replace
// durable transferred authority.
func (b *Bus) SetDaemonOwner(owner string) {
	b.mu.Lock()
	defer b.unlock()
	b.ownerRestored = false
	b.ownerRestoreErr = nil
	b.setDaemonOwner(owner)
	if err := b.commit(); err != nil {
		panic(err) // an embedded bus has no store; a failure here is a bug
	}
}

// setDaemonOwner updates the role nesting while caller holds b.mu.
func (b *Bus) setDaemonOwner(owner string) {
	if b.admin == "" {
		b.setAccounts(b.accounts)
	}
	b.setOwner(owner)
	b.administratorsAreUsers()
	if r, ok := b.records[DaemonAgent]; ok {
		b.setRecord(DaemonAgent, daemonAgentRecord(r, owner))
	}
	// The protected group is the daemon Owner's and follows daemon ownership
	// in this same write: it is never assigned on its own
	// (docs/constitution.md#-group).
	members := []string{owner}
	if r, ok := b.records[AdministratorsGroup]; ok {
		members = append([]string{}, r.Allow...)
		if !slices.Contains(members, owner) {
			members = append(members, owner)
			sort.Strings(members)
		}
	}
	b.setGroup(AdministratorsGroup, owner, members)
	if r := b.records[AdministratorsGroup]; r.Owner != owner {
		r.Owner = owner
		b.setRecord(AdministratorsGroup, r)
	}
}

// EstablishDaemonOwner applies setup's owner only to an empty store. A current snapshot is authoritative: damage is an error rather
// than an excuse to resurrect the setup seed after a transfer.
func (b *Bus) EstablishDaemonOwner(seed string) error {
	owner, err := canon(seed)
	if err != nil {
		return fmt.Errorf("daemon owner: %w", err)
	}
	if err := localName(owner); err != nil {
		return fmt.Errorf("daemon owner: %w", err)
	}
	b.mu.Lock()
	defer b.unlock()
	if b.ownerRestoreErr != nil {
		return b.ownerRestoreErr
	}
	if b.ownerRestored {
		return nil
	}
	if b.admin == "" {
		b.setDaemonOwner(owner)
	}
	return b.commit()
}

func (b *Bus) DaemonOwner() string {
	b.mu.Lock()
	defer b.unlock()
	return b.admin
}

// administratorsAreUsers keeps daemon roles nested: an owner is an Administrator
// and an Administrator is a user (docs/01-identity-and-authority.md#groups). Somebody
// given authority over users who was not one themselves would be a principal
// the user administration cannot see, and a credential the ownerless sweep
// would take (docs/02-access.md#ownerless-credentials). Caller holds b.mu.
//
// Being taken out of the group does not take the profile away again: a user is
// never deleted, only made inactive (docs/01-identity-and-authority.md#user-states).
func (b *Bus) administratorsAreUsers() {
	members := append([]string{}, b.records[AdministratorsGroup].Allow...)
	if b.admin != "" && !slices.Contains(members, b.admin) {
		members = append(members, b.admin)
	}
	for _, name := range members {
		// Administrative authority is direct-only. A damaged snapshot is
		// refused at startup; do not manufacture a user for its group name on
		// the way to that refusal.
		if groupName(name) {
			continue
		}
		if _, known := b.users[name]; !known {
			b.setUser(name, protocol.User{Name: name, Status: protocol.StatusActive})
		}
		// Every User has exactly one user record (docs/constitution.md#-user).
		if _, known := b.records[name]; !known {
			b.setRecord(name, protocol.Record{Name: name, Owner: name, Kind: protocol.KindUser, Tags: []string{"personal"}, Full: protocol.OverflowStrict, At: time.Now()})
			b.ensure(name)
		}
	}
}

func (b *Bus) resourceManages(caller string, r protocol.Record) bool {
	return r.Name != DaemonAgent && (caller == r.Owner || caller == r.Name || b.maintains(caller, r))
}

func (b *Bus) maintains(caller string, r protocol.Record) bool {
	for _, term := range r.Maintainers {
		if term == caller || b.member(caller, term) || b.runtimeTerm(caller, term, r) {
			return true
		}
	}
	return false
}

// runtimeTerm answers the two terms that name nobody stored: @owner, the
// record's Owner and the Agents that Owner directly owns, and @agent, an
// Agent record's own principal. Both resolve at each check.
// See docs/constitution.md#actors-and-ascii-textarea-syntax. Caller holds b.mu.
func (b *Bus) runtimeTerm(caller, term string, r protocol.Record) bool {
	switch term {
	case OwnerGroup:
		return b.sameResourceOwner(caller, r.Owner)
	case AgentTerm:
		return r.Kind == protocol.KindAgent && caller == r.Name
	}
	return false
}

// normalizeAllow validates an ACL as a whole before anything stores it: one
// bad term refuses the lot. Caller holds b.mu.
func (b *Bus) normalizeAllow(in []string, r protocol.Record) ([]string, error) {
	return b.normalizeAllowTerms(in, r, true)
}

// Stored terms retain their syntax and kind rules, but another principal's
// later edits cannot make them malformed. Stored groups must still exist, while
// only fresh writes require them to be active and resolve other references.
func (b *Bus) normalizeAllowTerms(in []string, r protocol.Record, checkReferences bool) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		a, roles, err := protocol.ParseACLTerm(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %s", ErrBadName, err)
		}
		if err := roleAllowed(a, roles, r.Kind); err != nil {
			return nil, err
		}
		// Every actor form, a group's included; a load keeps what is stored.
		if checkReferences {
			if err := notACaller(a); err != nil {
				return nil, err
			}
		}
		switch {
		case r.Kind == protocol.KindGroup && (a == "*" || reservedTerm(a)):
			// A Group's allow is its membership: actors, never the wildcard
			// or a runtime term, which name nobody in particular.
			return nil, fmt.Errorf("%w: %s cannot be a member of group %s", ErrBadName, a, r.Name)
		case a == "*" || a == OwnerGroup:
		case a == AgentTerm:
			if r.Kind != protocol.KindAgent {
				return nil, fmt.Errorf("%w: %s names an agent record's own principal, and %s is a %s", ErrBadName, AgentTerm, r.Name, r.Kind)
			}
		case strings.HasPrefix(a, "@"):
			a = strings.ToLower(a)
			if !groupName(a) {
				return nil, fmt.Errorf("%w: invalid ACL group %q", ErrBadName, raw)
			}
			if group, ok := b.records[a]; !ok || group.Kind != protocol.KindGroup {
				return nil, fmt.Errorf("%w: ACL group %s", ErrUnknown, a)
			}
			if checkReferences {
				if _, ok := b.groupMembers(a); !ok {
					return nil, fmt.Errorf("%w: ACL group %s", ErrUnknown, a)
				}
			}
		default:
			var err error
			if a, err = canon(a); err != nil {
				return nil, err
			}
			if checkReferences {
				if err := b.unmarkedAgent(a); err != nil {
					return nil, err
				}
				if r.Kind == protocol.KindGroup {
					if err := b.groupMember(a); err != nil {
						return nil, err
					}
				}
			}
		}
		if len(roles) > 0 {
			a += "(" + strings.Join(roles, ",") + ")"
		}
		if seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	return out, nil
}

// roleAllowed says whether an ACL term may carry its roles on a record of
// kind. A User takes none. A Group's ACL is its membership, so it takes only
// secrets, whose entry reads the Group's private values and is no membership.
// secrets is held by a named principal or a stored Group, never by the
// wildcard or a runtime term (docs/02-access.md#acl).
func roleAllowed(actor string, roles []string, kind string) error {
	if len(roles) == 0 {
		return nil
	}
	if kind == protocol.KindUser {
		return fmt.Errorf("%w: role assignments are not user grants", ErrKind)
	}
	if kind == protocol.KindGroup && (len(roles) != 1 || roles[0] != protocol.RoleSecrets) {
		return fmt.Errorf("%w: role assignments are not group members; a group's ACL takes only %s", ErrKind, protocol.RoleSecrets)
	}
	if slices.Contains(roles, protocol.RoleSecrets) && (actor == "*" || reservedTerm(strings.ToLower(actor))) {
		return fmt.Errorf("%w: %s is held by a named user or agent, or a stored @group, not %s", ErrBadName, protocol.RoleSecrets, actor)
	}
	return nil
}

// secretsWherePrivate refuses a new (secrets) entry on a kind that holds no
// Secret or Configuration, where it would read nothing. Asked at save only,
// against the entries already stored: a stored one is inert and a restore
// keeps it (docs/02-access.md#acl).
func secretsWherePrivate(allow, kept []string, kind string) error {
	if holdsPrivate(kind) {
		return nil
	}
	for _, term := range allow {
		if slices.Contains(kept, term) {
			continue
		}
		if _, roles, err := protocol.ParseACLTerm(term); err == nil && slices.Contains(roles, protocol.RoleSecrets) {
			return fmt.Errorf("%w: a %s holds no Secret or Configuration, so takes no %s entry", ErrKind, kind, protocol.RoleSecrets)
		}
	}
	return nil
}

// groupReaders is a Group ACL's readers, its (secrets) entries, sorted.
func groupReaders(allow []string, parsed *protocol.ParsedACL) []string {
	_, readers := protocol.SplitReaders(allow, parsed)
	sort.Strings(readers)
	return readers
}

// manages includes the daemon Owner's accepted node-wide management override.
// It is deliberately separate from resourceManages: root management does not
// turn an empty ACL into message access. A mount is managed by the daemon
// Owner alone (mountGate).
func (b *Bus) manages(caller string, r protocol.Record) bool {
	if isMount(r.Name) {
		return b.mountGate(caller, r) == nil
	}
	return r.Name != DaemonAgent && ((caller == b.admin) || b.resourceManages(caller, r))
}

// canSee gives management enough discovery to act without widening message
// access. Ordinary callers continue to see exactly what may() permits.
func (b *Bus) canSee(caller string, r protocol.Record) bool {
	return b.manages(caller, r) || b.may(caller, r)
}

// Personal is a grouping tag, not an access mode. Its assignment limits are
// checked when the final record is written: later removal of a named record
// makes that ACL entry inert rather than retroactively changing the tag.
// Caller holds b.mu.
func (b *Bus) validatePersonal(r protocol.Record) error {
	if !r.IsPersonal() {
		return nil
	}
	// A user's own record is always Personal, and who reaches it follows the
	// user delivery rule rather than its lists (docs/constitution.md#-channels).
	if r.Kind == protocol.KindUser {
		return nil
	}
	// Personal is an audience: the Owner and the Agents that Owner owns. Its
	// lists may name that cohort, directly or by @owner and @agent, and
	// nothing wider; every save is checked against the whole record. Allow may
	// also name the daemon's own #bus, which is nobody's agent and only sends
	// the copies a manager subscribed to; Maintainers may not (Q328).
	// See docs/03-records.md#personal-and-shared.
	cohort := func(term string) bool {
		switch {
		case term == r.Owner, term == OwnerGroup:
			return true
		case term == AgentTerm:
			return r.Kind == protocol.KindAgent
		}
		other, known := b.records[term]
		return known && other.Kind == protocol.KindAgent && other.Owner == r.Owner
	}
	for _, raw := range r.Allow {
		term, _, err := protocol.ParseACLTerm(raw)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrBadName, err)
		}
		if !cohort(term) && term != DaemonAgent {
			return fmt.Errorf("%w: %s reaches outside the owner's own agents", ErrPersonal, term)
		}
	}
	for _, term := range r.Maintainers {
		if !cohort(term) {
			return fmt.Errorf("%w: %s reaches outside the owner's own agents", ErrPersonal, term)
		}
	}
	return nil
}
func (b *Bus) member(caller, group string) bool {
	return b.memberThrough(caller, group, map[string]bool{})
}

// memberThrough resolves ordinary group membership as finite graph
// reachability. Cycles and unknown groups are inert unless another edge reaches
// the caller. The protected Administrator group is always a direct membership
// boundary, including when an ordinary group names it for an access grant.
func (b *Bus) memberThrough(caller, group string, seen map[string]bool) bool {
	todo := []string{group}
	for len(todo) > 0 {
		group := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if !groupName(group) || seen[group] {
			continue
		}
		seen[group] = true
		members, _ := b.groupMembers(group)
		for _, member := range members {
			if member == caller {
				return true
			}
			if group != AdministratorsGroup && groupName(member) {
				todo = append(todo, member)
			}
		}
	}
	return false
}

// groupName says whether n is a Group's name: "@" and then a name by the
// ordinary rules, realm included (docs/constitution.md#common-record-fields),
// lowercase as written and within the one bound on every name.
func groupName(n string) bool {
	if len(n) < 2 || len(n) > protocol.MaxName || n[0] != '@' {
		return false
	}
	// A prefixed group is its owner's: everything before the first "/" is a
	// User's whole name, realm and all, and the rest is the group's own name
	// with a realm of its choosing — "@alice@srv1/friends@batch1"
	// (docs/constitution.md#-group). A mounted group's one mount prefix
	// comes first, on its owner: @g:alice@a/ops@a, never on the rest.
	if owner, rest, cut := strings.Cut(n[1:], "/"); cut {
		return plainName(owner) && plainName(rest) && !strings.Contains(rest, ":")
	}
	return plainName(n[1:])
}

// plainName is a canonical name with neither an agent's "#" nor a "/".
func plainName(s string) bool {
	parsed, err := protocol.ParseName(s)
	return err == nil && !parsed.Agent && parsed.Template == "" && parsed.String() == s
}

// groupOwner is the User a prefixed group's name is reserved for, and false
// for a group in the shared namespace.
func groupOwner(n string) (string, bool) {
	if !strings.HasPrefix(n, "@") {
		return "", false
	}
	owner, _, cut := strings.Cut(n[1:], "/")
	return owner, cut
}

// normalizeMaintainers validates the whole replacement before Manage stores
// any of it. Named users and agents may be direct Maintainers; ordinary groups
// inherit their nested membership. Every other record, credential-only names,
// duplicates and wildcard authority are deliberately refused.
// Caller holds b.mu.
func (b *Bus) normalizeMaintainers(in protocol.MaintainerList, r protocol.Record) (protocol.MaintainerList, error) {
	out := make(protocol.MaintainerList, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		if err := notACaller(strings.TrimSpace(raw)); err != nil {
			return nil, err
		}
		var term string
		if strings.HasPrefix(strings.TrimSpace(raw), "@") {
			term = strings.ToLower(strings.TrimSpace(raw))
			switch {
			case term == OwnerGroup:
			case term == AgentTerm:
				if r.Kind != protocol.KindAgent {
					return nil, fmt.Errorf("%w: %s names an agent record's own principal, and %s is a %s", ErrBadName, AgentTerm, r.Name, r.Kind)
				}
			case !groupName(term):
				return nil, fmt.Errorf("%w: invalid maintainers group %q", ErrBadName, raw)
			default:
				if _, ok := b.groupMembers(term); !ok {
					return nil, fmt.Errorf("%w: maintainer %s", ErrUnknown, term)
				}
			}
		} else {
			var err error
			term, err = canon(raw)
			if err != nil {
				return nil, err
			}
			_, user := b.users[term]
			record, registered := b.records[term]
			if !user && !registered {
				if err := b.unmarkedAgent(term); err != nil {
					return nil, err
				}
				return nil, fmt.Errorf("%w: maintainer %s", ErrUnknown, term)
			}
			if !user && record.Kind != protocol.KindAgent {
				return nil, fmt.Errorf("%w: maintainer %s must be a user, agent or group", ErrBadName, term)
			}
		}
		if seen[term] {
			return nil, fmt.Errorf("%w: duplicate maintainer %s", ErrBadName, term)
		}
		seen[term] = true
		out = append(out, term)
	}
	return out, nil
}

// SetGroup writes a Group's whole membership. A Group is an ordinary record
// (docs/constitution.md#-group): whoever may own a record creates one, owned
// by their User, and its Owner, its Maintainers and the daemon's
// Administrators change its membership. The protected @administrators is the
// daemon Owner's alone, takes Users only, and always holds the Owner.
func (b *Bus) SetGroup(caller, name string, members []string) error {
	who, err := canon(caller)
	if err != nil {
		return err
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if reservedTerm(name) {
		return fmt.Errorf("%w: %s is a runtime ACL term and cannot be created", ErrBadName, name)
	}
	if !groupName(name) {
		return fmt.Errorf("%w: invalid group", ErrBadName)
	}
	normalized := []string{}
	for _, m := range members {
		m = strings.TrimSpace(m)
		// A reader is no member: this write keeps a Group's (secrets)
		// entries, and only an ACL edit by its managers changes them.
		if _, roles, err := protocol.ParseACLTerm(m); err == nil && len(roles) > 0 {
			return fmt.Errorf("%w: %s is a reader, not a member; a membership write keeps the group's readers, and an ACL edit (manage --add-to-set-allow, --remove-allow) changes them", ErrBadName, m)
		}
		if reservedTerm(strings.ToLower(m)) {
			return fmt.Errorf("%w: %s is direct ACL syntax and cannot be a group member", ErrBadName, m)
		}
		// Canonical as /manage stores them, and each once
		// (docs/constitution.md#actors-and-ascii-textarea-syntax).
		n := m
		if !groupName(m) {
			n, err = canon(m)
			if err != nil {
				return err
			}
		}
		normalized = append(normalized, n)
	}
	sort.Strings(normalized)
	normalized = slices.Compact(normalized)
	b.mu.Lock()
	defer b.unlock()
	if name != AdministratorsGroup {
		for _, m := range normalized {
			if err := b.groupMember(m); err != nil {
				return err
			}
		}
	}
	old, exists := b.records[name]
	owner := ""
	switch {
	case name == AdministratorsGroup:
		if who != b.admin {
			return ErrNotOwner
		}
		includesOwner := false
		for _, member := range normalized {
			// A User's name only: a group, an agent or any record that is not
			// a User's own would become a User under a name no User may have
			// (docs/constitution.md#-group).
			if _, user := b.users[member]; groupName(member) || protocol.IsAgentName(member) || !user {
				return fmt.Errorf("%w: %s accepts direct user identities only", ErrBadName, AdministratorsGroup)
			}
			if member == b.admin {
				includesOwner = true
			}
		}
		if !includesOwner {
			return fmt.Errorf("%w: owner must remain an administrator", ErrNotOwner)
		}
		owner = b.admin
	case !exists:
		if err := localName(name); err != nil {
			return err
		}
		if owner, err = b.ownerFor(who); err != nil {
			return err
		}
		if err := b.mayOwn(owner, name); err != nil {
			return err
		}
	case old.Kind != protocol.KindGroup:
		return fmt.Errorf("%w: %s is a %s, not a group", ErrKind, name, old.Kind)
	case !b.live(old):
		return fmt.Errorf("%w: %s", ErrUnknown, name)
	case !b.manages(who, old) && !b.isAdministrator(who):
		return ErrNotOwner
	default:
		owner = old.Owner
	}
	// The whole membership, never its (secrets) entries, which are no members
	// and only an ACL edit by a manager changes.
	if exists {
		normalized = append(normalized, groupReaders(old.Allow, old.ParsedAllow)...)
	}
	b.setGroup(name, owner, normalized)
	r := b.records[name]
	if err := validateKind(r); err != nil {
		return err
	}
	if err := b.validatePersonal(r); err != nil {
		return err
	}
	if name == AdministratorsGroup {
		b.administratorsAreUsers()
	}
	return b.commit()
}

// Groups names every live Group the caller may name in a list, and the
// membership of those whose membership the caller may read: Administrators
// read all, and a Group's own ACL — its membership — and managers read it.
func (b *Bus) Groups(caller string) map[string][]string {
	b.mu.Lock()
	defer b.unlock()
	out := map[string][]string{}
	for name, r := range b.records {
		// A Group declared down or retired is listed with the rest; one
		// inactive through its User is not (Plans/R1.2/records.md#down-and-retired).
		if r.Kind != protocol.KindGroup || !b.live(r) && (ownActive(r) || !b.userActive(r.Owner)) {
			continue
		}
		out[name] = []string{}
		// Its members, then its readers: one list, as /groups has always
		// sent it; a reader is told apart by its (secrets).
		if b.isAdministrator(caller) || b.may(caller, r) {
			members, readers := protocol.SplitReaders(r.Allow, r.ParsedAllow)
			out[name] = append(append(out[name], members...), readers...)
		}
	}
	return out
}

// TransferDaemonOwner moves node authority while preserving the former owner
// as an Administrator. Removing that standing is a separate explicit act by
// the new owner. The target must already be an active registered User.
func (b *Bus) TransferDaemonOwner(caller, next string) (protocol.User, error) {
	who, err := canon(caller)
	if err != nil {
		return protocol.User{}, err
	}
	owner, err := canon(next)
	if err != nil {
		return protocol.User{}, err
	}
	b.mu.Lock()
	defer b.unlock()
	if who != b.admin {
		return protocol.User{}, ErrNotOwner
	}
	if owner == b.admin {
		return protocol.User{}, fmt.Errorf("%w: already the daemon owner", ErrBadName)
	}
	_, exists := b.users[owner]
	if !exists {
		return protocol.User{}, fmt.Errorf("%w: daemon owner must be a registered user", ErrBadName)
	}
	if err := b.acting(owner); err != nil {
		return protocol.User{}, err
	}
	b.setDaemonOwner(owner)
	if err := b.commit(); err != nil {
		return protocol.User{}, err
	}
	return b.userView(owner, owner), nil
}

func (b *Bus) Manage(caller string, change Management) (protocol.Record, error) {
	who, err := canon(caller)
	if err != nil {
		return protocol.Record{}, err
	}
	name, err := canon(change.Name)
	if err != nil {
		return protocol.Record{}, err
	}
	b.mu.Lock()
	defer b.unlock()
	name = b.resolve(name)
	r, ok := b.records[name]
	if !ok {
		return protocol.Record{}, ErrUnknown
	}
	// A record declared down or retired takes one edit, its status, and
	// answers every other change with its state; one that is not live
	// because its User is suspended is no such record, and comes back with
	// its User (docs/constitution.md#common-record-fields).
	if !b.live(r) {
		if !b.userActive(r.Owner) || !b.canSee(who, r) {
			return protocol.Record{}, ErrUnknown
		}
		if change.Status == nil || !statusOnly(change) {
			return protocol.Record{}, stateErr(r)
		}
	}
	// Authority first: a delta resolved before it would answer a refused
	// caller from the record's own lists, and a record it may not see is no
	// such record. A Group's membership is also the Administrators', through
	// either door, and only its membership
	// (docs/01-identity-and-authority.md#groups).
	if !b.manages(who, r) && !(r.Kind == protocol.KindGroup && b.isAdministrator(who) && membershipOnly(change)) {
		if !b.canSee(who, r) {
			return protocol.Record{}, ErrUnknown
		}
		if err := b.mountGate(who, r); err != nil {
			return protocol.Record{}, err
		}
		return protocol.Record{}, ErrNotOwner
	}
	// Deltas are resolved here, against the record as the write finds it,
	// and then checked exactly as a whole-list write is.
	if err := applyDeltas(r, &change); err != nil {
		return protocol.Record{}, err
	}
	// The protected group changes only through its own rule: its Owner
	// follows daemon ownership, it has no Maintainers, and its membership is
	// the daemon Owner's to set with SetGroup (docs/constitution.md#-group).
	// validateKind below also refuses Personal classification through Tags.
	if name == AdministratorsGroup && (change.Owner != nil || change.Maintainers != nil || change.Allow != nil || change.Status != nil) {
		return protocol.Record{}, fmt.Errorf("%w: %s changes only with daemon ownership and its own membership rule", ErrNotOwner, AdministratorsGroup)
	}
	if (change.Owner != nil || change.Maintainers != nil) && who != r.Owner && who != b.admin {
		return protocol.Record{}, ErrNotOwner
	}
	if change.Owner != nil {
		// A mounted record is always its mount's Owner's (followMount).
		if mountPrefix(name) != "" {
			return protocol.Record{}, fmt.Errorf("%w: %s is a mounted record; its Owner is always its mount's", ErrNotOwner, name)
		}
		owner, err := canon(*change.Owner)
		if err != nil {
			return protocol.Record{}, err
		}
		// Only a User owns records (docs/constitution.md#-registry-record).
		if _, user := b.users[owner]; !user {
			return protocol.Record{}, fmt.Errorf("%w: new owner must be a registered user", ErrBadName)
		}
		// And one who may act. Handing a record to a paused or banned name
		// leaves it owned by somebody who cannot answer for it, which is the
		// orphan by another route.
		if err := b.acting(owner); err != nil {
			return protocol.Record{}, err
		}
		if r.Kind == protocol.KindUser {
			return protocol.Record{}, fmt.Errorf("%w: a user's own record cannot be transferred", ErrNotOwner)
		}
		// Its name says whose it is, and a name never changes: moving one is
		// an administrator editing the database and restarting the daemon.
		if prefix, ok := groupOwner(name); ok && owner != prefix {
			return protocol.Record{}, fmt.Errorf("%w: %s is named for %s and cannot be transferred; create @%s/… instead", ErrKind, name, prefix, owner)
		}
		// An agent's credentials go with it, in this same commit: its pair
		// names its Owner, and a transfer that committed without them would
		// leave every one naming the old Owner (docs/02-access.md#token-lifetime).
		if r.Kind == protocol.KindAgent && owner != r.Owner {
			b.stageCredential(name, &ports.CredentialPair{UserID: b.users[owner].ID, AgentID: r.ID})
			b.leaveCohort(name, r.Owner)
		}
		r.Owner = owner
	}
	if change.Maintainers != nil {
		maintainers, err := b.normalizeMaintainers(*change.Maintainers, r)
		if err != nil {
			return protocol.Record{}, err
		}
		r.Maintainers = maintainers
	}
	if change.Tags != nil {
		tags, err := protocol.NormalizeTags(*change.Tags)
		if err != nil {
			return protocol.Record{}, fmt.Errorf("%w: %v", ErrBadName, err)
		}
		personal := protocol.HasTag(tags, "personal")
		if personal != r.IsPersonal() && who != r.Owner && who != b.admin {
			return protocol.Record{}, fmt.Errorf("%w: only the Owner changes the personal tag", ErrNotOwner)
		}
		if r.Kind == protocol.KindUser && !personal {
			return protocol.Record{}, fmt.Errorf("%w: a user's record requires the personal tag", ErrPersonal)
		}
		r.Tags = tags
	}
	if change.Subs != nil {
		// Not asked here whether the kind has a list at all: validateKind
		// below asks that of the record this edit would leave behind, which
		// is the one question every path that stores one asks.
		list, err := b.normalizeDeliverTo(*change.Subs, r, who, b.records[name].Subs)
		if err != nil {
			return protocol.Record{}, err
		}
		r.Subs = list
	}
	if change.Allow != nil {
		allow, err := b.normalizeAllow(*change.Allow, r)
		if err != nil {
			return protocol.Record{}, err
		}
		if err := secretsWherePrivate(allow, r.Allow, r.Kind); err != nil {
			return protocol.Record{}, err
		}
		// An Administrator edits a Group's membership only: a (secrets)
		// entry is no membership, so it stays the managers' to grant.
		parsed, _ := protocol.CompileACL(allow) // normalizeAllow parsed every term
		if !b.manages(who, r) && !slices.Equal(groupReaders(r.Allow, r.ParsedAllow), groupReaders(allow, parsed)) {
			return protocol.Record{}, ErrNotOwner
		}
		r.Allow, r.ParsedAllow = allow, parsed
	}
	if change.Descr != nil {
		r.Descr = *change.Descr
	}
	if change.Roles != nil {
		r.Roles = append([]string(nil), (*change.Roles)...)
		if len(r.Roles) == 0 {
			r.Roles = nil
		}
	}
	if change.Addr != nil {
		r.Addr = *change.Addr
	}
	if change.Proto != nil {
		r.Proto = *change.Proto
	}
	if change.Status != nil {
		if err := validStatus(*change.Status); err != nil {
			return protocol.Record{}, err
		}
		// A User's own record lives exactly as its User does; the User's
		// status is changed where Users are (docs/constitution.md#-user).
		if r.Kind == protocol.KindUser {
			return protocol.Record{}, fmt.Errorf("%w: a user's own record takes its status from the user", ErrBadName)
		}
		if *change.Status != "" {
			r.Status = *change.Status
		}
		// A retired name keeps no credential: it goes in this commit, as
		// unregistering drops it, and coming back is a person's act
		// (Plans/R1.2/records.md#down-and-retired).
		if r.Status == protocol.StatusRetired {
			b.dropAuth(name)
		}
	}
	if change.TTL != nil {
		if err := protocol.ValidateQueueTTL(*change.TTL); err != nil {
			return protocol.Record{}, err
		}
		r.TTL = *change.TTL
	}
	if change.Bound != nil {
		if *change.Bound < 0 {
			return protocol.Record{}, ErrBound
		}
		r.Bound = *change.Bound
	}
	if change.Full != nil {
		if err := protocol.ValidateQueueOverflow(*change.Full); err != nil {
			return protocol.Record{}, err
		}
		r.Full = *change.Full
	}
	// The whole record after the change, not the fields the change named: a
	// settings edit must not be able to leave behind a record that could not
	// have been registered in that shape.
	if err := validateKind(r); err != nil {
		return protocol.Record{}, err
	}
	if err := mountShape(r); err != nil {
		return protocol.Record{}, err
	}
	if err := b.validatePersonal(r); err != nil {
		return protocol.Record{}, err
	}
	r.At = time.Now()
	b.setRecord(name, r)
	if err := b.commit(); err != nil {
		return protocol.Record{}, err
	}
	return b.withLiveness(name, b.answer(who, r)), nil
}

// leaveCohort is an agent leaving its Owner's Personal cohort on a transfer:
// every Personal record of that Owner loses its grants to it in the same
// commit, or the record would admit an agent outside the cohort it names
// (docs/03-records.md#personal-and-shared). Caller holds b.mu.
func (b *Bus) leaveCohort(name, owner string) {
	for other, o := range b.records {
		if other == name || o.Owner != owner || !o.IsPersonal() {
			continue
		}
		allow, maint := dropACL(o.Allow, name), drop1(o.Maintainers, name)
		if len(allow) != len(o.Allow) || len(maint) != len(o.Maintainers) {
			o.Allow, o.Maintainers = allow, maint
			b.setRecord(other, o)
		}
	}
}

// visible adds daemon-derived control permissions, never caller claims.
func (b *Bus) visible(caller string, r protocol.Record) protocol.Record {
	r = b.withLiveness(r.Name, b.answer(caller, r))
	// The record's own declared state; a record of a suspended User is
	// shown only in the inactive view, which says why.
	if ownActive(r) {
		r.Status = protocol.StatusActive
	}
	if (r.Kind == protocol.KindAgent || r.Kind == protocol.KindQueue) && len(r.Subs) == 1 {
		dst, ok := b.entity(r.Subs[0])
		allowed := ok && b.admits(dst, r.Name)
		r.RouteAllowed = &allowed
	}
	r.CanManage = b.manages(caller, r)
	r.CanTransfer = (caller == r.Owner || caller == b.admin) && b.mountGate(caller, r) == nil
	return r
}

// RemoveRecipient takes a name off a 📣's Deliver-To list, for whoever manages
// the channel. Putting a name on is a settings edit (Manage); a name takes
// itself off with Subscribe (docs/04-messaging.md#deliver-to).
func (b *Bus) RemoveRecipient(caller, channel, recipient string) (protocol.Record, error) {
	who, err := canon(caller)
	if err != nil {
		return protocol.Record{}, err
	}
	name, err := canon(channel)
	if err != nil {
		return protocol.Record{}, err
	}
	sub, err := canon(recipient)
	if err != nil {
		return protocol.Record{}, err
	}
	b.mu.Lock()
	defer b.unlock()
	name = b.resolve(name)
	sub = b.resolve(sub)
	r, ok := b.served(name)
	if !ok {
		return protocol.Record{}, ErrUnknown
	}
	if !b.manages(who, r) {
		return protocol.Record{}, ErrNotOwner
	}
	if r.Kind != protocol.KindPubSub {
		return protocol.Record{}, ErrKind
	}
	r.Subs = drop1(r.Subs, sub)
	b.setRecord(name, r)
	if err := b.commit(); err != nil {
		return protocol.Record{}, err
	}
	return b.answer(who, r), nil
}

// groupMember says whether a term may be a Group's member: an actor — a User
// or a live Agent — or a live Group (docs/constitution.md#-group). A queue, a
// service, a pubsub or a name nothing holds is refused, a group name included:
// a grant made to a name before it exists would pass to whoever created it.
// Caller holds b.mu.
func (b *Bus) groupMember(term string) error {
	if err := notACaller(term); err != nil {
		return err
	}
	if groupName(term) {
		if _, ok := b.groupMembers(term); !ok {
			return fmt.Errorf("%w: group member %s", ErrUnknown, term)
		}
		return nil
	}
	if err := b.unmarkedAgent(term); err != nil {
		return err
	}
	if _, user := b.users[term]; user {
		return nil
	}
	// A member is named as its record is registered: membership compares one
	// spelling only, so the other would be a grant that never applies
	// (docs/01-identity-and-authority.md#names).
	if _, held := b.records[term]; !held {
		if alt := b.pairedWith(term); alt != "" {
			return fmt.Errorf("%w: group member %s is registered as %s; name it so", ErrBadName, term, alt)
		}
	}
	if r, ok := b.entity(term); ok && r.Kind == protocol.KindAgent {
		return nil
	}
	if r, ok := b.records[term]; ok && b.live(r) {
		return fmt.Errorf("%w: a group's members are users, agents and groups, and %s is a %s", ErrBadName, term, r.Kind)
	}
	return fmt.Errorf("%w: group member %s", ErrUnknown, term)
}

// unmarkedAgent refuses an unprefixed term that names no User while an Agent
// holds the same name with its "#": an unprefixed term names a User, and the
// agent it was probably meant for is named, never guessed or retyped
// (docs/constitution.md#actors-and-ascii-textarea-syntax). Caller holds b.mu.
func (b *Bus) unmarkedAgent(term string) error {
	if _, user := b.users[term]; user || protocol.IsAgentName(term) {
		return nil
	}
	if r, ok := b.records["#"+term]; ok && r.Kind == protocol.KindAgent {
		return fmt.Errorf("%w: %s names no user; an agent's name begins with #, so the agent is #%s", ErrBadName, term, term)
	}
	return nil
}

// ListDelta names terms to add to or remove from each list: the ACL — a
// Group's membership — the Maintainers, and deliver_to.
type ListDelta struct {
	Tags        []string `json:"tags,omitempty"`
	Allow       []string `json:"allow,omitempty"`
	Maintainers []string `json:"maintainers,omitempty"`
	Subs        []string `json:"subs,omitempty"`
}

func (d *ListDelta) empty() bool {
	return d == nil || len(d.Allow) == 0 && len(d.Maintainers) == 0 && len(d.Subs) == 0 && len(d.Tags) == 0
}

// listTerm is a term as its list stores it, so a delta compares like with
// like: a name canonical, a group or runtime term lower-cased, the wildcard
// itself. Whether it is valid there is the list's own normalizer's question.
func listTerm(raw string) (string, error) {
	t, roles, err := protocol.ParseACLTerm(raw)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrBadName, err)
	}
	if strings.HasPrefix(t, "@") {
		t = strings.ToLower(t)
	} else if t != "*" {
		t, err = canon(t)
		if err != nil {
			return "", err
		}
	}
	if len(roles) > 0 {
		t += "(" + strings.Join(roles, ",") + ")"
	}
	return t, nil
}

// applyDeltas turns the change's deltas into whole-list writes against r as
// it is now, then leaves every check to the path a whole-list write takes.
// add refuses a term already there, and a one-slot deliver_to that is
// occupied; add_to_set adds what is absent and succeeds on what is present;
// remove takes what is there and is a no-op for what is not. A list may not
// be both written whole and changed by a delta in one write, and an invalid
// delta changes nothing (docs/01-identity-and-authority.md#record-authority).
func applyDeltas(r protocol.Record, change *Management) error {
	if change.Add.empty() && change.AddToSet.empty() && change.Remove.empty() {
		return nil
	}
	var tagAdd, tagSet, tagRemove []string
	if change.Add != nil {
		var err error
		tagAdd, err = protocol.NormalizeTags(change.Add.Tags)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrBadName, err)
		}
	}
	if change.AddToSet != nil {
		var err error
		tagSet, err = protocol.NormalizeTags(change.AddToSet.Tags)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrBadName, err)
		}
	}
	if change.Remove != nil {
		var err error
		tagRemove, err = protocol.NormalizeTags(change.Remove.Tags)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrBadName, err)
		}
	}
	if len(tagAdd)+len(tagSet)+len(tagRemove) > 0 {
		if change.Tags != nil {
			return fmt.Errorf("%w: tags are both replaced and changed by delta", ErrBadName)
		}
		next := append([]string(nil), r.Tags...)
		for _, t := range tagRemove {
			next = slices.DeleteFunc(next, func(x string) bool { return x == t })
		}
		for _, t := range tagAdd {
			if slices.Contains(next, t) {
				return fmt.Errorf("%w: tags already names %s", ErrBusy, t)
			}
			next = append(next, t)
		}
		next, _ = protocol.NormalizeTags(append(next, tagSet...))
		change.Tags = &next
	}
	lists := []struct {
		field   string
		current []string
		whole   bool
		add     func(*ListDelta) []string
		set     func([]string)
	}{
		{"allow", r.Allow, change.Allow != nil, func(d *ListDelta) []string { return d.Allow }, func(l []string) { change.Allow = &l }},
		{"maintainers", r.Maintainers, change.Maintainers != nil, func(d *ListDelta) []string { return d.Maintainers }, func(l []string) { m := protocol.MaintainerList(l); change.Maintainers = &m }},
		{"deliver_to", r.Subs, change.Subs != nil, func(d *ListDelta) []string { return d.Subs }, func(l []string) { change.Subs = &l }},
	}
	oneSlot := r.Kind == protocol.KindAgent || r.Kind == protocol.KindQueue
	for _, l := range lists {
		pick := func(d *ListDelta) []string {
			if d == nil {
				return nil
			}
			return l.add(d)
		}
		add, toSet, remove := pick(change.Add), pick(change.AddToSet), pick(change.Remove)
		if len(add)+len(toSet)+len(remove) == 0 {
			continue
		}
		if l.whole {
			return fmt.Errorf("%w: %s is both written whole and changed by a delta", ErrBadName, l.field)
		}
		next := append([]string{}, l.current...)
		has := func(t string) bool { return slices.Contains(next, t) }
		for _, raw := range remove {
			t, err := listTerm(raw)
			if err != nil {
				return err
			}
			_, roles, _ := protocol.ParseACLTerm(t)
			switch {
			case l.field == "allow" && r.Kind == protocol.KindGroup && len(roles) == 0:
				// On a Group a bare name is a member: its removal leaves that
				// actor's (secrets) entry, a reader, which is no membership.
				next = slices.DeleteFunc(next, func(x string) bool { return x == t })
			case l.field == "allow":
				next = removeACLGrant(next, t)
			default:
				next = slices.DeleteFunc(next, func(x string) bool { return x == t })
			}
		}
		for _, raw := range add {
			t, err := listTerm(raw)
			if err != nil {
				return err
			}
			if has(t) {
				return fmt.Errorf("%w: %s already names %s", ErrBusy, l.field, t)
			}
			if l.field == "deliver_to" && oneSlot && len(next) > 0 {
				return fmt.Errorf("%w: %s is occupied by %s; remove it or write the field whole", ErrBusy, l.field, next[0])
			}
			next = append(next, t)
		}
		for _, raw := range toSet {
			t, err := listTerm(raw)
			if err != nil {
				return err
			}
			if has(t) {
				continue
			}
			if l.field == "deliver_to" && oneSlot && len(next) > 0 {
				return fmt.Errorf("%w: %s is occupied by %s; remove it or write the field whole", ErrBusy, l.field, next[0])
			}
			next = append(next, t)
		}
		l.set(next)
	}
	change.Add, change.AddToSet, change.Remove = nil, nil, nil
	return nil
}

// membershipOnly is a change to a Group's members and nothing else: its
// Allow, whole or by delta.
func membershipOnly(c Management) bool {
	strip := func(d *ListDelta) *ListDelta {
		if d == nil {
			return nil
		}
		rest := *d
		rest.Allow = nil
		return &rest
	}
	c.Allow, c.Add, c.AddToSet, c.Remove = nil, strip(c.Add), strip(c.AddToSet), strip(c.Remove)
	return c.Status == nil && statusOnly(c)
}

// statusOnly says whether a change edits nothing but the status.
func statusOnly(c Management) bool {
	return c.Descr == nil && c.Addr == nil && c.Proto == nil && c.Allow == nil && c.Subs == nil &&
		c.Add.empty() && c.AddToSet.empty() && c.Remove.empty() &&
		c.Maintainers == nil && c.Owner == nil && c.TTL == nil && c.Bound == nil && c.Full == nil && c.Roles == nil && c.Tags == nil
}
