package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"

	"github.com/parf/ai-agent-bus/internal/envfile"
	"github.com/parf/ai-agent-bus/internal/ports"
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
// without a realm. An Agent's #mount/… is an ordinary agent, and a mounted
// name such as g:mount/x, a remote queue shown here, is never a mount.
func isMount(name string) bool {
	n, err := protocol.ParseName(name)
	return err == nil && !n.Agent && n.Mount == "" && n.Template == mountTemplate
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

// mountReadRefusal is what a caller who may not read a mount's private values
// is told: the daemon-Owner rule, never the record's Owner or Maintainers.
func mountReadRefusal(name, what string) error {
	return fmt.Errorf("%w: %s is a mount, and only the daemon Owner reads its %s", ErrPrivate, name, what)
}

// MountProtocol is a mount record's protocol: the remote is another bus.
const MountProtocol = "agent-bus"

// The mount rules hold on every write and never at startup: a stored record
// that breaks one loads as it is, with a warning, and is no valid mount
// (Bus.Restore). Each write path checks what it writes: register and manage
// the shape, configure the Configuration, secret the Secret, an import all
// three (validMount).

// mountShape checks that a mount is a service record with protocol agent-bus,
// so no other kind's paths, such as a pubsub's subscribers, reach one.
func mountShape(r protocol.Record) error {
	if !isMount(r.Name) {
		return nil
	}
	if r.Kind != protocol.KindService || r.Proto != MountProtocol {
		return fmt.Errorf("%w: %s is a mount, which is a service with protocol %s", ErrKind, r.Name, MountProtocol)
	}
	return nil
}

// validMount is every mount rule at once, for an import and for the warning
// a stored record gets at startup.
func validMount(r protocol.Record) error {
	if !isMount(r.Name) {
		return nil
	}
	if err := mountShape(r); err != nil {
		return err
	}
	if r.Secret != "" {
		if err := mountSecret(r.Name, r.Secret); err != nil {
			return err
		}
	}
	return mountConfig(r.Name, r.Config)
}

// MountTokenKey is the one key a mount's Secret holds: the remote user's
// token, which the mount sends as that user. It is never AGENT_BUS_TOKEN, the
// bus's own name for a credential, so nothing reads one as the other.
const MountTokenKey = "MOUNT_TOKEN"

// mountSecret checks a mount's Secret: MOUNT_TOKEN, with a value, and no other
// key. A key is refused by its name; no value is ever repeated.
func mountSecret(name, secret string) error {
	vars, err := envfile.Parse([]byte(secret))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrEnv, err)
	}
	token := ""
	for _, v := range vars {
		if v.Key != MountTokenKey {
			return fmt.Errorf("%w: %s's secret holds %s alone, and not %s", ErrEnv, name, MountTokenKey, v.Key)
		}
		// A later duplicate is the one applied (envfile.Var).
		token = v.Value
	}
	if token == "" {
		return fmt.Errorf("%w: %s's secret needs %s with a value", ErrEnv, name, MountTokenKey)
	}
	return nil
}

// mountConfig refuses a mount's Configuration that names MOUNT_TOKEN, in any
// case and at any depth: the token is the Secret's alone, so a copy in the
// configuration is refused by its name rather than stored. One it cannot read
// is refused too, never passed.
func mountConfig(name string, cfg json.RawMessage) error {
	if len(cfg) == 0 {
		return nil
	}
	found, err := namesToken(cfg)
	if err != nil {
		return fmt.Errorf("%w: %s's configuration cannot be read for %s", ErrConfig, name, MountTokenKey)
	}
	if found {
		return fmt.Errorf("%w: %s's configuration names %s, which is its secret's alone", ErrConfig, name, MountTokenKey)
	}
	if _, err := readMountSettings(strings.TrimPrefix(name, mountTemplate+"/"), cfg); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrConfig, name, err)
	}
	return nil
}

// namesToken reads the JSON token by token, so it sees every member's name:
// one a decoded object would collapse into a later duplicate, and one beside
// a number too large for a float, which UseNumber keeps as text.
func namesToken(cfg []byte) (bool, error) {
	d := json.NewDecoder(bytes.NewReader(cfg))
	d.UseNumber()
	// One state per open container: 'k' an object whose next token is a
	// member's name, 'v' one whose next token is its value, 'a' an array.
	var open []byte
	for {
		t, err := d.Token()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		top := len(open) - 1
		if t == json.Delim('}') || t == json.Delim(']') {
			open = open[:top]
			continue
		}
		if top >= 0 && open[top] == 'k' {
			if name, _ := t.(string); strings.EqualFold(name, MountTokenKey) {
				return true, nil
			}
			open[top] = 'v'
			continue
		}
		if top >= 0 && open[top] == 'v' {
			open[top] = 'k'
		}
		switch t {
		case json.Delim('{'):
			open = append(open, 'k')
		case json.Delim('['):
			open = append(open, 'a')
		}
	}
}

