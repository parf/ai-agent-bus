package core

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// The reserved ACL role secrets reads a record's Secret and Configuration and
// writes nothing, the same on an agent, a service and a group
// (docs/02-access.md#acl, docs/constitution.md#-private-values).

// secretsFixture: alice owns all three kinds. bob holds secrets directly,
// carol through @devs, which nests @inner; dan is listed plain and, off the
// group, as dan(other); erin is a member of @plain, listed without the role.
func secretsFixture(t *testing.T) *Bus {
	t.Helper()
	b := New()
	b.SetDaemonOwner("admin@h")
	known(t, b, "alice@h", "bob@h", "carol@h", "dan@h", "erin@h")
	for _, g := range []struct {
		name    string
		members []string
	}{{"@inner", []string{"carol@h"}}, {"@devs", []string{"@inner"}}, {"@plain", []string{"erin@h"}}} {
		if err := b.SetGroup("alice@h", g.name, g.members); err != nil {
			t.Fatalf("group %s: %v", g.name, err)
		}
	}
	acl := []string{"bob@h(secrets)", "@devs(secrets)", "dan@h", "dan@h(other)", "@plain"}
	provision(t, b, nil,
		protocol.Record{Name: "db@h", Kind: protocol.KindService, Owner: "alice@h", Addr: "db:1", Proto: "pg"},
		protocol.Record{Name: "#bot@h", Kind: protocol.KindAgent, Owner: "alice@h", Full: protocol.OverflowStrict},
	)
	if err := b.SetGroup("alice@h", "@team", []string{"alice@h"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"db@h", "#bot@h", "@team"} {
		acl := acl
		if name == "@team" { // a group's ACL takes no application role
			acl = append(acl[:3:3], acl[4:]...)
		}
		if _, err := b.Manage("alice@h", Management{Name: name, Allow: &acl}); err != nil {
			t.Fatalf("%s ACL: %v", name, err)
		}
		if _, err := b.SetSecret(name, "alice@h", "K=v"); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Configure(name, "alice@h", json.RawMessage(`{"k":1}`)); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

var secretsKinds = []string{"db@h", "#bot@h", "@team"}

func TestSecretsRoleReadsOnEveryKind(t *testing.T) {
	b := secretsFixture(t)
	for _, name := range secretsKinds {
		for _, who := range []string{"bob@h", "carol@h"} {
			if got, err := b.Secret(name, who); err != nil || got != "K=v" {
				t.Errorf("%s reading %s's secret: %q, %v", who, name, got, err)
			}
			if got, err := b.Config(name, who); err != nil || string(got) != `{"k":1}` {
				t.Errorf("%s reading %s's configuration: %s, %v", who, name, got, err)
			}
			if name == "@team" {
				continue // a group's entry grants no sight of it: TestSecretsEntryOnAGroupGivesNoUse
			}
			if r, ok := b.Lookup(who, name); !ok || r.ConfigSHA == "" || r.SecretSHA == "" || r.Secret != "" || len(r.Config) != 0 {
				t.Errorf("%s is told %s as %+v; want both digests and no value", who, name, r)
			}
		}
	}
}

// A plain entry, another role, or a group listed without the role reads
// nothing, and the refusal is today's.
func TestSecretsRoleNeedsTheEntry(t *testing.T) {
	b := secretsFixture(t)
	for _, name := range secretsKinds {
		for _, who := range []string{"dan@h", "erin@h"} {
			if _, err := b.Secret(name, who); !errors.Is(err, ErrPrivate) {
				t.Errorf("%s read %s's secret without a secrets entry: %v", who, name, err)
			}
			if _, err := b.Config(name, who); !errors.Is(err, ErrPrivate) {
				t.Errorf("%s read %s's configuration without a secrets entry: %v", who, name, err)
			}
			if r, _ := b.Lookup(who, name); r.ConfigSHA != "" || r.SecretSHA != "" {
				t.Errorf("%s is told %s's digests", who, name)
			}
		}
	}
	// The role on one record gives nothing on another.
	provision(t, b, nil, protocol.Record{Name: "other@h", Kind: protocol.KindService, Owner: "alice@h", Addr: "o:1", Proto: "pg", Allow: []string{"bob@h"}})
	if _, err := b.SetSecret("other@h", "alice@h", "K=o"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Secret("other@h", "bob@h"); !errors.Is(err, ErrPrivate) {
		t.Errorf("bob's role on db@h read other@h: %v", err)
	}
}

// Every write stays the Owner's and Maintainers', refused as another's
// record, or on a group the holder cannot see, as no such name.
func TestSecretsRoleWritesNothing(t *testing.T) {
	b := secretsFixture(t)
	descr, bob := "x", protocol.MaintainerList{"bob@h"}
	allow := []string{"bob@h"}
	for _, name := range secretsKinds {
		manage := ErrNotOwner
		if name == "@team" {
			manage = ErrUnknown
		}
		for _, who := range []string{"bob@h", "carol@h"} {
			if _, err := b.SetSecret(name, who, "K=w"); !errors.Is(err, ErrNotOwner) {
				t.Errorf("%s writing %s's secret: %v", who, name, err)
			}
			if _, err := b.Configure(name, who, json.RawMessage(`{"k":2}`)); !errors.Is(err, ErrNotOwner) {
				t.Errorf("%s writing %s's configuration: %v", who, name, err)
			}
			for what, c := range map[string]Management{
				"ACL": {Name: name, Allow: &allow}, "Maintainers": {Name: name, Maintainers: &bob}, "description": {Name: name, Descr: &descr},
			} {
				if _, err := b.Manage(who, c); !errors.Is(err, manage) {
					t.Errorf("%s changing %s's %s: %v", who, name, what, err)
				}
			}
			// A group has no removal for anyone (it is retired by emptying).
			if name != "@team" {
				if err := b.Unregister(name, who); !errors.Is(err, ErrNotOwner) {
					t.Errorf("%s removing %s: %v", who, name, err)
				}
			}
		}
		if got, _ := b.Secret(name, "alice@h"); got != "K=v" {
			t.Errorf("%s's secret is now %q", name, got)
		}
	}
}

// On a group the ACL is its membership, and a secrets entry is no member:
// bob reads @team's private values but reaches nothing that allows @team.
func TestSecretsEntryOnAGroupIsNoMembership(t *testing.T) {
	b := secretsFixture(t)
	provision(t, b, nil, protocol.Record{Name: "q@h", Kind: protocol.KindService, Owner: "alice@h", Addr: "q:1", Proto: "pg", Allow: []string{"@team"}})
	b.mu.Lock()
	member, reach := b.member("bob@h", "@team"), b.may("bob@h", b.records["q@h"])
	b.mu.Unlock()
	if member || reach {
		t.Fatalf("bob(secrets) on @team counts as membership: member %v, reaches q@h %v", member, reach)
	}
	if _, err := b.Manage("alice@h", Management{Name: "@team", Allow: &[]string{"bob@h(other)"}}); err == nil {
		t.Error("a group's ACL took an application role")
	}
}

// Nor any use of the group itself: bob reads @team's Secret and
// Configuration and does not see the group, its members or its card.
func TestSecretsEntryOnAGroupGivesNoUse(t *testing.T) {
	b := secretsFixture(t)
	b.mu.Lock()
	may := b.may("bob@h", b.records["@team"])
	b.mu.Unlock()
	if may {
		t.Fatal("bob(secrets) on @team passes may() on the group")
	}
	if members := b.Groups("bob@h")["@team"]; len(members) != 0 {
		t.Fatalf("bob sees @team's members: %v", members)
	}
	if _, ok := b.Lookup("bob@h", "@team"); ok {
		t.Fatal("bob sees @team's card")
	}
	if got, err := b.Secret("@team", "bob@h"); err != nil || got != "K=v" {
		t.Fatalf("the control, bob reading @team's secret: %q, %v", got, err)
	}
	// dan, a plain member, still sees all of it.
	if members := b.Groups("dan@h")["@team"]; len(members) == 0 {
		t.Fatal("the control, a member, sees no members")
	}
}

// The role is AgentBus's: no agent declares it, and the wildcard and the
// runtime terms never hold it, on any kind.
func TestSecretsRoleIsReserved(t *testing.T) {
	b := secretsFixture(t)
	if _, err := b.Manage("alice@h", Management{Name: "#bot@h", Roles: &[]string{"reviewer", "secrets"}}); !errors.Is(err, ErrKind) {
		t.Errorf("an agent declaring secrets as an application role: %v", err)
	}
	if _, err := b.Manage("alice@h", Management{Name: "#bot@h", Roles: &[]string{"reviewer"}}); err != nil {
		t.Errorf("the control role was refused: %v", err)
	}
	for _, name := range secretsKinds {
		for _, term := range []string{"*(secrets)", "@owner(secrets)", "@agent(secrets)"} {
			_, err := b.Manage("alice@h", Management{Name: name, Allow: &[]string{term}})
			if !errors.Is(err, ErrBadName) || !strings.Contains(err.Error(), "secrets is held by") {
				t.Errorf("%s on %s: %v", term, name, err)
			}
		}
	}
}

// Today's check answers first: an Owner's or Maintainer's read never walks
// the fallback's group grants. The walk allocates (memberThrough's seen set),
// today's check does not, so an Owner's read allocating means the fallback
// was asked first.
func TestSecretsFallbackRunsOnlyAfterARefusal(t *testing.T) {
	b := secretsFixture(t)
	mia := protocol.MaintainerList{"erin@h"}
	if _, err := b.Manage("alice@h", Management{Name: "db@h", Maintainers: &mia}); err != nil {
		t.Fatal(err)
	}
	reads := func(who string) float64 {
		b.mu.Lock()
		defer b.mu.Unlock()
		r := b.records["db@h"]
		return testing.AllocsPerRun(20, func() {
			if !b.readsPrivate(who, r) {
				panic(who + " does not read db@h")
			}
		})
	}
	for _, who := range []string{"alice@h", "erin@h"} {
		if n := reads(who); n != 0 {
			t.Errorf("%s's read walked the fallback: %v allocations", who, n)
		}
	}
	// The control: carol reads only through @devs(secrets), so walks it.
	if n := reads("carol@h"); n == 0 {
		t.Fatal("the control, carol's read through @devs, allocated nothing")
	}
}

// A stored group keeps a secrets entry through a restart, still no member,
// and a stored application role on a group is a record this version could not
// have written.
func TestRestoredGroupKeepsItsSecretsEntry(t *testing.T) {
	group := func(term string) ports.Snapshot {
		return withUsers(ports.Snapshot{Clean: true, Records: []protocol.Record{
			{Name: "@team", Kind: protocol.KindGroup, Owner: "alice@h", Allow: []string{"alice@h", term}, Secret: "K=v"},
		}}, "alice@h", "bob@h")
	}
	b := New()
	if err := b.Restore(group("bob@h(secrets)")); err != nil {
		t.Fatalf("a stored secrets entry on a group was refused: %v", err)
	}
	if got, err := b.Secret("@team", "bob@h"); err != nil || got != "K=v" {
		t.Fatalf("bob after restore: %q, %v", got, err)
	}
	b.mu.Lock()
	member := b.member("bob@h", "@team")
	b.mu.Unlock()
	if member {
		t.Fatal("a restored secrets entry counts as membership")
	}
	assertRestoreRefused(t, New(), group("bob@h(other)"))
}

// An Administrator edits a Group's membership only: adding or dropping a
// (secrets) entry is the Group's managers' act. The members-only write
// keeps the entries, and the role's holder cannot write it either.
func TestGroupMembershipEditsKeepSecretsEntries(t *testing.T) {
	b := secretsFixture(t)
	b.mu.Lock()
	b.records[AdministratorsGroup] = protocol.Record{Name: AdministratorsGroup, Kind: protocol.KindGroup, Owner: "admin@h", Allow: []string{"admin@h", "erin@h"}}
	b.mu.Unlock()
	with := []string{"alice@h", "erin@h(secrets)"}
	if _, err := b.Manage("erin@h", Management{Name: "@team", Allow: &with}); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("an Administrator granted herself @team's secrets: %v", err)
	}
	if _, err := b.Secret("@team", "erin@h"); err == nil {
		t.Fatal("erin reads @team's secret")
	}
	plain := []string{"alice@h", "dan@h", "erin@h", "bob@h(secrets)", "@devs(secrets)"}
	if _, err := b.Manage("erin@h", Management{Name: "@team", Allow: &plain}); err != nil {
		t.Fatalf("the control, a membership-only edit, was refused: %v", err)
	}
	if err := b.SetGroup("alice@h", "@team", []string{"alice@h"}); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Secret("@team", "bob@h"); err != nil || got != "K=v" {
		t.Fatalf("a whole-membership write dropped bob's entry: %q, %v", got, err)
	}
	if err := b.SetGroup("bob@h", "@team", []string{"bob@h"}); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("the role's holder set @team's membership: %v", err)
	}
}

// A mount's private values are the daemon Owner's office alone; a
// (secrets) entry on one reads nothing.
func TestSecretsRoleReadsNoMount(t *testing.T) {
	b := mountBus(t)
	allow := []string{"ann(secrets)"}
	if _, err := b.Manage("boss", Management{Name: "mount/g", Allow: &allow}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Secret("mount/g", "ann"); !errors.Is(err, ErrPrivate) || !strings.Contains(err.Error(), "is a mount") {
		t.Fatalf("ann read the mount's token through (secrets): %v", err)
	}
	if _, err := b.Config("mount/g", "ann"); !errors.Is(err, ErrPrivate) || !strings.Contains(err.Error(), "is a mount") {
		t.Fatalf("ann read the mount's configuration through (secrets): %v", err)
	}
}

// Nor does the daemon's own #bus, whose setup is the daemon Owner's: a
// stored (secrets) entry there reads nothing.
func TestSecretsRoleReadsNoBusSetup(t *testing.T) {
	b, _ := busSetupFixture(t)
	if _, err := b.Configure(DaemonAgent, "owner@h", []byte(`{"realm":"short"}`)); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	r := b.records[DaemonAgent]
	r.Allow = []string{"alice@h(secrets)"}
	r.ParsedAllow, _ = protocol.CompileACL(r.Allow)
	b.records[DaemonAgent] = r
	b.mu.Unlock()
	if _, err := b.Config(DaemonAgent, "alice@h"); !errors.Is(err, ErrPrivate) {
		t.Fatalf("alice read the bus setup through (secrets): %v", err)
	}
	if r, _ := b.Lookup("alice@h", DaemonAgent); r.ConfigSHA != "" {
		t.Fatal("alice is told the bus setup's digest")
	}
	if cfg, err := b.Config(DaemonAgent, "owner@h"); err != nil || string(cfg) != `{"realm":"short"}` {
		t.Fatalf("the control, the daemon Owner: %s, %v", cfg, err)
	}
	// The daemon Owner's office reads the setup only, never a Secret.
	if _, err := b.Secret(DaemonAgent, "alice@h"); !errors.Is(err, ErrPrivate) {
		t.Fatalf("alice and #bus's secret: %v", err)
	}
	if _, err := b.Secret(DaemonAgent, "owner@h"); !errors.Is(err, ErrUnknown) {
		t.Fatalf("the daemon Owner and #bus's secret: %v", err)
	}
}

// A real store round trip keeps every grant and its limits: the readers
// read on every kind, and a group's entry is still no membership.
func TestSecretsRoleSurvivesASnapshot(t *testing.T) {
	saved := secretsFixture(t).Snapshot()
	b := New()
	if err := b.Restore(saved); err != nil {
		t.Fatal(err)
	}
	for _, name := range secretsKinds {
		for _, who := range []string{"bob@h", "carol@h"} {
			if got, err := b.Secret(name, who); err != nil || got != "K=v" {
				t.Errorf("%s reading %s's secret after restore: %q, %v", who, name, got, err)
			}
		}
		if _, err := b.Secret(name, "dan@h"); !errors.Is(err, ErrPrivate) {
			t.Errorf("dan reading %s's secret after restore: %v", name, err)
		}
	}
	b.mu.Lock()
	member := b.member("bob@h", "@team")
	b.mu.Unlock()
	if member {
		t.Fatal("a restored secrets entry counts as membership")
	}
}

// A forwarding hop is judged by the same membership: an agent's (secrets)
// entry on a group does not admit it into the group's distribution.
func TestSecretsEntryOnAGroupAdmitsNoForwarder(t *testing.T) {
	b := secretsFixture(t)
	acl := []string{"alice@h", "#bot@h(secrets)"}
	if _, err := b.Manage("alice@h", Management{Name: "@team", Allow: &acl}); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	admitted, control := b.admits(b.records["@team"], "#bot@h"), b.admits(b.records["@team"], "alice@h")
	b.mu.Unlock()
	if admitted || !control {
		t.Fatalf("admits #bot@h(secrets) %v, the member alice %v", admitted, control)
	}
	if got, err := b.Secret("@team", "#bot@h"); err != nil || got != "K=v" {
		t.Fatalf("the control, #bot reading @team's secret: %q, %v", got, err)
	}
}

// secrets is judged at the record that holds the entry and never rides the
// envelope: bob's message carries no role, so a forward to a record another
// Owner answers for still passes, as it did before the grant.
func TestSecretsRoleRidesNoEnvelope(t *testing.T) {
	b := secretsFixture(t)
	provision(t, b, nil,
		protocol.Record{Name: "#sink@h", Kind: protocol.KindAgent, Owner: "dan@h", Allow: []string{"#fwd@h"}, Full: protocol.OverflowStrict},
		protocol.Record{Name: "#fwd@h", Kind: protocol.KindAgent, Owner: "alice@h", Allow: []string{"bob@h(secrets)"}, Subs: []string{"#sink@h"}, Full: protocol.OverflowStrict},
	)
	if _, err := b.Send(protocol.Envelope{From: "bob@h", To: "#fwd@h", Body: "via"}); err != nil {
		t.Fatalf("a reader's forwarded send was refused: %v", err)
	}
	if e := next(t, b, "#sink@h"); e.Body != "via" || len(e.Roles) != 0 {
		t.Fatalf("the sink got %q with roles %v", e.Body, e.Roles)
	}
	if _, err := b.Send(protocol.Envelope{From: "bob@h", To: "#bot@h", Body: "direct"}); err != nil {
		t.Fatal(err)
	}
	if e := next(t, b, "#bot@h"); len(e.Roles) != 0 {
		t.Fatalf("#bot was told bob's roles %v", e.Roles)
	}
}

// A queue, topic or resource holds no private values, so a new (secrets)
// entry there is refused at save. One already stored is inert and stays: it
// does not block other edits of the list, and adds no second one.
func TestSecretsRoleRefusedWhereNothingIsPrivate(t *testing.T) {
	b := secretsFixture(t)
	for _, r := range []protocol.Record{
		{Name: "q@h", Kind: protocol.KindQueue, Owner: "alice@h"},
		{Name: "t@h", Kind: protocol.KindPubSub, Owner: "alice@h"},
		{Name: "n@h", Kind: protocol.KindResource, Owner: "alice@h", Resource: &protocol.Resource{URI: "md://n", Source: "#bot@h"}},
	} {
		r.Allow = []string{"bob@h(secrets)"}
		if _, err := b.Register(r); !errors.Is(err, ErrKind) {
			t.Errorf("a %s was registered with a secrets entry: %v", r.Kind, err)
		}
		r.Allow = []string{"bob@h"}
		if _, err := b.Register(r); err != nil {
			t.Fatalf("the control %s: %v", r.Kind, err)
		}
		if _, err := b.Manage("alice@h", Management{Name: r.Name, Add: &ListDelta{Allow: []string{"bob@h(secrets)"}}}); !errors.Is(err, ErrKind) {
			t.Errorf("a %s took a secrets entry: %v", r.Kind, err)
		}
	}
	snap := withUsers(ports.Snapshot{Clean: true, Records: []protocol.Record{
		{Name: "q@h", Kind: protocol.KindQueue, Owner: "alice@h", Allow: []string{"bob@h(secrets)"}},
	}}, "alice@h", "bob@h", "carol@h")
	b = New()
	if err := b.Restore(snap); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Manage("alice@h", Management{Name: "q@h", AddToSet: &ListDelta{Allow: []string{"carol@h"}}}); err != nil {
		t.Fatalf("a stored inert entry blocked an edit: %v", err)
	}
	if _, err := b.Manage("alice@h", Management{Name: "q@h", Add: &ListDelta{Allow: []string{"carol@h(secrets)"}}}); !errors.Is(err, ErrKind) {
		t.Fatalf("a second secrets entry was taken beside the stored one: %v", err)
	}
}

// A grant naming secrets beside an application role still carries that role
// on the message and still reads.
func TestSecretsRoleLeavesItsSiblingRoles(t *testing.T) {
	b := secretsFixture(t)
	acl := []string{"bob@h(deploy,secrets)"}
	if _, err := b.Manage("alice@h", Management{Name: "#bot@h", Allow: &acl}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Send(protocol.Envelope{From: "bob@h", To: "#bot@h", Body: "x"}); err != nil {
		t.Fatal(err)
	}
	if e := next(t, b, "#bot@h"); len(e.Roles) != 1 || e.Roles[0] != "deploy" {
		t.Fatalf("#bot was told roles %v; want [deploy]", e.Roles)
	}
	if got, err := b.Secret("#bot@h", "bob@h"); err != nil || got != "K=v" {
		t.Fatalf("bob(deploy,secrets) reading: %q, %v", got, err)
	}
}

// Before 1.1.20 secrets was an application role like any other. A store
// written then restores by today's rules, with no shim: a plain entry now
// reads, and a queue's or topic's is kept and reads nothing; an agent's
// declared role and the wildcard and runtime holders refuse the store.
func TestRestoredSecretsRoleShapes(t *testing.T) {
	snap := func(r protocol.Record) ports.Snapshot {
		return withUsers(ports.Snapshot{Clean: true, Records: []protocol.Record{r}}, "alice@h", "bob@h")
	}
	b := New()
	if err := b.Restore(snap(protocol.Record{Name: "db@h", Kind: protocol.KindService, Owner: "alice@h", Addr: "db:1", Proto: "pg", Allow: []string{"bob@h(secrets)"}, Secret: "K=v"})); err != nil {
		t.Fatalf("a stored bob(secrets) was refused: %v", err)
	}
	if got, err := b.Secret("db@h", "bob@h"); err != nil || got != "K=v" {
		t.Fatalf("bob after restore: %q, %v", got, err)
	}
	for _, kind := range []string{protocol.KindQueue, protocol.KindPubSub} {
		b := New()
		if err := b.Restore(snap(protocol.Record{Name: "x@h", Kind: kind, Owner: "alice@h", Allow: []string{"bob@h(secrets)"}})); err != nil {
			t.Errorf("a stored %s with a secrets entry was refused: %v", kind, err)
		}
	}
	for what, r := range map[string]protocol.Record{
		"Roles:[secrets]": {Name: "#bot@h", Kind: protocol.KindAgent, Owner: "alice@h", Roles: []string{"secrets"}, Full: protocol.OverflowStrict},
		"*(secrets)":      {Name: "db@h", Kind: protocol.KindService, Owner: "alice@h", Addr: "db:1", Proto: "pg", Allow: []string{"*(secrets)"}},
		"@owner(secrets)": {Name: "db@h", Kind: protocol.KindService, Owner: "alice@h", Addr: "db:1", Proto: "pg", Allow: []string{"@owner(secrets)"}},
		"@agent(secrets)": {Name: "#bot@h", Kind: protocol.KindAgent, Owner: "alice@h", Allow: []string{"@agent(secrets)"}, Full: protocol.OverflowStrict},
	} {
		if err := ValidateSnapshot(snap(r)); err == nil || !strings.Contains(err.Error(), "secrets") {
			t.Errorf("ValidateSnapshot on a stored %s: %v", what, err)
		}
		t.Run(what, func(t *testing.T) { assertRestoreRefused(t, New(), snap(r)) })
		// The same record with an application role in place of secrets
		// restores: the refusal is the reserved role's.
		r.Roles, r.Allow = renamed(r.Roles), renamed(r.Allow)
		if err := New().Restore(snap(r)); err != nil {
			t.Errorf("the control for %s: %v", what, err)
		}
	}
}

// renamed is a list with secrets spelled as an application role.
func renamed(list []string) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = strings.Replace(strings.Replace(s, "(secrets)", "(reviewer)", 1), "*(", "bob@h(", 1)
		out[i] = strings.Replace(strings.Replace(out[i], "@owner(", "bob@h(", 1), "@agent(", "bob@h(", 1)
		if s == "secrets" {
			out[i] = "reviewer"
		}
	}
	return out
}

// /groups keeps its one list per group, members then readers, and a client
// that writes that list back whole is told a reader is no member; the split
// list writes back and keeps the readers.
func TestGroupsListsReadersAfterMembers(t *testing.T) {
	b := secretsFixture(t)
	// Stored with a reader first, as an ACL edit may leave it.
	acl := []string{"bob@h(secrets)", "alice@h", "dan@h", "@devs(secrets)"}
	if _, err := b.Manage("alice@h", Management{Name: "@team", Allow: &acl}); err != nil {
		t.Fatal(err)
	}
	got := b.Groups("alice@h")["@team"]
	if want := []string{"alice@h", "dan@h", "bob@h(secrets)", "@devs(secrets)"}; !slices.Equal(got, want) {
		t.Fatalf("/groups says %v; want %v", got, want)
	}
	err := b.SetGroup("alice@h", "@team", got)
	if !errors.Is(err, ErrBadName) || !strings.Contains(err.Error(), "reader, not a member") {
		t.Fatalf("a reader written as a member: %v", err)
	}
	parsed, _ := protocol.CompileACL(got)
	members, _ := protocol.SplitReaders(got, parsed)
	if err := b.SetGroup("alice@h", "@team", members); err != nil {
		t.Fatalf("the split membership: %v", err)
	}
	if again := b.Groups("alice@h")["@team"]; !slices.Equal(again, []string{"alice@h", "dan@h", "@devs(secrets)", "bob@h(secrets)"}) {
		t.Fatalf("the write back left %v", again)
	}
}

// On a Group a bare name is a member: an Administrator's removal of dan, who
// is also a reader, drops the member and leaves the reader; a decorated
// removal by a manager drops only the reader. Unregistering a name still
// drops every term for it.
func TestGroupRemovalOfAMemberLeavesTheReader(t *testing.T) {
	b := secretsFixture(t)
	b.mu.Lock()
	b.records[AdministratorsGroup] = protocol.Record{Name: AdministratorsGroup, Kind: protocol.KindGroup, Owner: "admin@h", Allow: []string{"admin@h", "erin@h"}}
	b.mu.Unlock()
	acl := []string{"alice@h", "dan@h", "dan@h(secrets)"}
	if _, err := b.Manage("alice@h", Management{Name: "@team", Allow: &acl}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Manage("erin@h", Management{Name: "@team", Remove: &ListDelta{Allow: []string{"dan@h"}}}); err != nil {
		t.Fatalf("an Administrator could not remove the member dan: %v", err)
	}
	if got := b.Groups("alice@h")["@team"]; !slices.Equal(got, []string{"alice@h", "dan@h(secrets)"}) {
		t.Fatalf("after removing the member: %v", got)
	}
	if got, err := b.Secret("@team", "dan@h"); err != nil || got != "K=v" {
		t.Fatalf("dan, still a reader: %q, %v", got, err)
	}
	if _, err := b.Manage("alice@h", Management{Name: "@team", Add: &ListDelta{Allow: []string{"dan@h"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Manage("alice@h", Management{Name: "@team", Remove: &ListDelta{Allow: []string{"dan@h(secrets)"}}}); err != nil {
		t.Fatal(err)
	}
	if got := b.Groups("alice@h")["@team"]; !slices.Equal(got, []string{"alice@h", "dan@h"}) {
		t.Fatalf("after removing the reader: %v", got)
	}
	b.mu.Lock()
	cleaned := dropACL([]string{"alice@h", "dan@h", "dan@h(secrets)"}, "dan@h")
	b.mu.Unlock()
	if !slices.Equal(cleaned, []string{"alice@h"}) {
		t.Fatalf("a name's cleanup left %v", cleaned)
	}
}
