package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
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

// notACaller refuses a mounted name where a local caller is named: in an
// allow list, a group's members or a record's maintainers. A mounted name is
// a target and never a caller here: it has no local credential (mountedOnly),
// and a remote caller never reaches this bus
// (Plans/R1.0-Release/federation.md#one-way-first), so naming one would grant
// nothing and leave a reference no export could carry.
func notACaller(term string) error {
	if strings.Contains(term, ":") {
		return fmt.Errorf("%w: %s is a mounted name, a target and never a local caller, so it takes no grant, membership or maintenance", ErrBadName, term)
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
	MountMaxCallsKey   = "max_calls"         // calls waiting for an answer, ended ones within their wait included

	defaultMaxRows    = 1000
	defaultMaxDescr   = 1024
	defaultMaxRecords = 1000
	defaultMaxCalls   = 1000
)

// mountSettings is what a mount's Configuration says of its listing and
// its calls.
type mountSettings struct {
	aliases                            map[string]string // canonical remote name → local name
	reserved                           map[string]bool   // each alias's local name
	rows, descr, records, bytes, calls int               // bytes: 0 is the upstream's default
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
// Each alias's local name is reserved for it: no other remote name is ever
// shown there (mountedName).
func readMountSettings(prefix string, raw json.RawMessage) (mountSettings, error) {
	set := mountSettings{rows: defaultMaxRows, descr: defaultMaxDescr, records: defaultMaxRecords, calls: defaultMaxCalls}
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
	if set.calls, err = mountLimit(cfg, MountMaxCallsKey, defaultMaxCalls); err != nil {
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
	set.reserved = taken
	return set, nil
}

var (
	errTooLong  = errors.New("over the name limit with no alias")
	errUnread   = errors.New("not a name this mount can show")
	errReserved = errors.New("its local name is an alias's")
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
// alias, or the prefix and ":" before its own name, unless an alias reserves
// that name. An alias covers a remote name within the name limit whose
// mounted form is over it; a remote name over the limit is always hidden. The remote's word is checked: a name that does not parse, that
// is already mounted (no chaining), or whose spelling is not its kind's is
// not shown.
func mountedName(prefix string, e ports.Listed, set mountSettings) (string, error) {
	if len(e.Name) > protocol.MaxName {
		return "", errTooLong
	}
	n, err := protocol.ParseName(e.Name)
	if err != nil || n.Mount != "" || n.Agent != (e.Kind == protocol.KindAgent) {
		return "", errUnread
	}
	if local, aliased := set.aliases[n.String()]; aliased {
		return local, nil
	}
	n.Mount = prefix
	local := n.String()
	switch {
	case set.reserved[local]:
		return "", errReserved
	case len(local) > protocol.MaxName:
		return "", errTooLong
	}
	return local, nil
}

// mountedSource is the remote name a mount's settings show at a local name,
// or "" for none: mountedName read backwards, so a change of settings that
// changes it shows another remote record there.
func mountedSource(prefix, local string, set mountSettings) string {
	for remote, l := range set.aliases {
		if l == local {
			return remote
		}
	}
	n, err := protocol.ParseName(local)
	if err != nil || n.Mount != prefix {
		return ""
	}
	n.Mount = ""
	remote := n.String()
	if _, aliased := set.aliases[remote]; aliased {
		return ""
	}
	return remote
}

// mountOrigin is the remote a mount points at: its scheme, host and port,
// the port written even when it is the default. Another origin is another
// remote; a new pin or token is the same one (followMount).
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

// MountListed takes one fetch of a held mount's remote listing
// (ports.Upstream). Each remote agent and queue the mount's user may see gets
// its local record the first time it is listed, private and owned by the
// mount's Owner, so a new remote name opens nothing here by itself; and its reader count until the next fetch. This is the one
// path that creates a mounted name (localName). A listing from a mount no
// longer held as m, its generation included, is dropped. A listing over the
// mount's limits, or one that would show two remote records under one
// name, is refused whole and stages nothing; a remote name over the name
// limit is hidden and counted alone. The journal hears counts, never the remote's words.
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
	longDescr := 0
	for _, e := range entries {
		if len(e.Descr) > set.descr {
			longDescr++
		}
	}
	if longDescr > 0 {
		b.refuseListing(m.Prefix, fmt.Sprintf("mount %s's listing is refused: %d descriptions over its %s %d", m.Prefix, longDescr, MountMaxDescrKey, set.descr))
		return
	}
	type shown struct {
		local string
		e     ports.Listed
	}
	var show []shown
	twice := map[string]int{}
	skipped := map[string]int{}
	hidden, unread, reserved := 0, 0, 0
	for _, e := range entries {
		if !mountedKind(e.Kind) {
			skipped[e.Kind]++
			continue
		}
		local, err := mountedName(m.Prefix, e, set)
		switch {
		case errors.Is(err, errTooLong):
			hidden++
			continue
		case errors.Is(err, errReserved):
			reserved++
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
		b.refuseListing(m.Prefix, fmt.Sprintf("mount %s's listing is refused: %d remote records would share local names", m.Prefix, collide))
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
	listed := map[string]int{}
	for _, s := range show {
		listed[s.local] = max(s.e.Readers, 0)
		if _, exists := b.records[s.local]; !exists {
			b.setRecord(s.local, protocol.Record{Name: s.local, Kind: s.e.Kind, Owner: mount.Owner, Descr: s.e.Descr, Full: protocol.OverflowStrict, At: time.Now()})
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
	b.sayMount(m.Prefix, listingLines(m.Prefix, fresh, skipped, hidden, unread, reserved))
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
func listingLines(prefix string, fresh int, skipped map[string]int, hidden, unread, reserved int) []string {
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
	if reserved > 0 {
		lines = append(lines, fmt.Sprintf("mount %s refuses %d remote names its aliases reserve", prefix, reserved))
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

// followMounts stages, in the write that changes a mount, what the change
// means for the records the mount shows, so both commit or neither does
// (commitTransfer). A mount deleted, created anew or pointed at another
// remote takes its records and their grants with it; an alias change takes
// each record that would now show another remote record; a new Owner takes
// them over as a transfer would. A new pin or token changes none of them.
// It answers the journal lines of what it removed, to say once the write has
// committed, and an error that refuses the whole write. Caller holds b.mu.
func (b *Bus) followMounts() ([]string, error) {
	s := b.staging
	if s == nil {
		return nil, nil
	}
	var mounts []string
	for name := range s.records {
		if isMount(name) {
			mounts = append(mounts, name)
		}
	}
	sort.Strings(mounts)
	var lines []string
	for _, name := range mounts {
		line, err := b.followMount(name, s.records[name])
		if err != nil {
			return nil, err
		}
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines, nil
}

// followMount is followMounts for one mount, old its value before the write
// or nil.
func (b *Bus) followMount(name string, old *protocol.Record) (string, error) {
	prefix := strings.TrimPrefix(name, mountTemplate+"/")
	var children []string
	for local := range b.records {
		if mountPrefix(local) == prefix {
			children = append(children, local)
		}
	}
	if len(children) == 0 {
		return "", nil
	}
	sort.Strings(children)
	cur, exists := b.records[name]
	why := ""
	var wipe []string
	switch {
	case !exists:
		why, wipe = "is gone", children
	case old == nil || old.ID != cur.ID:
		why, wipe = "is created anew", children
	case mountOrigin(old.Addr) != mountOrigin(cur.Addr):
		why, wipe = "points at another remote", children
	case string(old.Config) != string(cur.Config):
		// Both were written through Configure, which reads them first.
		was, _ := readMountSettings(prefix, old.Config)
		now, err := readMountSettings(prefix, cur.Config)
		if err != nil {
			return "", fmt.Errorf("%w: %s: %v", ErrConfig, name, err)
		}
		for _, local := range children {
			if mountedSource(prefix, local, was) != mountedSource(prefix, local, now) {
				wipe = append(wipe, local)
			}
		}
		why = "changed its aliases"
	}
	grants := 0
	for _, local := range wipe {
		grants += len(b.records[local].Allow)
		b.forgetName(local)
	}
	if exists && old != nil && old.Owner != cur.Owner {
		if err := b.reownMounted(children, cur.Owner); err != nil {
			return "", err
		}
	}
	if len(wipe) == 0 {
		return "", nil
	}
	return fmt.Sprintf("mount %s %s: removed %d mounted records and %d grants", prefix, why, len(wipe), grants), nil
}

// reownMounted gives a mount's records to its new Owner as a transfer gives
// any record, all of them first and then the checks, so each is checked
// against the cohort the write leaves and never against one half moved: an
// agent leaves its old Owner's Personal cohort, and every record must still
// be valid under its new Owner, or the mount's write is refused whole. A
// mounted record has no credential to move (M2). Caller holds b.mu.
func (b *Bus) reownMounted(children []string, owner string) error {
	was := map[string]string{}
	for _, name := range children {
		r, kept := b.records[name]
		if !kept {
			continue
		}
		was[name], r.Owner = r.Owner, owner
		b.setRecord(name, r)
	}
	for _, name := range children {
		if prior, moved := was[name]; moved && b.records[name].Kind == protocol.KindAgent {
			b.leaveCohort(name, prior)
		}
	}
	for _, name := range children {
		if _, moved := was[name]; !moved {
			continue
		}
		if err := b.validatePersonal(b.records[name]); err != nil {
			return fmt.Errorf("%s cannot follow its mount to %s: %w", name, owner, err)
		}
	}
	return nil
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
