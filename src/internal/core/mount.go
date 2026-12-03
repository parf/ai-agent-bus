package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
// without a realm. An Agent's #mount/… is an ordinary agent.
func isMount(name string) bool {
	n, err := protocol.ParseName(name)
	return err == nil && !n.Agent && n.Template == mountTemplate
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
		}
	}
}