// warnInvalidMounts names, once each, every stored mount that breaks a mount
// rule. Startup never refuses one: it loads as it is and is no valid mount,
// and whatever uses a mount checks it again. Caller holds b.mu.
func (b *Bus) warnInvalidMounts() {
	names := make([]string, 0)
	for name := range b.records {
		if isMount(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if err := validMount(b.records[name]); err != nil {
			b.report(ports.Warning, "stored record %s is not a valid mount: %v", name, err)
			b.refusedMount(name, err)
		}
	}
}

// MountPinKey is where a mount's Configuration holds the remote's pinned
// certificate fingerprint, sha256:<hex> as `agent-bus token --fingerprint`
// prints it. Without one, the system's roots decide.
const MountPinKey = "pin"

// Upstream binds where the daemon's mounts are held, and holds the usable
// ones at once.
func (b *Bus) Upstream(u ports.Upstream) {
	b.mu.Lock()
	defer b.unlock()
	b.upstream = u
	b.holdMounts()
}

// holdMounts tells the upstream which mounts to hold: every usable one, in
// name order, and nothing else. A mount is checked against every rule again
// here, because a stored one may predate a rule: one that breaks any is never
// held, and the journal names it and the rule once for each new reason.
// Caller holds b.mu; the upstream never calls back.
func (b *Bus) holdMounts() {
	if b.upstream == nil {
		return
	}
	var names []string
	for name := range b.records {
		if isMount(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	held, refused := []ports.Mount{}, map[string]bool{}
	for _, name := range names {
		r := b.records[name]
		// Live as every other record is: its own status active and its
		// Owner an active User (status.go). A suspended Owner's mount closes.
		if !b.live(r) {
			continue
		}
		m, ok, err := mountUse(r)
		if err != nil {
			refused[name] = true
			if b.mountRefused[name] != err.Error() {
				b.report(ports.Warning, "%s is not used as a mount: %v", name, err)
				b.refusedMount(name, err)
			}
			continue
		}
		if ok {
			held = append(held, m)
		}
	}
	for name := range b.mountRefused {
		if !refused[name] {
			delete(b.mountRefused, name)
		}
	}
	// A mount no longer held, or held as another, keeps no listing: the
	// next fetch is its first.
	now := make(map[string]ports.Mount, len(held))
	for _, m := range held {
		now[m.Prefix] = m
	}
	for prefix, m := range b.held {
		if now[prefix] != m {
			delete(b.listed, prefix)
			delete(b.mountSaid, prefix)
		}
	}
	b.held = now
	b.upstream.Hold(held)
}

func (b *Bus) refusedMount(name string, err error) {
	if b.mountRefused == nil {
		b.mountRefused = map[string]string{}
	}
	b.mountRefused[name] = err.Error()
}

// mountURL is the rule for a mount's address: an https:// URL naming a host,
// with no user, query or fragment, so the token goes over TLS to that host
// and nowhere else. The error never repeats the address, whose user part
// could be a password. The host is ASCII: net/http converts an
// internationalized one before it dials, so the one host:port the upstream
// allows would never be the one it is asked for; it is written as the
// transport dials it, xn--… (IDNA).
func mountURL(addr string) error {
	u, err := url.Parse(addr)
	switch {
	case err != nil || u.Opaque != "":
		return errors.New("is not a URL")
	case u.Scheme != "https":
		return errors.New("is not https://, and a mount's token goes over TLS only")
	case u.Hostname() == "":
		return errors.New("names no host")
	case u.User != nil:
		return errors.New("carries a user, and a mount's only credential is its token")
	case strings.ContainsAny(addr, "?#"):
		return errors.New("carries a query or fragment")
	case !asciiOnly(u.Hostname()):
		return errors.New("names a host that is not ASCII: write the host in ASCII (xn--…)")
	case strings.Contains(u.Hostname(), "%"):
		return errors.New("names a scoped IPv6 address: write it without its %zone")
	}
	return nil
}

func asciiOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// mountUse is what holding a mount takes from its record: every mount rule,
// then a name whose instance is a usable prefix with no realm, an address
// mountURL allows, a pin that is a string if there is one, and the token
// from the Secret alone. A mount with no Secret yet is not held, and is no
// error.
func mountUse(r protocol.Record) (ports.Mount, bool, error) {
	if err := validMount(r); err != nil {
		return ports.Mount{}, false, err
	}
	n, err := protocol.ParseName(r.Name)
	if err != nil {
		return ports.Mount{}, false, err
	}
	if p, err := protocol.ParseName(protocol.AgentPrefix + n.Local + ":x"); n.Realm != "" || err != nil || p.Mount != n.Local {
		return ports.Mount{}, false, fmt.Errorf("%w: %s names no mount prefix; a mount is mount/<prefix>, with no realm", ErrKind, r.Name)
	}
	if err := mountURL(r.Addr); err != nil {
		return ports.Mount{}, false, fmt.Errorf("%w: %s's address %v", ErrKind, r.Name, err)
	}
	pin := ""
	if len(r.Config) > 0 {
		var cfg map[string]json.RawMessage
		if err := json.Unmarshal(r.Config, &cfg); err != nil {
			return ports.Mount{}, false, fmt.Errorf("%w: %s's configuration is not an object", ErrConfig, r.Name)
		}
		if raw, ok := cfg[MountPinKey]; ok {
			if err := json.Unmarshal(raw, &pin); err != nil {
				return ports.Mount{}, false, fmt.Errorf("%w: %s's %s is not a string", ErrConfig, r.Name, MountPinKey)
			}
		}
	}
	token := ""
	if r.Secret != "" {
		vars, err := envfile.Parse([]byte(r.Secret))
		if err != nil {
			return ports.Mount{}, false, fmt.Errorf("%w: %w", ErrEnv, err)
		}
		for _, v := range vars {
			token = v.Value // validMount: MOUNT_TOKEN is the only key; the last one applies
		}
	}
	if token == "" {
		return ports.Mount{}, false, nil
	}
	set, err := readMountSettings(n.Local, r.Config)
	if err != nil {
		return ports.Mount{}, false, fmt.Errorf("%w: %s: %v", ErrConfig, r.Name, err)
	}
	return ports.Mount{Prefix: n.Local, Addr: strings.TrimSuffix(r.Addr, "/"), Pin: pin, Token: token, Gen: r.ID, MaxBytes: set.bytes}, true, nil
}
