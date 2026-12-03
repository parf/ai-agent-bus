package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A name with ":" is a mounted name: an upstream mount's prefix, then the
// remote name (protocol.ParseName). Only that mount creates its records, so
// every local path that creates a record or a User refuses one, and no local
// record can take a name a mount will show
// (Plans/R1.0-Release/federation.md#names).
//
// The check is the ":" itself, not the parsed prefix, so a Group whose own
// part holds one, such as @alice/g:x, is refused as well.
func localName(name string) error {
	if strings.Contains(name, ":") {
		return fmt.Errorf("%w: %s is a mounted name, and only its mount creates one", ErrBadName, name)
	}
	return nil
}

// mountedOnly refuses a mounted name by the name alone, before anything is
// looked up, so the answer says nothing of whether such a record exists or
// whose it is: a mounted record's configuration, secret and credentials are
// its remote's, and none is ever written, issued or accepted here.
func mountedOnly(name string) error {
	if strings.Contains(name, ":") {
		return fmt.Errorf("%w: %s is a mounted name; its configuration, secret and credentials are its remote's", ErrBadName, name)
	}
	return nil
}

// A mount shows the remote agents and queues its user may see, each under a
// local record the first listing that names it creates (MountListed). Remote
// users and groups are not shown yet: a user record is its own User's, and a
// group's name takes no prefix. Services, pub/subs and resources are not
// mounted (Plans/R1.0-Release/federation.md#first-wave).
func mountedKind(kind string) bool {
	return kind == protocol.KindAgent || kind == protocol.KindQueue
}

// MountAliasesKey is where a mount's Configuration maps a remote name to the
// local name it is shown under: {"aliases": {"#long-remote@realm": "#g:cs1"}}.
const MountAliasesKey = "aliases"

var (
	errTooLong = errors.New("over the name limit with no alias")
	errUnread  = errors.New("not a name this mount can show")
)

// mountPrefix is the mount a name belongs to, the prefix before ":", or ""
// for a local name.
func mountPrefix(name string) string {
	before, _, ok := strings.Cut(strings.TrimPrefix(name, protocol.AgentPrefix), ":")
	if !ok {
		return ""
	}
	return before
}

// mountedName is the local name a listed remote record is shown under: its
// alias, or the prefix and ":" before its own name. The remote's word is
// checked: a name that does not parse, that is already mounted (no chaining),
// or whose spelling is not its kind's is not shown.
func mountedName(prefix string, e ports.Listed, aliases map[string]string) (string, error) {
	n, err := protocol.ParseName(e.Name)
	if err != nil || n.Mount != "" || n.Agent != (e.Kind == protocol.KindAgent) {
		return "", errUnread
	}
	local, aliased := aliases[n.String()]
	if !aliased {
		n.Mount = prefix
		if local = n.String(); len(local) > protocol.MaxName {
			return "", errTooLong
		}
	}
	l, err := protocol.ParseName(local)
	if err != nil || l.Mount != prefix || l.Agent != n.Agent {
		return "", errUnread
	}
	return l.String(), nil
}

// mountAliases reads a mount's aliases, by canonical remote name. One that
// does not parse is no alias; mountedName checks what it maps to.
func mountAliases(mount protocol.Record) map[string]string {
	var cfg struct {
		Aliases map[string]string `json:"aliases"`
	}
	if len(mount.Config) == 0 || json.Unmarshal(mount.Config, &cfg) != nil {
		return nil
	}
	out := make(map[string]string, len(cfg.Aliases))
	for remote, local := range cfg.Aliases {
		if n, err := protocol.ParseName(remote); err == nil {
			out[n.String()] = local
		}
	}
	return out
}

// MountListed takes one fetch of a held mount's remote listing
// (ports.Upstream). Each remote agent and queue the mount's user may see gets
// its local record the first time it is listed, private and owned by the
// mount's Owner, so a new remote name opens nothing here by itself; and its
// reader count until the next fetch. This is the one path that creates a
// mounted name (localName). A listing from a mount no longer held as m is
// dropped. What is not shown is journalled by kind and count, never by the
// remote's words.
func (b *Bus) MountListed(m ports.Mount, entries []ports.Listed) {
	b.mu.Lock()
	defer b.unlock()
	if held, ok := b.held[m.Prefix]; !ok || held != m {
		return
	}
	mount, ok := b.records[mountTemplate+"/"+m.Prefix]
	if !ok {
		return
	}
	aliases := mountAliases(mount)
	listed := map[string]int{}
	skipped := map[string]int{}
	hidden, unread := 0, 0
	for _, e := range entries {
		if !mountedKind(e.Kind) {
			skipped[e.Kind]++
			continue
		}
		local, err := mountedName(m.Prefix, e, aliases)
		if errors.Is(err, errTooLong) {
			hidden++
			continue
		}
		if _, twice := listed[local]; err != nil || twice {
			unread++
			continue
		}
		listed[local] = max(e.Readers, 0)
		if _, exists := b.records[local]; !exists {
			b.setRecord(local, protocol.Record{Name: local, Kind: e.Kind, Owner: mount.Owner, Descr: e.Descr, Full: protocol.OverflowStrict, At: time.Now()})
		}
	}
	if err := b.commit(); err != nil {
		b.report(ports.Warning, "mount %s's listing was not stored: %v", m.Prefix, err)
		return
	}
	if b.listed == nil {
		b.listed = map[string]map[string]int{}
	}
	b.listed[m.Prefix] = listed
	b.sayListing(m.Prefix, skipped, hidden, unread)
}

// sayListing journals what a mount's listing does not show, one line per
// reason, each once until its count changes. A kind is named only if it is
// one this bus knows.
func (b *Bus) sayListing(prefix string, skipped map[string]int, hidden, unread int) {
	var lines []string
	other := 0
	for _, kind := range protocol.Kinds {
		if n := skipped[kind]; n > 0 {
			lines = append(lines, fmt.Sprintf("mount %s does not show %d remote %s records: a mount shows agents and queues only", prefix, n, kind))
		}
		other -= skipped[kind]
	}
	for _, n := range skipped {
		other += n
	}
	if other > 0 {
		lines = append(lines, fmt.Sprintf("mount %s does not show %d remote records of a kind this bus does not know", prefix, other))
	}
	if hidden > 0 {
		lines = append(lines, fmt.Sprintf("mount %s hides %d remote names over %d characters with no alias", prefix, hidden, protocol.MaxName))
	}
	if unread > 0 {
		lines = append(lines, fmt.Sprintf("mount %s skips %d remote names it cannot show", prefix, unread))
	}
	if b.mountSaid == nil {
		b.mountSaid = map[string]map[string]bool{}
	}
	said := map[string]bool{}
	for _, line := range lines {
		said[line] = true
		if !b.mountSaid[prefix][line] {
			b.report(ports.Warning, "%s", line)
		}
	}
	b.mountSaid[prefix] = said
}

// mountedReaders is a mounted record's reader count: its remote's, from the
// last listing, while its mount is connected and that listing names it;
// otherwise none, so a listing never says online when the connection is down.
// A mount no longer held has no listing (holdMounts). Caller holds b.mu.
func (b *Bus) mountedReaders(prefix, name string) int {
	if b.upstream == nil || b.upstream.State(prefix) != ports.MountOnline {
		return 0
	}
	return b.listed[prefix][name]
}
