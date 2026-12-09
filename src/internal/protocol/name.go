// Package protocol is pure: names, the envelope, and nothing that touches the
// outside world. See src/MODULES.md.
package protocol

import (
	"fmt"
	"strings"
)

// A name is [template/]local[@realm]. The realm is optional and part of the
// identity: `alice` and `alice@srv1` are two names, and nothing appends a realm
// to one that has none. The name is the identity — never a provider's numeric
// id. See docs/01-identity-and-authority.md#names.
//
// Every name is canonicalised as lower-case and ASCII only, trimmed as a whole
// and again per component, so "mail-sender / parf@comfi.com @ host" is the one
// name mail-sender/parf@comfi.com@host. Two spellings of one name are one
// name, so a registration and a send cannot land in different inboxes, and
// nothing depends on how a shell or a config file happened to capitalise it.
//
// The template and the realm are [a-z0-9._-], starting alphanumeric — a realm
// can be a host, parf@om.parf.dev. The instance name is wider; see isLocal.
// The whole name is at most MaxName.
//
// A name may begin, after an Agent's "#", with one mount prefix and ":": the
// prefix names the upstream mount, and the rest is the remote name unchanged,
// so remote #mail@a is #g:mail@a here. Only the mount creates such a record;
// every local create refuses one (Plans/R1.0-Release/federation.md#names).
//
// The optional template part says which agent template this record was
// configured from — code-review/claude-2@rdvp. It is part of the identity and
// the inbox, not a lookup: two records from one template are two records with
// two inboxes. A record that is its own template omits it.

// part reports whether s is one component. A hand-written loop rather than a
// regexp: ParseName runs five times on an ordinary send-and-read pair — the
// auth header, the two envelope ends, the inbox — and the two regexps were
// 84% of it. This is the same grammar, 5x faster and allocation-free.
func part(s string, plus bool) bool {
	if s == "" || !alnum(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if c := s[i]; !alnum(c) && c != '.' && c != '_' && c != '-' && !(plus && c == '+') {
			return false
		}
	}
	return true
}

