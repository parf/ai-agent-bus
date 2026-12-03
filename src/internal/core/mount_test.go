package core

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A2 (Plans/R1.0-Release/federation.md#the-mount-record, RD204): every write
// to mount/* needs the current daemon Owner. The record's own Owner, its
// Maintainers, an ordinary User and an Agent never decide.

const mountAddr = "https://remote.example:7777"

// mountBus is a bus whose daemon Owner boss holds mount/g, with users ann
// (ordinary), mia (a Maintainer of the mount) and nxt, and boss's agent
// #helper, which maintains the mount through @owner. Without the gate, mia
// and #helper would each manage it and write its private values.
func mountBus(t *testing.T) *Bus {
	t.Helper()
	b, _, _ := transferBus(t, "boss")
	for _, u := range []string{"ann", "mia", "nxt"} {
		if _, err := b.SetUser("boss", protocol.User{Name: u, Status: protocol.StatusActive}, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Register(protocol.Record{Name: "#helper", Owner: "boss"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Register(protocol.Record{Name: "mount/g", Owner: "boss", Kind: protocol.KindService, Addr: mountAddr, Proto: "agent-bus"}); err != nil {
		t.Fatal(err)
	}
	maint := protocol.MaintainerList{"mia", "@owner"}
	if _, err := b.Manage("boss", Management{Name: "mount/g", Maintainers: &maint}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetSecret("mount/g", "boss", "MOUNT_TOKEN=sentinel-one"); err != nil {
		t.Fatal(err)
	}
	return b
}

// mountWrites is every write a caller can attempt on an existing mount, by
// name: register (a refresh), configure, secret, allow, maintainers, transfer
// (to nxt) and unregister, in that order.
func mountWrites(b *Bus, caller, name string) []struct {
	verb string
	err  error
} {
	maint := protocol.MaintainerList{caller}
	allow := []string{"*"}
	owner := "nxt"
	writes := []struct {
		verb string
		do   func() error
	}{
		{"register", func() error {
			_, err := b.Register(protocol.Record{Name: name, Owner: caller, Kind: protocol.KindService, Addr: mountAddr, Proto: "agent-bus"})
			return err
		}},
		{"configure", func() error {
			_, err := b.Configure(name, caller, json.RawMessage(`{"pin":"sha256/x"}`))
			return err
		}},
		{"secret", func() error { _, err := b.SetSecret(name, caller, "MOUNT_TOKEN=sentinel-two"); return err }},
		{"allow", func() error { _, err := b.Manage(caller, Management{Name: name, Allow: &allow}); return err }},
		{"maintainers", func() error { _, err := b.Manage(caller, Management{Name: name, Maintainers: &maint}); return err }},
		{"transfer", func() error { _, err := b.Manage(caller, Management{Name: name, Owner: &owner}); return err }},
		{"unregister", func() error { return b.Unregister(name, caller) }},
	}
	out := make([]struct {
		verb string
		err  error
	}, len(writes))
	for i, w := range writes {
		out[i].verb, out[i].err = w.verb, w.do()
	}
	return out
}

func mountRecord(b *Bus, name string) (protocol.Record, bool) {
	b.mu.Lock()
	defer b.unlock()
	return b.record(name)
}

// refusedEverywhere asserts each write by caller is refused for want of
// authority and leaves the mount exactly as it was.
func refusedEverywhere(t *testing.T, b *Bus, caller, name string) {
	t.Helper()
	before, _ := mountRecord(b, name)
	for _, w := range mountWrites(b, caller, name) {
		if !errors.Is(w.err, ErrNotOwner) && !errors.Is(w.err, ErrUnknown) {
			t.Errorf("%s %s %s: %v, want a refusal for want of authority", caller, w.verb, name, w.err)
		}
		// A refusal that says why names the rule that decides, not the
		// record's Owner, who does not.
		if errors.Is(w.err, ErrNotOwner) && !strings.Contains(w.err.Error(), "only the daemon Owner changes one") {
			t.Errorf("%s %s %s is told %q, want the daemon-Owner rule", caller, w.verb, name, w.err)
		}
	}
	if after, ok := mountRecord(b, name); !ok || !reflect.DeepEqual(before, after) {
		t.Errorf("%s changed %s:\nbefore %+v\nafter  %+v", caller, name, before, after)
	}
}

func TestOnlyTheDaemonOwnerChangesAMount(t *testing.T) {
	b := mountBus(t)
	for _, caller := range []string{"ann", "mia", "#helper"} {
		refusedEverywhere(t, b, caller, "mount/g")
		// Nor does any of them create one.
		if _, err := b.Register(protocol.Record{Name: "mount/h", Owner: caller, Kind: protocol.KindService, Addr: mountAddr, Proto: "agent-bus"}); !errors.Is(err, ErrNotOwner) {
			t.Errorf("%s registers mount/h: %v, want %v", caller, err, ErrNotOwner)
		}
		if _, ok := mountRecord(b, "mount/h"); ok {
			t.Fatalf("%s created mount/h", caller)
		}
	}
	// The daemon Owner does every one of them.
	for _, w := range mountWrites(b, "boss", "mount/g") {
		if w.err != nil {
			t.Errorf("boss %s mount/g: %v", w.verb, w.err)
		}
	}
	if _, ok := mountRecord(b, "mount/g"); ok {
		t.Fatal("mount/g is still there after the daemon Owner unregistered it")
	}
}

// After a daemon-Owner transfer the former Owner, still the record's Owner,
// can no longer change a mount or read its token, and the new one can.
func TestAMountFollowsTheDaemonOwnerNotTheRecordOwner(t *testing.T) {
	b := mountBus(t)
	if _, err := b.TransferDaemonOwner("boss", "nxt"); err != nil {
		t.Fatal(err)
	}
	if r, _ := mountRecord(b, "mount/g"); r.Owner != "boss" {
		t.Fatalf("mount/g's Owner is %q; the case needs the former daemon Owner to still own it", r.Owner)
	}
	refusedEverywhere(t, b, "boss", "mount/g")
	if _, err := b.Secret("mount/g", "boss"); !errors.Is(err, ErrPrivate) || !strings.Contains(err.Error(), "only the daemon Owner reads its secret") {
		t.Errorf("the former daemon Owner reads the mount's token: %v, want the daemon-Owner rule", err)
	}
	if _, err := b.Config("mount/g", "boss"); !errors.Is(err, ErrPrivate) || !strings.Contains(err.Error(), "only the daemon Owner reads its configuration") {
		t.Errorf("the former daemon Owner reads the mount's configuration: %v, want the daemon-Owner rule", err)
	}
	if got, err := b.Secret("mount/g", "nxt"); err != nil || got != "MOUNT_TOKEN=sentinel-one" {
		t.Errorf("the daemon Owner reads the mount's secret: %v", err)
	}
	if r, ok := b.Lookup("boss", "mount/g"); !ok {
		t.Error("the former daemon Owner, still the record's Owner, no longer sees mount/g")
	} else if r.CanManage || r.CanTransfer {
		t.Errorf("mount/g tells its former daemon Owner it may manage %v or transfer %v", r.CanManage, r.CanTransfer)
	}
	for _, w := range mountWrites(b, "nxt", "mount/g") {
		if w.err != nil {
			t.Errorf("nxt %s mount/g: %v", w.verb, w.err)
		}
	}
}

// Configuring a missing mount creates nothing, for anybody, the daemon Owner
// included: a mount is registered, and the name stays free to register.
func TestConfiguringAMissingMountCreatesNothing(t *testing.T) {
	b := mountBus(t)
	for _, caller := range []string{"ann", "mia", "#helper", "boss"} {
		if _, err := b.Configure("mount/x", caller, json.RawMessage(`{"pin":"sha256/x"}`)); !errors.Is(err, ErrUnknown) {
			t.Errorf("%s configures a missing mount/x: %v, want %v", caller, err, ErrUnknown)
		}
		if r, ok := mountRecord(b, "mount/x"); ok {
			t.Fatalf("%s's configure created %+v", caller, r)
		}
	}
	if _, err := b.Register(protocol.Record{Name: "mount/x", Owner: "boss", Kind: protocol.KindService, Addr: mountAddr, Proto: "agent-bus"}); err != nil {
		t.Errorf("the daemon Owner registers mount/x after the attempts: %v", err)
	}
}

// A1 in part: a mount's Secret holds MOUNT_TOKEN, with a value, and nothing
// else; its Configuration never names the token. Each refusal names the key
// and never repeats a value, and leaves the mount as it was.
func TestAMountTokenIsItsSecretAlone(t *testing.T) {
	b := mountBus(t)
	const value = "sentinel-never-echoed"
	before, _ := mountRecord(b, "mount/g")
	for _, c := range []struct{ secret, names string }{
		{"MOUNT_TOKEN=", MountTokenKey},
		{"# a comment, and no key\n", MountTokenKey},
		{"OTHER=" + value, "OTHER"},
		{"MOUNT_TOKEN=" + value + "\nAGENT_BUS_TOKEN=" + value, "AGENT_BUS_TOKEN"},
		{"mount_token=" + value, "mount_token"},
		{"MOUNT_TOKEN=" + value + "\nMOUNT_TOKEN=", MountTokenKey},
	} {
		_, err := b.SetSecret("mount/g", "boss", c.secret)
		if !errors.Is(err, ErrEnv) || !strings.Contains(err.Error(), c.names) || strings.Contains(err.Error(), value) {
			t.Errorf("secret %q: %v, want %v naming %s and no value", c.secret, err, ErrEnv, c.names)
		}
	}
	for _, cfg := range []string{
		`{"MOUNT_TOKEN":"` + value + `"}`,
		`{"aliases":{"x":{"mount_token":"` + value + `"}}}`,
		`[{"x":[1,{"y":2}]},{"Mount_Token":1}]`,
		// A number no float holds: a decode into any reports an error,
		// which passed the configuration unread.
		`{"pin":1e400,"MOUNT_TOKEN":"` + value + `"}`,
		// A duplicate member that a decoded object collapses: the later
		// "a" would leave no MOUNT_TOKEN to find.
		`{"a":{"MOUNT_TOKEN":"` + value + `"},"a":{}}`,
	} {
		_, err := b.Configure("mount/g", "boss", json.RawMessage(cfg))
		if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), MountTokenKey) || strings.Contains(err.Error(), value) {
			t.Errorf("configuration %s: %v, want %v naming %s and no value", cfg, err, ErrConfig, MountTokenKey)
		}
	}
	if after, _ := mountRecord(b, "mount/g"); !reflect.DeepEqual(before, after) {
		t.Errorf("a refused write changed mount/g:\nbefore %+v\nafter  %+v", before, after)
	}
	// The token key is the mount's rule, not every record's: another
	// service's configuration and secret keep their own keys.
	if _, err := b.Register(protocol.Record{Name: "mail", Owner: "ann", Kind: protocol.KindService, Addr: "smtp://x", Proto: "smtp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Configure("mail", "ann", json.RawMessage(`{"MOUNT_TOKEN":"x"}`)); err != nil {
		t.Errorf("an ordinary service's configuration: %v", err)
	}
	if _, err := b.SetSecret("mail", "ann", "OTHER=x"); err != nil {
		t.Errorf("an ordinary service's secret: %v", err)
	}
	// And a good one is stored.
	if _, err := b.SetSecret("mount/g", "boss", "MOUNT_TOKEN=sentinel-three"); err != nil {
		t.Errorf("the token alone: %v", err)
	}
	if _, err := b.Configure("mount/g", "boss", json.RawMessage(`{"pin":"sha256/x","aliases":{"long":"g:x"}}`)); err != nil {
		t.Errorf("a pin and aliases: %v", err)
	}
	// The key is refused, not the word: as a value it names nothing.
	if _, err := b.Configure("mount/g", "boss", json.RawMessage(`{"note":["MOUNT_TOKEN",{"k":"MOUNT_TOKEN"}],"pin":"sha256/x"}`)); err != nil {
		t.Errorf("MOUNT_TOKEN as a value: %v", err)
	}
}

// M2: a mount is a service with protocol agent-bus, whoever writes it and
// however: no pubsub or queue sits at mount/*, so no other kind's path, such
// as a subscriber leaving a pubsub, reaches one.
func TestAMountIsAnAgentBusService(t *testing.T) {
	b := mountBus(t)
	for _, r := range []protocol.Record{
		{Name: "mount/p", Kind: protocol.KindPubSub},
		{Name: "mount/q", Kind: protocol.KindQueue},
		{Name: "mount/s", Kind: protocol.KindService, Addr: mountAddr, Proto: "https"},
	} {
		r.Owner = "boss"
		if _, err := b.Register(r); !errors.Is(err, ErrKind) {
			t.Errorf("the daemon Owner registers %s as a %s over %q: %v, want %v", r.Name, r.Kind, r.Proto, err, ErrKind)
		}
		if got, ok := mountRecord(b, r.Name); ok {
			t.Errorf("%s is stored as %+v", r.Name, got)
		}
	}
	before, _ := mountRecord(b, "mount/g")
	https := "https"
	if _, err := b.Manage("boss", Management{Name: "mount/g", Proto: &https}); !errors.Is(err, ErrKind) {
		t.Errorf("the daemon Owner sets mount/g's protocol to https: %v, want %v", err, ErrKind)
	}
	if after, _ := mountRecord(b, "mount/g"); !reflect.DeepEqual(before, after) {
		t.Errorf("a refused settings edit changed mount/g:\nbefore %+v\nafter  %+v", before, after)
	}
	// An import is a write too, held to every mount rule.
	for _, r := range []protocol.Record{
		{Name: "mount/p", Kind: protocol.KindPubSub, Owner: "boss"},
		{Name: "mount/t", Kind: protocol.KindService, Owner: "boss", Addr: mountAddr, Proto: MountProtocol, Secret: "OTHER=x"},
		{Name: "mount/u", Kind: protocol.KindService, Owner: "boss", Addr: mountAddr, Proto: MountProtocol, Config: json.RawMessage(`{"MOUNT_TOKEN":"x"}`)},
	} {
		if _, err := b.ImportRecords("boss", RecordBackup{Format: 1, Records: []protocol.Record{r}}, ImportChoices{DryRun: true}); err == nil || !strings.Contains(err.Error(), r.Name) {
			t.Errorf("import of %s: %v, want a refusal naming it", r.Name, err)
		}
	}
}

// M3: startup never refuses a stored mount over a mount rule. It loads as it
// is, and the journal names it and the rule once, never its token.
func TestAStoredMountThatBreaksTheRulesStillLoads(t *testing.T) {
	b := mountBus(t)
	for _, name := range []string{"mount/k", "mount/m"} {
		if _, err := b.Register(protocol.Record{Name: name, Owner: "boss", Kind: protocol.KindService, Addr: mountAddr, Proto: MountProtocol}); err != nil {
			t.Fatal(err)
		}
	}
	saved := b.Snapshot()
	const value = "sentinel-in-store"
	broken := map[string]string{"mount/g": "OTHER", "mount/k": MountTokenKey, "mount/m": MountProtocol}
	for i, r := range saved.Records {
		switch r.Name {
		case "mount/g":
			saved.Records[i].Secret = "OTHER=" + value
		case "mount/k":
			saved.Records[i].Config = json.RawMessage(`{"MOUNT_TOKEN":"` + value + `"}`)
		case "mount/m":
			saved.Records[i].Proto = "https"
		}
	}
	fresh, j := New(), &reports{}
	fresh.Journal(j)
	if err := fresh.Restore(saved); err != nil {
		t.Fatalf("a snapshot holding mounts that break the rules: %v", err)
	}
	for _, r := range saved.Records {
		if _, ok := broken[r.Name]; !ok {
			continue
		}
		got, ok := mountRecord(fresh, r.Name)
		if !ok || got.Secret != r.Secret || string(got.Config) != string(r.Config) || got.Proto != r.Proto {
			t.Errorf("%s did not load as stored: %+v", r.Name, got)
		}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	warned := map[string]int{}
	for _, line := range j.lines {
		if strings.Contains(line, value) {
			t.Errorf("the journal repeats a stored value: %q", line)
		}
		for name, rule := range broken {
			if strings.HasPrefix(line, "warning: stored record "+name+" is not a valid mount") && strings.Contains(line, rule) {
				warned[name]++
			}
		}
	}
	for name := range broken {
		if warned[name] != 1 {
			t.Errorf("%s warned %d times naming its rule, want once; journal: %q", name, warned[name], j.lines)
		}
	}
}

// A pubsub stored at mount/* before the shape rule loads as it is, so its
// Deliver-To list is reached by Subscribe. Taking a name off it, or asking
// on, is a write on a mount: an admitted recipient is refused, and the
// daemon Owner, also a recipient, leaves it.
func TestARestoredMountPubSubListIsTheDaemonOwnersAlone(t *testing.T) {
	b := mountBus(t)
	provision(t, b, nil, protocol.Record{Name: "mount/p", Kind: protocol.KindPubSub, Owner: "boss", Subs: []string{"ann", "boss"}})
	before, ok := mountRecord(b, "mount/p")
	if !ok || !reflect.DeepEqual(before.Subs, []string{"ann", "boss"}) {
		t.Fatalf("the restored pubsub is %+v", before)
	}
	for _, on := range []bool{false, true} {
		if _, err := b.Subscribe("ann", "mount/p", on); !errors.Is(err, ErrNotOwner) || !strings.Contains(err.Error(), "only the daemon Owner changes one") {
			t.Errorf("recipient ann subscribe %v on mount/p: %v, want the daemon-Owner rule", on, err)
		}
	}
	if after, _ := mountRecord(b, "mount/p"); !reflect.DeepEqual(before, after) {
		t.Errorf("a refused recipient changed mount/p:\nbefore %+v\nafter  %+v", before, after)
	}
	if _, err := b.Subscribe("boss", "mount/p", false); err != nil {
		t.Fatalf("the daemon Owner leaves mount/p: %v", err)
	}
	if after, _ := mountRecord(b, "mount/p"); !reflect.DeepEqual(after.Subs, []string{"ann"}) {
		t.Errorf("mount/p delivers to %v after the daemon Owner left, want [ann]", after.Subs)
	}
}
