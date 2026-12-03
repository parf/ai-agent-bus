package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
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

// A mount's Configuration holds, beside its pin, the aliases a long remote
// name is shown under, {"#long-remote@realm": "#g:cs1"}, and the limits its
// listing is held to; each limit has a default the Owner may raise
// (Plans/R1.0-Release/federation.md#the-mount-record).
const (
	MountAliasesKey    = "aliases"
	MountMaxRowsKey    = "max_rows"          // records in one listing
	MountMaxDescrKey   = "max_descr"         // bytes of one description
	MountMaxRecordsKey = "max_records"       // mounted records, departed ones included
	MountMaxBytesKey   = "max_listing_bytes" // bytes of one listing, read by the upstream

	defaultMaxRows    = 1000
	defaultMaxDescr   = 1024
	defaultMaxRecords = 1000
)

// mountSettings is what a mount's Configuration says of its listing.
type mountSettings struct {
	aliases                     map[string]string // canonical remote name → local name
	rows, descr, records, bytes int               // bytes: 0 is the upstream's default
}

// mountLimit is one of a mount's limits: its default, or the positive whole
// number its Configuration states. Anything else is an error, never a
// default: a limit the Owner set wrongly is not quietly another.
func mountLimit(cfg map[string]json.RawMessage, key string, def int) (int, error) {
	raw, ok := cfg[key]
	if !ok {
		return def, nil
	}
	var n int
	if err := json.Unmarshal(raw, &n); err != nil || n <= 0 {
		return 0, fmt.Errorf("its %s is not a positive whole number", key)
	}
	return n, nil
}

// readMountSettings reads a mount's aliases and limits. An alias must map a
// remote name to a local one under this prefix with the same spelling of
// kind, and no two may name the same remote or the same local name: an
// ambiguous set is refused whole, never resolved by whichever comes first.
func readMountSettings(prefix string, raw json.RawMessage) (mountSettings, error) {
	set := mountSettings{rows: defaultMaxRows, descr: defaultMaxDescr, records: defaultMaxRecords}
	if len(raw) == 0 {
		return set, nil
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return set, errors.New("its configuration is not an object")
	}
	var err error
	if set.rows, err = mountLimit(cfg, MountMaxRowsKey, defaultMaxRows); err != nil {
		return set, err
	}
	if set.descr, err = mountLimit(cfg, MountMaxDescrKey, defaultMaxDescr); err != nil {
		return set, err
	}
	if set.records, err = mountLimit(cfg, MountMaxRecordsKey, defaultMaxRecords); err != nil {
		return set, err
	}
	if set.bytes, err = mountLimit(cfg, MountMaxBytesKey, 0); err != nil {
		return set, err
	}
	aliases, ok := cfg[MountAliasesKey]
	if !ok {
		return set, nil
	}
	var m map[string]string
	if err := json.Unmarshal(aliases, &m); err != nil {
		return set, fmt.Errorf("its %s is not an object of names", MountAliasesKey)
	}
	set.aliases = make(map[string]string, len(m))
	taken := map[string]bool{}
	for remote, local := range m {
		r, err := protocol.ParseName(remote)
		l, lerr := protocol.ParseName(local)
		if err != nil || lerr != nil || r.Mount != "" || l.Mount != prefix || l.Agent != r.Agent {
			return set, fmt.Errorf("its %s map a name that is not a remote one to a local one under %s:", MountAliasesKey, prefix)
		}
		if _, twice := set.aliases[r.String()]; twice || taken[l.String()] {
			return set, fmt.Errorf("its %s are ambiguous: two name the same remote or local name", MountAliasesKey)
		}
		set.aliases[r.String()], taken[l.String()] = l.String(), true
	}
	return set, nil
}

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
	if local, aliased := aliases[n.String()]; aliased {
		return local, nil
	}
	n.Mount = prefix
	if local := n.String(); len(local) <= protocol.MaxName {
		return local, nil
	}
	return "", errTooLong
}

