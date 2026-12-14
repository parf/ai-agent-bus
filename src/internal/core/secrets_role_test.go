package core

import (
	"encoding/json"
	"errors"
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

// Every write stays the Owner's and Maintainers'.
func TestSecretsRoleWritesNothing(t *testing.T) {
	b := secretsFixture(t)
	descr, bob := "x", protocol.MaintainerList{"bob@h"}
	allow := []string{"bob@h"}
	for _, name := range secretsKinds {
		for _, who := range []string{"bob@h", "carol@h"} {
			if _, err := b.SetSecret(name, who, "K=w"); err == nil {
				t.Errorf("%s wrote %s's secret", who, name)
			}
			if _, err := b.Configure(name, who, json.RawMessage(`{"k":2}`)); err == nil {
				t.Errorf("%s wrote %s's configuration", who, name)
			}
			for what, c := range map[string]Management{
				"ACL": {Name: name, Allow: &allow}, "Maintainers": {Name: name, Maintainers: &bob}, "description": {Name: name, Descr: &descr},
			} {
				if _, err := b.Manage(who, c); err == nil {
					t.Errorf("%s changed %s's %s", who, name, what)
				}
			}
			if err := b.Unregister(name, who); err == nil {
				t.Errorf("%s removed %s", who, name)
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
// runtime terms never hold it.
func TestSecretsRoleIsReserved(t *testing.T) {
	b := secretsFixture(t)
	if _, err := b.Manage("alice@h", Management{Name: "#bot@h", Roles: &[]string{"reviewer", "secrets"}}); err == nil {
		t.Error("an agent declared secrets as an application role")
	}
	if _, err := b.Manage("alice@h", Management{Name: "#bot@h", Roles: &[]string{"reviewer"}}); err != nil {
		t.Errorf("the control role was refused: %v", err)
	}
	for _, term := range []string{"*(secrets)", "@owner(secrets)", "@agent(secrets)"} {
		_, err := b.Manage("alice@h", Management{Name: "#bot@h", Allow: &[]string{term}})
		if !errors.Is(err, ErrBadName) {
			t.Errorf("%s was saved: %v", term, err)
		}
	}
}

// Today's check answers first: an Owner's or Maintainer's read never asks
// the fallback, and a refused one does.
func TestSecretsFallbackRunsOnlyAfterARefusal(t *testing.T) {
	b := secretsFixture(t)
	mia := protocol.MaintainerList{"erin@h"}
	if _, err := b.Manage("alice@h", Management{Name: "db@h", Maintainers: &mia}); err != nil {
		t.Fatal(err)
	}
	count := func() int { b.mu.Lock(); defer b.mu.Unlock(); return b.roleReads }
	before := count()
	for _, who := range []string{"alice@h", "erin@h"} {
		if _, err := b.Secret("db@h", who); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Config("db@h", who); err != nil {
			t.Fatal(err)
		}
		b.Lookup(who, "db@h")
	}
	if n := count() - before; n != 0 {
		t.Fatalf("Owner and Maintainer reads consulted the fallback %d times", n)
	}
	if _, err := b.Secret("db@h", "bob@h"); err != nil {
		t.Fatal(err)
	}
	if count() == before {
		t.Fatal("bob's read did not reach the fallback")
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
	if _, err := b.Secret("mount/g", "ann"); !errors.Is(err, ErrPrivate) {
		t.Fatalf("ann read the mount's token through (secrets): %v", err)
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