func alnum(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' }

// An instance name may itself contain "@" — an address is a perfectly good
// name for the thing that reads it: mail-sender/parf@comfi.com@host. So the
// realm is split off at the LAST "@", and only the instance name carries the
// wider charset. The bus never reads meaning out of it: it is a name, not a
// mailbox it parses. See docs/03-records-agent.md#agent-templates.
//
// It is ordinary components joined by single "@", not a free-for-all: empty
// @-separated components are not allowed, so "parf@" and "parf@@x" are
// refused. That is a deliberately narrow contract, not a canonicalisation
// necessity — nothing can infer from an opaque name that "parf@@host" was
// meant to be "parf@host", so this refuses the typo rather than guessing.
//
// The components also take "+", so plus-addressing works:
// mail-sender/parf+alerts@comfi.com@host. That is one deliberate character,
// added on the owner's word — not email syntax. Anything a mailbox grammar
// allows beyond this charset is still refused, and widening it again is a
// decision to take on purpose rather than by adopting RFC 5322.
func isLocal(s string) bool {
	for {
		before, after, cut := strings.Cut(s, "@")
		if !part(before, true) {
			return false
		}
		if !cut {
			return true
		}
		s = after
	}
}

// MaxName bounds a canonical name, `user@realm` and the @ included. A name is
// an identifier, not a payload: it is logged, indexed and shown in a list.
const MaxName = 64

// Name is how every principal is written.
type Name struct {
	// Agent is the leading "#" an Agent's name carries, the way a Group's
	// carries "@": part of the name everywhere, so the name alone says the
	// kind (docs/constitution.md#actors-and-ascii-textarea-syntax).
	Agent    bool
	Mount    string // upstream mount prefix before ":", or "" for a local name
	Template string // agent template this record was configured from, or ""
	Local    string // user, agent or other record name
	Realm    string // the namespace after the last "@", or "" for a name with none
}

// AgentPrefix begins every Agent's canonical name.
const AgentPrefix = "#"

// IsAgentName says whether a name is spelled as an Agent's.
func IsAgentName(s string) bool { return strings.HasPrefix(strings.TrimSpace(s), AgentPrefix) }

func (n Name) String() string {
	size := len(n.Local)
	if n.Mount != "" {
		size += len(n.Mount) + 1
	}
	if n.Template != "" {
		size += len(n.Template) + 1
	}
	if n.Realm != "" {
		size += len(n.Realm) + 1
	}
	if n.Agent {
		size += len(AgentPrefix)
	}
	// One allocation: names are rendered on every call's hot path.
	var b strings.Builder
	b.Grow(size)
	if n.Agent {
		b.WriteString(AgentPrefix)
	}
	if n.Mount != "" {
		b.WriteString(n.Mount)
		b.WriteByte(':')
	}
	if n.Template != "" {
		b.WriteString(n.Template)
		b.WriteByte('/')
	}
	b.WriteString(n.Local)
	if n.Realm != "" {
		b.WriteByte('@')
		b.WriteString(n.Realm)
	}
	return b.String()
}

// Is says whether s is exactly n's canonical spelling, without rendering it.
func (n Name) Is(s string) bool {
	if n.Agent {
		if !strings.HasPrefix(s, AgentPrefix) {
			return false
		}
		s = s[len(AgentPrefix):]
	}
	if n.Mount != "" {
		if !strings.HasPrefix(s, n.Mount+":") {
			return false
		}
		s = s[len(n.Mount)+1:]
	}
	if n.Template != "" {
		if !strings.HasPrefix(s, n.Template+"/") {
			return false
		}
		s = s[len(n.Template)+1:]
	}
	if n.Realm == "" {
		return s == n.Local
	}
	return len(s) == len(n.Local)+1+len(n.Realm) && strings.HasPrefix(s, n.Local) && s[len(n.Local)] == '@' && s[len(n.Local)+1:] == n.Realm
}

// ParseName accepts "name", "name@realm" or "template/name@realm" in any
// capitalisation, with surrounding space, and returns the one canonical form.
// Any of them may follow one mount prefix and ":", after an Agent's "#".
// The realm is whatever follows the LAST "@", and never holds a "/" — a realm
// is a name, not a path. A name with no "@" at all has no realm, and is a
// complete name rather than a shorthand for one.
func ParseName(s string) (Name, error) {
	s = strings.TrimSpace(s)
	if !isASCII(s) {
		return Name{}, fmt.Errorf("name %q is not ASCII: names are ASCII only", s)
	}
	// The prefix is the first character or nowhere: "#" is in no component.
	agent := strings.HasPrefix(s, AgentPrefix)
	if agent {
		s = s[len(AgentPrefix):]
		// Nothing comes between the prefix and the name: "# x" is not "#x".
		if s == "" || s != strings.TrimLeft(s, " \t\n\r\v\f") {
			return Name{}, fmt.Errorf("name %q: the agent prefix is followed directly by the name", "#"+s)
		}
	}
	lower := strings.ToLower(s)
	// The mount prefix is the first component or nowhere: ":" is in no other
	// component, so a second one, or one after a "/" or "@", is refused.
	var mount string
	if before, after, cut := strings.Cut(lower, ":"); cut {
		mount, lower = strings.TrimSpace(before), after
		if !part(mount, false) {
			return Name{}, fmt.Errorf("bad mount prefix in %q: a-z 0-9 . _ - only, starting alphanumeric, then one \":\"", s)
		}
	}
	local, realm, hasRealm := lower, "", false
	if at := strings.LastIndex(lower, "@"); at >= 0 {
		local, realm, hasRealm = lower[:at], lower[at+1:], true
	}
	local, realm = strings.TrimSpace(local), strings.TrimSpace(realm)
	var template string
	if before, after, cut := strings.Cut(local, "/"); cut {
		template, local = strings.TrimSpace(before), strings.TrimSpace(after)
		if !part(template, false) {
			return Name{}, fmt.Errorf("bad template in %q: a-z 0-9 . _ - only, starting alphanumeric", s)
		}
	}
	if !isLocal(local) {
		return Name{}, fmt.Errorf("bad name %q: a-z 0-9 . _ - + @ only, starting alphanumeric", s)
	}
	if hasRealm && !part(realm, false) {
		return Name{}, fmt.Errorf("bad realm in %q: a-z 0-9 . _ - only, starting alphanumeric", s)
	}
	// Counted rather than rendered: String allocates, and this runs on every
	// call the daemon serves.
	size := len(local)
	if hasRealm {
		size += 1 + len(realm)
	}
	if mount != "" {
		size += len(mount) + 1
	}
	if agent {
		size += len(AgentPrefix)
	}
	if template != "" {
		size += len(template) + 1
	}
	if size > MaxName {
		return Name{}, fmt.Errorf("name %q is %d characters: at most %d", s, size, MaxName)
	}
	return Name{Agent: agent, Mount: mount, Template: template, Local: local, Realm: realm}, nil
}

// ValidRealm checks a realm exactly as written: the name grammar's realm
// characters, which are lower case, and short enough to leave room for a name
// before it. It never trims or lowers, so a caller cannot store one spelling
// and mean another.
func ValidRealm(s string) error {
	if !part(s, false) {
		return fmt.Errorf("bad realm %q: a-z 0-9 . _ - only, starting alphanumeric", s)
	}
	if len(s) > MaxName-2 {
		return fmt.Errorf("realm %q is %d characters: at most %d", s, len(s), MaxName-2)
	}
	return nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] > 0x7f {
			return false
		}
	}
	return true
}

// SigNamespace is what an enrolment signature is made for. It keeps a
// signature made for this bus from being usable anywhere else that verifies
// sshsig, and the other way round — it is on the wire, so it belongs here
// rather than in whatever tool checks it.
// See docs/01-identity-and-authority.md#registration.
const SigNamespace = "agent-bus"

// A User is active or inactive. A record is active, or declared down (out of
// service, back eventually) or retired (gone for good)
// (Plans/R1.2/records.md#down-and-retired).
const (
	StatusActive   = "active"
	StatusInactive = "inactive"
	StatusDown     = "down"
	StatusRetired  = "retired"
)

// Bare is an Agent's name as output shows it on a node whose own realm is
// realm: without that ending (Plans/R1.2/short-names.md#shape). A User, a
// Group, a mounted name, another realm and a node with no realm keep the
// name as given, since only an Agent's two spellings are one record (and a
// Service's, which the daemon strips itself, knowing the record's kind). A
// name that does not parse is returned unchanged.
func Bare(name, realm string) string {
	if !IsAgentName(name) {
		return name
	}
	return WithoutRealm(name, realm)
}

// WithoutRealm is name without the ending @realm, for a name the caller
// knows is an Agent's or a Service's; anything else is returned unchanged.
func WithoutRealm(name, realm string) string {
	if realm == "" || !strings.HasSuffix(name, "@"+realm) {
		return name
	}
	n, err := ParseName(name)
	if err != nil || n.Mount != "" || n.Realm != realm {
		return name
	}
	n.Realm = ""
	// An instance that itself ends in "@something" would read, once bare, as a
	// name in that realm: keep the full name then.
	bare := n.String()
	if again, err := ParseName(bare); err != nil || again.Realm != "" {
		return name
	}
	return bare
}