// mountOrigin is the remote a mount points at: its scheme, host and port,
// the port written even when it is the default. A mounted record keeps the
// origin it was listed from; a new pin or token is the same remote, and
// another origin is another remote (syncMounted).
func mountOrigin(addr string) string {
	u, err := url.Parse(addr)
	if err != nil {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// mountedConfig is where a mounted record keeps its origin: its
// Configuration, which no local caller writes (mountedOnly) or reads.
type mountedConfig struct {
	Origin string `json:"origin"`
}

func recordOrigin(r protocol.Record) string {
	var c mountedConfig
	if json.Unmarshal(r.Config, &c) != nil {
		return ""
	}
	return c.Origin
}

// MountListed takes one fetch of a held mount's remote listing
// (ports.Upstream). Each remote agent and queue the mount's user may see gets
// its local record the first time it is listed, private, owned by the
// mount's Owner and bound to its origin, so a new remote name opens nothing
// here by itself; and its reader count until the next fetch. This is the one
// path that creates a mounted name (localName). A listing from a mount no
// longer held as m, its generation included, is dropped. A listing over the
// mount's limits, or one its aliases make ambiguous, is refused whole and
// stages nothing. The journal hears counts, never the remote's words.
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
	set, err := readMountSettings(m.Prefix, mount.Config)
	if err != nil {
		b.refuseListing(m.Prefix, fmt.Sprintf("mount %s's listing is refused: %v", m.Prefix, err))
		return
	}
	if len(entries) > set.rows {
		b.refuseListing(m.Prefix, fmt.Sprintf("mount %s's listing is refused: %d records, over its %s %d", m.Prefix, len(entries), MountMaxRowsKey, set.rows))
		return
	}
	longName, longDescr := 0, 0
	for _, e := range entries {
		if len(e.Name) > protocol.MaxName {
			longName++
		}
		if len(e.Descr) > set.descr {
			longDescr++
		}
	}
	if longName > 0 || longDescr > 0 {
		b.refuseListing(m.Prefix, fmt.Sprintf("mount %s's listing is refused: %d names over %d characters, %d descriptions over its %s %d", m.Prefix, longName, protocol.MaxName, longDescr, MountMaxDescrKey, set.descr))
		return
	}
	type shown struct {
		local string
		e     ports.Listed
	}
	var show []shown
	twice := map[string]int{}
	skipped := map[string]int{}
	hidden, unread := 0, 0
	for _, e := range entries {
		if !mountedKind(e.Kind) {
			skipped[e.Kind]++
			continue
		}
		local, err := mountedName(m.Prefix, e, set.aliases)
		switch {
		case errors.Is(err, errTooLong):
			hidden++
			continue
		case err != nil:
			unread++
			continue
		}
		show = append(show, shown{local, e})
		twice[local]++
	}
	collide := 0
	for _, n := range twice {
		if n > 1 {
			collide += n
		}
	}
	if collide > 0 {
		b.refuseListing(m.Prefix, fmt.Sprintf("mount %s's listing is refused: %d remote records would share local names; its %s collide", m.Prefix, collide, MountAliasesKey))
		return
	}
	have, fresh := 0, 0
	for name := range b.records {
		if mountPrefix(name) == m.Prefix {
			have++
		}
	}
	for _, s := range show {
		if _, exists := b.records[s.local]; !exists {
			fresh++
		}
	}
	if have+fresh > set.records {
		b.refuseListing(m.Prefix, fmt.Sprintf("mount %s's listing is refused: %d mounted records and %d new, over its %s %d", m.Prefix, have, fresh, MountMaxRecordsKey, set.records))
		return
	}
	origin, _ := json.Marshal(mountedConfig{Origin: mountOrigin(mount.Addr)})
	listed := map[string]int{}
	for _, s := range show {
		listed[s.local] = max(s.e.Readers, 0)
		if _, exists := b.records[s.local]; !exists {
			b.setRecord(s.local, protocol.Record{Name: s.local, Kind: s.e.Kind, Owner: mount.Owner, Descr: s.e.Descr, Config: origin, Full: protocol.OverflowStrict, At: time.Now()})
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
	b.sayMount(m.Prefix, listingLines(m.Prefix, fresh, skipped, hidden, unread))
}

// refuseListing drops a mount's listing, so its records show no readers, and
// says why once.
func (b *Bus) refuseListing(prefix, line string) {
	delete(b.listed, prefix)
	b.sayMount(prefix, []string{line})
}

// listingLines is what a stored listing tells the journal: what it created
// and what it does not show, one line per reason. A kind is named only if it
// is one this bus knows.
func listingLines(prefix string, fresh int, skipped map[string]int, hidden, unread int) []string {
	var lines []string
	if fresh > 0 {
		lines = append(lines, fmt.Sprintf("mount %s created %d mounted records", prefix, fresh))
	}
	known := 0
	for _, kind := range protocol.Kinds {
		if n := skipped[kind]; n > 0 {
			lines = append(lines, fmt.Sprintf("mount %s does not show %d remote %s records: a mount shows agents and queues only", prefix, n, kind))
			known += n
		}
	}
	other := -known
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
	return lines
}

// sayMount journals each of a mount's lines once, until a listing no longer
// says it.
func (b *Bus) sayMount(prefix string, lines []string) {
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

// syncMounted keeps every mounted record bound to its mount: owned by the
// mount's current Owner, and from its current origin. A mount deleted, or
// pointed at another remote, takes its records and their grants with it,
// never left for a later mount to inherit; a new pin or token keeps them.
// Each wipe is one journal line of counts. Caller holds b.mu; it commits
// what it changes.
func (b *Bus) syncMounted() {
	type tally struct{ records, grants int }
	gone, moved := map[string]*tally{}, map[string]*tally{}
	var drop []string
	for name, r := range b.records {
		prefix := mountPrefix(name)
		if prefix == "" {
			continue
		}
		mount, ok := b.records[mountTemplate+"/"+prefix]
		var t map[string]*tally
		switch {
		case !ok:
			t = gone
		case recordOrigin(r) != mountOrigin(mount.Addr):
			t = moved
		case r.Owner != mount.Owner:
			r.Owner = mount.Owner
			b.setRecord(name, r)
			continue
		default:
			continue
		}
		if t[prefix] == nil {
			t[prefix] = &tally{}
		}
		t[prefix].records++
		t[prefix].grants += len(r.Allow)
		drop = append(drop, name)
	}
	for _, name := range drop {
		b.forgetName(name)
	}
	if err := b.commit(); err != nil {
		b.report(ports.Warning, "mounted records were not brought in line with their mounts: %v", err)
		return
	}
	for prefix, t := range gone {
		b.report(ports.Warning, "mount %s is gone: removed %d mounted records and %d grants", prefix, t.records, t.grants)
	}
	for prefix, t := range moved {
		b.report(ports.Warning, "mount %s points at another remote: removed %d mounted records and %d grants", prefix, t.records, t.grants)
	}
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
