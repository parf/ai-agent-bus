package core

import (
	"context"
	"errors"
	"testing"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A record declared down holds its backlog, refuses new sends with its own
// answer and is listed with its state (Plans/R1.2/records.md#down-and-retired).
func statusFixture(t *testing.T) *Bus {
	t.Helper()
	return declaredFixture(t, protocol.StatusDown)
}

func declaredFixture(t *testing.T, state string) *Bus {
	t.Helper()
	b := New()
	b.SetDaemonOwner("admin@h")
	known(t, b, "alice@h", "maint@h", "reader@h", "stranger@h", "#caller@h")
	provision(t, b, nil, protocol.Record{Name: "jobs@h", Kind: protocol.KindQueue, Owner: "alice@h",
		Allow: []string{"reader@h", "#caller@h"}, Maintainers: protocol.MaintainerList{"maint@h"}, Full: protocol.OverflowStrict})
	if _, err := b.Send(protocol.Envelope{From: "#caller@h", To: "jobs@h", Body: "kept"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Manage("alice@h", Management{Name: "jobs@h", Status: ptr(state)}); err != nil {
		t.Fatal(err)
	}
	return b
}

// Down and retired are each their own answer, never no such name; a caller
// the ACL refuses is told that and not the state; and the name stays held.
func TestADeclaredRecordAnswersWithItsOwnState(t *testing.T) {
	for state, want := range map[string]error{protocol.StatusDown: ErrDown, protocol.StatusRetired: ErrRetired} {
		t.Run(state, func(t *testing.T) {
			b := declaredFixture(t, state)
			for _, who := range []string{"alice@h", "reader@h", "admin@h"} {
				if r, ok := b.Lookup(who, "jobs@h"); !ok || r.Status != state {
					t.Errorf("%s looked up %+v, %v; want it listed as %s", who, r.Status, ok, state)
				}
				listed := false
				for _, r := range b.List(who, "") {
					listed = listed || r.Name == "jobs@h" && r.Status == state
				}
				if !listed {
					t.Errorf("%s did not list the %s record", who, state)
				}
			}
			_, err := b.Send(protocol.Envelope{From: "#caller@h", To: "jobs@h", Body: "x"})
			if !errors.Is(err, want) || errors.Is(err, ErrUnknown) {
				t.Errorf("a send to a %s record: %v, want %v", state, err, want)
			}
			if _, err := b.Send(protocol.Envelope{From: "stranger@h", To: "jobs@h", Body: "x"}); !errors.Is(err, ErrNotAllow) {
				t.Errorf("a stranger sending to a %s record: %v, want the ACL's refusal", state, err)
			}
			if _, err := b.Manage("alice@h", Management{Name: "jobs@h", Descr: ptr("x")}); !errors.Is(err, want) {
				t.Errorf("a %s record took an edit other than its status: %v", state, err)
			}
			if _, err := b.Manage("alice@h", Management{Name: "jobs@h", Status: ptr(protocol.StatusActive), Descr: ptr("x")}); !errors.Is(err, want) {
				t.Errorf("a status edit carried another field: %v", err)
			}
			// Its name stays held, against its owner re-registering as against a stranger.
			if _, err := b.Register(protocol.Record{Name: "jobs@h", Kind: protocol.KindQueue, Owner: "alice@h"}); !errors.Is(err, ErrExists) {
				t.Errorf("a registration took a %s record's name: %v", state, err)
			}
			if _, err := b.Register(protocol.Record{Name: "jobs@h", Kind: protocol.KindQueue, Owner: "stranger@h"}); !errors.Is(err, ErrExists) {
				t.Errorf("a stranger registered over a %s record's name: %v", state, err)
			}
		})
	}
}

// Whoever manages the record brings it back, by a status edit, and what was
// queued when the state was declared is still there.
func TestWhoeverManagesARecordBringsItBack(t *testing.T) {
	for _, state := range []string{protocol.StatusDown, protocol.StatusRetired} {
		for _, back := range []string{"alice@h", "maint@h", "admin@h"} {
			b := declaredFixture(t, state)
			if _, err := b.Manage("reader@h", Management{Name: "jobs@h", Status: ptr(protocol.StatusActive)}); !errors.Is(err, ErrNotOwner) {
				t.Errorf("%s: a reader brought it back: %v", state, err)
			}
			if _, err := b.Manage("stranger@h", Management{Name: "jobs@h", Status: ptr(protocol.StatusActive)}); !errors.Is(err, ErrUnknown) {
				t.Errorf("%s: a stranger was told of it: %v", state, err)
			}
			if _, err := b.Manage(back, Management{Name: "jobs@h", Status: ptr(protocol.StatusActive)}); err != nil {
				t.Fatalf("%s: %s could not bring it back: %v", state, back, err)
			}
			r, ok := b.Lookup("reader@h", "jobs@h")
			if !ok || r.Queued != 1 || r.Status != protocol.StatusActive {
				t.Fatalf("%s: back by %s as %+v, %v; want it back with its work", state, back, r, ok)
			}
		}
	}
}

// A declared record refuses only what is new: whoever may use or manage it is
// served as for an active record — its backlog drained, its configuration,
// secret and management answered — and a stranger is told nothing
// (Plans/R1.2/records.md#down-and-retired).
func TestADeclaredRecordServesEverythingButANewSend(t *testing.T) {
	for _, state := range []string{protocol.StatusDown, protocol.StatusRetired} {
		t.Run(state, func(t *testing.T) {
			b := declaredFixture(t, state)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if e, err := b.ConsumeAs(ctx, "reader@h", "jobs@h", "", "", false, false); err != nil || e.Body != "kept" {
				t.Errorf("the backlog of a %s queue: %+v, %v", state, e, err)
			}
			if ok, err := b.Manages("alice@h", "maint@h", "jobs@h"); err != nil || !ok {
				t.Errorf("manages on a %s record: %v, %v", state, ok, err)
			}
			if _, err := b.Manages("stranger@h", "maint@h", "jobs@h"); !errors.Is(err, ErrUnknown) {
				t.Errorf("a stranger asked manages on a %s record: %v", state, err)
			}
			provision(t, b, nil, protocol.Record{Name: "#svc@h", Kind: protocol.KindAgent, Owner: "alice@h", Full: protocol.OverflowStrict})
			if _, err := b.Configure("#svc@h", "alice@h", []byte(`{"k":1}`)); err != nil {
				t.Fatal(err)
			}
			if _, err := b.SetSecret("#svc@h", "alice@h", "TOKEN=s3cret\n"); err != nil {
				t.Fatal(err)
			}
			if _, err := b.Manage("alice@h", Management{Name: "#svc@h", Status: ptr(state)}); err != nil {
				t.Fatal(err)
			}
			if cfg, err := b.Config("#svc@h", "alice@h"); err != nil || string(cfg) != `{"k":1}` {
				t.Errorf("a %s record's configuration: %s, %v", state, cfg, err)
			}
			if sec, err := b.Secret("#svc@h", "alice@h"); err != nil || sec != "TOKEN=s3cret\n" {
				t.Errorf("a %s record's secret: %q, %v", state, sec, err)
			}
			if _, err := b.Config("#svc@h", "stranger@h"); err == nil {
				t.Errorf("a stranger read a %s record's configuration", state)
			}
		})
	}
}

// A Group declared down or retired is listed among the groups; one inactive
// through its User is not (Plans/R1.2/records.md#down-and-retired).
func TestADeclaredGroupIsListed(t *testing.T) {
	b := New()
	b.SetDaemonOwner("admin@h")
	known(t, b, "alice@h")
	provision(t, b, nil, protocol.Record{Name: "@crew", Kind: protocol.KindGroup, Owner: "alice@h", Allow: []string{"alice@h"}})
	if _, err := b.Manage("alice@h", Management{Name: "@crew", Status: ptr(protocol.StatusDown)}); err != nil {
		t.Fatal(err)
	}
	if _, listed := b.Groups("alice@h")["@crew"]; !listed {
		t.Error("a down group is not listed")
	}
	if _, err := b.Manage("alice@h", Management{Name: "@crew", Status: ptr(protocol.StatusActive)}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetUserState("admin@h", "alice@h", protocol.StatusInactive); err != nil {
		t.Fatal(err)
	}
	if _, listed := b.Groups("admin@h")["@crew"]; listed {
		t.Error("a group inactive through its User is listed")
	}
}

// Retiring drops the name's credential in its own commit; going down keeps it.
func TestARetiredNameKeepsNoCredential(t *testing.T) {
	for state, kept := range map[string]bool{protocol.StatusDown: true, protocol.StatusRetired: false} {
		b := New()
		b.SetDaemonOwner("admin@h")
		known(t, b, "alice@h", "#svc@h")
		idx := newIndex()
		idx.held["#svc@h"] = mustPair(t, b, "#svc@h")
		b.BindCredentials(idx)
		if _, err := b.Manage(fixtureOwner, Management{Name: "#svc@h", Status: ptr(state)}); err != nil {
			t.Fatal(err)
		}
		if _, has := idx.held["#svc@h"]; has != kept {
			t.Errorf("%s: credential kept %v, want %v", state, has, kept)
		}
	}
}

// A retired name comes back as active by the same status edit, and its
// dropped credential stays dropped: coming back needs a new token.
func TestARetiredNameComesBackWithoutItsOldCredential(t *testing.T) {
	b := New()
	b.SetDaemonOwner("admin@h")
	known(t, b, "alice@h", "#svc@h")
	idx := newIndex()
	idx.held["#svc@h"] = mustPair(t, b, "#svc@h")
	b.BindCredentials(idx)
	for _, state := range []string{protocol.StatusRetired, protocol.StatusActive} {
		if _, err := b.Manage(fixtureOwner, Management{Name: "#svc@h", Status: ptr(state)}); err != nil {
			t.Fatalf("%s: %v", state, err)
		}
	}
	if r, ok := b.Lookup(fixtureOwner, "#svc@h"); !ok || r.Status != protocol.StatusActive {
		t.Fatalf("after reactivation: %+v %v", r, ok)
	}
	if _, has := idx.held["#svc@h"]; has {
		t.Error("reactivation restored the retired credential")
	}
}

// The read-only view shows a record that is not live to the actors its ACL
// admits and to the daemon Owner, and to nobody else.
func TestTheInactiveViewShowsWhomTheACLAdmitsAndTheOwner(t *testing.T) {
	b := statusFixture(t)
	has := func(who string) bool {
		for _, r := range b.Inactive(who) {
			if r.Name == "jobs@h" && r.Status == protocol.StatusDown {
				return true
			}
		}
		return false
	}
	for who, want := range map[string]bool{"alice@h": true, "maint@h": true, "reader@h": true, "admin@h": true, "stranger@h": false} {
		if got := has(who); got != want {
			t.Errorf("%s sees the down record: %v, want %v", who, got, want)
		}
	}
	// And an active record is not in it.
	for _, r := range b.Inactive("admin@h") {
		if r.Name == "alice@h" {
			t.Error("an active user's record is in the inactive view")
		}
	}
}

// An inactive caller is refused as suspended; an inactive target is unknown.
func TestAnInactiveCallerIsSuspendedAndAnInactiveTargetUnknown(t *testing.T) {
	b := New()
	b.SetDaemonOwner("admin@h")
	known(t, b, "alice@h", "bob@h")
	provision(t, b, nil, protocol.Record{Name: "#worker@h", Kind: protocol.KindAgent, Owner: "alice@h", Allow: []string{"*"}, Full: protocol.OverflowStrict})
	if _, err := b.SetUserState("admin@h", "alice@h", protocol.StatusInactive); err != nil {
		t.Fatal(err)
	}
	if err := b.Authenticate("alice@h"); !errors.Is(err, ErrInactive) {
		t.Errorf("an inactive user authenticated: %v", err)
	}
	if err := b.Authenticate("#worker@h"); !errors.Is(err, ErrInactive) {
		t.Errorf("an inactive user's agent authenticated: %v", err)
	}
	if _, err := b.Send(protocol.Envelope{From: "bob@h", To: "#worker@h"}); !errors.Is(err, ErrUnknown) {
		t.Errorf("a send to an inactive user's agent: %v", err)
	}
	// A User's own record takes its status from the User.
	if _, err := b.Manage("admin@h", Management{Name: "bob@h", Status: ptr(protocol.StatusDown)}); !errors.Is(err, ErrBadName) {
		t.Errorf("a user record took a status edit of its own: %v", err)
	}
	// The daemon Owner stays active.
	if _, err := b.SetUserState("admin@h", "admin@h", protocol.StatusInactive); !errors.Is(err, ErrNotOwner) {
		t.Errorf("the daemon owner was deactivated: %v", err)
	}
}

// An Administrator changes ordinary Users, never another Administrator; the
// daemon Owner changes either.
func TestWhoChangesAUsersStatus(t *testing.T) {
	b := New()
	b.SetDaemonOwner("admin@h")
	known(t, b, "ops@h", "peer@h", "plain@h")
	if err := b.SetGroup("admin@h", AdministratorsGroup, []string{"admin@h", "ops@h", "peer@h"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetUserState("ops@h", "plain@h", protocol.StatusInactive); err != nil {
		t.Fatalf("an Administrator could not deactivate an ordinary user: %v", err)
	}
	if _, err := b.SetUserState("ops@h", "plain@h", protocol.StatusActive); err != nil {
		t.Fatalf("an Administrator could not reactivate an ordinary user: %v", err)
	}
	if _, err := b.SetUserState("ops@h", "peer@h", protocol.StatusInactive); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("an Administrator changed another Administrator: %v", err)
	}
	if _, err := b.SetUserState("admin@h", "peer@h", protocol.StatusInactive); err != nil {
		t.Fatalf("the daemon Owner could not deactivate an Administrator: %v", err)
	}
	if _, err := b.SetUserState("admin@h", "peer@h", "banned"); !errors.Is(err, ErrProfile) {
		t.Fatalf("a banned state was accepted: %v", err)
	}
}

// A restored down record stays down: listed with its state, and in the view.
func TestARestoredDownRecordStaysDown(t *testing.T) {
	b := New()
	b.Restore(withUsers(ports.Snapshot{Clean: true, Records: []protocol.Record{
		{Name: "jobs@h", Kind: protocol.KindQueue, Owner: "owner@h", Status: protocol.StatusDown, Full: protocol.OverflowStrict},
	}}, "owner@h"))
	if err := b.EstablishDaemonOwner("owner@h"); err != nil {
		t.Fatal(err)
	}
	if r, ok := b.Lookup("owner@h", "jobs@h"); !ok || r.Status != protocol.StatusDown {
		t.Errorf("a restored down record reads %+v, %v", r.Status, ok)
	}
	if got := b.Inactive("owner@h"); len(got) != 1 || got[0].Name != "jobs@h" {
		t.Errorf("the restored inactive record is not in the view: %+v", got)
	}
	// A status that is neither is a record no write produced.
	rep := &reports{}
	c := New()
	c.Journal(rep)
	assertRestoreRefused(t, c, withUsers(ports.Snapshot{Clean: true, Records: []protocol.Record{
		{Name: "odd@h", Kind: protocol.KindQueue, Owner: "owner@h", Status: "paused", Full: protocol.OverflowStrict},
	}}, "owner@h"))
}
