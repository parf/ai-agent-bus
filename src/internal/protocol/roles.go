package protocol

import (
	"fmt"
	"slices"
	"strings"
)

// ValidRole is shared by the daemon and runner. The AB_ROLE_ prefix makes a
// digit-leading role a valid shell variable too. Roles have no vocabulary or
// length limit of their own; request size is bounded at the HTTP edge.
func ValidRole(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// RoleSecrets is the one ACL role AgentBus reserves: it grants reading the
// record's Configuration and Secret, never a write, and no application may
// declare it (docs/02-access.md#acl).
const RoleSecrets = "secrets"

type RoleGrant struct {
	Actor string
	Roles []string
}

// ParsedACL is derived immutable state, never wire or stored data. Nil on a
// plain ACL, so existing access checks need no parsing or allocation.
type ParsedACL struct {
	Actors []string
	Grants []RoleGrant
	terms  []string
}

// ParseACLTerm parses one term, not a whole list. Actor canonicalization and
// record-specific authority remain the daemon's responsibility.
func ParseACLTerm(raw string) (actor string, roles []string, err error) {
	s := strings.TrimSpace(raw)
	i := strings.IndexByte(s, '(')
	if i < 0 {
		if strings.ContainsRune(s, ')') {
			return "", nil, fmt.Errorf("unmatched role parentheses in %q", raw)
		}
		return s, nil, nil
	}
	if !strings.HasSuffix(s, ")") || strings.ContainsAny(s[i+1:len(s)-1], "()") {
		return "", nil, fmt.Errorf("invalid role parentheses in %q", raw)
	}
	actor = strings.TrimSpace(s[:i])
	if actor == "" {
		return "", nil, fmt.Errorf("a role needs an actor")
	}
	seen := map[string]bool{}
	for _, part := range strings.Split(s[i+1:len(s)-1], ",") {
		role := strings.TrimSpace(part)
		if !ValidRole(role) {
			return "", nil, fmt.Errorf("a role uses lowercase letters, digits and _: %q", role)
		}
		if role == "owner" || role == "maintainer" {
			return "", nil, fmt.Errorf("%s is generated, not assignable", role)
		}
		if !seen[role] {
			roles = append(roles, role)
			seen[role] = true
		}
	}
	return actor, roles, nil
}

func CompileACL(allow []string) (*ParsedACL, error) {
	var out *ParsedACL
	for i, raw := range allow {
		actor, roles, err := ParseACLTerm(raw)
		if err != nil {
			return nil, err
		}
		if len(roles) != 0 && out == nil {
			out = &ParsedACL{Actors: make([]string, len(allow)), terms: slices.Clone(allow)}
			copy(out.Actors, allow[:i])
		}
		if out != nil {
			out.Actors[i] = actor
			if len(roles) != 0 {
				out.Grants = append(out.Grants, RoleGrant{Actor: actor, Roles: roles})
			}
		}
	}
	return out, nil
}

func (r Record) ACLActors() []string {
	if r.ParsedAllow != nil {
		return r.ParsedAllow.Actors
	}
	return r.Allow
}

// SplitReaders splits an ACL into its plain terms and its role-carrying ones;
// parsed is its CompileACL result, nil on a plain list. On a Group the first
// are its members and the second its readers, its (secrets) entries, which
// are no members (docs/02-access.md#acl).
func SplitReaders(allow []string, parsed *ParsedACL) (members, readers []string) {
	if parsed != nil && !slices.Equal(parsed.terms, allow) {
		parsed, _ = CompileACL(allow) // stale: never pair one list with another's parse
	}
	if parsed == nil {
		return allow[:len(allow):len(allow)], nil
	}
	for i, term := range allow {
		if parsed.Actors[i] == strings.TrimSpace(term) {
			members = append(members, term)
		} else {
			readers = append(readers, term)
		}
	}
	return members, readers
}

// SplitACLText preserves separators inside parentheses, including malformed
// terms, so the daemon can reject the whole save instead of a face repairing it.
func SplitACLText(s string) []string {
	out := []string{}
	start, depth := 0, 0
	for i, c := range s {
		switch c {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 && (c == ',' || c == ' ' || c == '\t' || c == '\n' || c == '\r') {
				if term := strings.TrimSpace(s[start:i]); term != "" {
					out = append(out, term)
				}
				start = i + 1
			}
		}
	}
	if term := strings.TrimSpace(s[start:]); term != "" {
		out = append(out, term)
	}
	return out
}
