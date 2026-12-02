package core

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

func restrictedFixture(t *testing.T, restored bool) *Bus {
	t.Helper()
	b := New()
	b.SetDaemonOwner("admin@h")
	for _, name := range []string{"alice@h", "maintainer@h", "outsider@h", "unrelated@h", "paused@h"} {
		if _, err := b.SetUser("admin@h", protocol.User{Name: name}, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.SetGroup("admin@h", "@support", []string{"maintainer@h"}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []protocol.Record{
		{Kind: protocol.KindAgent, Name: "#svc@h", Owner: "alice@h", Maintainers: protocol.MaintainerList{"@support"}},
		{Kind: protocol.KindAgent, Name: "#peer@h", Owner: "outsider@h"},
	} {
		if _, err := b.Register(r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Manage("alice@h", Management{Name: "#svc@h", Maintainers: ptr(protocol.MaintainerList{"@support"})}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetGroup("admin@h", "@readers", []string{"outsider@h"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetUserState("admin@h", "paused@h", "inactive"); err != nil {
		t.Fatal(err)
	}
	if restored {
		saved := b.Snapshot()
		b = New()
		if err := b.Restore(saved); err != nil {
			t.Fatal(err)
		}

	}
	return b
}

func TestEmptyACLRestrictsUseAndVisibilityOnNewAndRestoredRecords(t *testing.T) {
	for _, restored := range []bool{false, true} {
		label := "new"
		if restored {
			label = "restored"
		}
		t.Run(label, func(t *testing.T) {
			b := restrictedFixture(t, restored)
			for _, who := range []string{"alice@h", "maintainer@h", "#svc@h", "outsider@h", "#peer@h", "admin@h", "unrelated@h"} {
				t.Run(who, func(t *testing.T) {
					allowed := who == "alice@h" || who == "maintainer@h" || who == "#svc@h"
					r, visible := b.Lookup(who, "#svc@h")
					if visible != (allowed || who == "admin@h") {
						t.Fatalf("lookup visible=%v, want %v", visible, allowed || who == "admin@h")
					}
					if visible && len(r.Allow) != 0 {
						t.Fatal("empty ACL silently rewritten")
					}
					listed := false
					for _, r := range b.List(who, "") {
						if r.Name == "#svc@h" {
							listed = true
						}
					}
					if listed != (allowed || who == "admin@h") {
						t.Fatalf("listing contains service=%v, want %v", listed, allowed || who == "admin@h")
					}
					_, err := b.Send(protocol.Envelope{From: who, To: "#svc@h", Body: who})
					if allowed {
						if err != nil {
							t.Fatal(err)
						}
						ctx, cancel := context.WithTimeout(context.Background(), time.Second)
						defer cancel()
						e, err := b.ConsumeAs(ctx, who, "#svc@h", "", "", false, false)
						if err != nil || e.Body != who {
							t.Fatalf("authorized consume: %+v, %v", e, err)
						}
					} else {
						if !errors.Is(err, ErrNotAllow) {
							t.Fatalf("send: %v, want refusal", err)
						}
						ctx, cancel := context.WithTimeout(context.Background(), time.Second)
						defer cancel()
						if _, err := b.ConsumeAs(ctx, who, "#svc@h", "", "", false, false); !errors.Is(err, ErrNotAllow) {
							t.Fatalf("consume: %v, want refusal", err)
						}
					}
				})
			}
		})
	}
}

func TestExplicitGrantsStillShareAndRemovingWildcardClosesAccess(t *testing.T) {
	b := restrictedFixture(t, false)
	for _, allow := range [][]string{{"outsider@h"}, {"@readers"}, {"*"}} {
		if _, err := b.Manage("alice@h", Management{Name: "#svc@h", Allow: &allow}); err != nil {
			t.Fatal(err)
		}
		who := "outsider@h"
		if _, err := b.Send(protocol.Envelope{From: who, To: "#svc@h"}); err != nil {
			t.Fatal(err)
		}
		_, err := b.Send(protocol.Envelope{From: "unrelated@h", To: "#svc@h"})
		if allow[0] == "*" {
			if err != nil {
				t.Fatalf("wildcard excluded a registered caller: %v", err)
			}
		} else if !errors.Is(err, ErrNotAllow) {
			t.Fatalf("an unrelated caller bypassed an explicit ACL: %v", err)
		}
	}
	if _, err := b.Send(protocol.Envelope{From: "#peer@h", To: "#svc@h"}); err != nil {
		t.Fatalf("wildcard excluded a service principal: %v", err)
	}
	empty := []string{}
	if _, err := b.Manage("alice@h", Management{Name: "#svc@h", Allow: &empty}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Send(protocol.Envelope{From: "outsider@h", To: "#svc@h"}); !errors.Is(err, ErrNotAllow) {
		t.Fatalf("removed wildcard still grants: %v", err)
	}
}

func TestAgentConsumeRequiresRecordAuthority(t *testing.T) {
	b := restrictedFixture(t, false)
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#sibling@h", Owner: "alice@h"}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetGroup("admin@h", AdministratorsGroup, []string{"admin@h", "unrelated@h"}); err != nil {
		t.Fatal(err)
	}
	const agent = "#svc@h"
	if _, err := b.Manage("alice@h", Management{Name: agent, Roles: &[]string{"read"}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, allow, caller string
	}{
		{"direct", "outsider@h", "outsider@h"},
		{"group", "@readers", "outsider@h"},
		{"role", "#peer@h(read)", "#peer@h"},
		{"same owner", "@owner", "#sibling@h"},
		{"wildcard", "*", "outsider@h"},
		{"daemon owner", "*", "admin@h"},
		{"administrator", "*", "unrelated@h"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := b.Manage("alice@h", Management{Name: agent, Allow: &[]string{tc.allow}}); err != nil {
				t.Fatal(err)
			}
			if err := b.MaySend(tc.caller, agent); err != nil {
				t.Fatalf("Allow did not grant send: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 0)
			defer cancel()
			_, err := b.ConsumeAs(ctx, tc.caller, agent, "", "", false, false)
			const want = "only the Agent, its Owner or its Maintainers may consume its inbox"
			if !errors.Is(err, ErrNotAllow) || err.Error() != want {
				t.Fatalf("Allow-only consume = %v, want ErrNotAllow with %q", err, want)
			}
		})
	}
}

func TestPubSubAllowsAnEmptyConsumeWait(t *testing.T) {
	b := restrictedFixture(t, false)
	const channel = "news@h"
	const publisher = "outsider@h"
	mustRegister(t, b, protocol.Record{
		Name: channel, Kind: protocol.KindPubSub, Owner: "alice@h", Allow: []string{publisher},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := b.ConsumeAs(ctx, publisher, channel, "", "", false, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Allow-admitted PubSub wait = %v, want the wait to reach its deadline", err)
	}
}

// Whether the reader may act at all is asked when its request comes in
// (docs/constitution.md#authority-at-the-door), not here.
func TestOwnInboxReadDoesNotNeedAnACLEntry(t *testing.T) {
	for _, allow := range [][]string{nil, {"#peer@h"}} {
		for _, state := range []string{"active"} {
			b := restrictedFixture(t, false)
			if _, err := b.Manage("alice@h", Management{Name: "#svc@h", Allow: &allow}); err != nil {
				t.Fatal(err)
			}
			if _, err := b.Send(protocol.Envelope{From: "alice@h", To: "#svc@h", Body: "own-inbox"}); err != nil {
				t.Fatal(err)
			}
			var want error
			switch state {
			case "inactive":
				if _, err := b.Manage("alice@h", Management{Name: "#svc@h", Status: ptr(protocol.StatusInactive)}); err != nil {
					t.Fatal(err)
				}
				want = ErrInactive
			case "owner-inactive":
				if _, err := b.SetUserState("admin@h", "alice@h", "inactive"); err != nil {
					t.Fatal(err)
				}
				want = ErrInactive
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			e, err := b.ConsumeAs(ctx, "#svc@h", "#svc@h", "", "", false, false)
			cancel()
			if !errors.Is(err, want) || want == nil && e.Body != "own-inbox" {
				t.Fatalf("allow=%v state=%s: %+v %v, want %v", allow, state, e, err, want)
			}
		}
	}
}

func TestRegistrationRefreshPreservesACLUnlessExplicitlyReplaced(t *testing.T) {
	b := restrictedFixture(t, false)
	_, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#svc@h", Owner: "alice@h", Allow: []string{"outsider@h"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#svc@h", Owner: "#svc@h", Descr: "restarted"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Lookup("outsider@h", "#svc@h"); !ok {
		t.Fatal("metadata refresh erased the explicit grant")
	}
	if _, ok := b.Lookup("unrelated@h", "#svc@h"); ok {
		t.Fatal("metadata refresh opened the ACL to an unrelated caller")
	}
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#svc@h", Owner: "alice@h", Allow: []string{"#peer@h"}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Lookup("#peer@h", "#svc@h"); !ok {
		t.Fatal("explicit replacement ACL was ignored")
	}
	if _, ok := b.Lookup("outsider@h", "#svc@h"); ok {
		t.Fatal("replaced ACL still grants its former recipient")
	}
	if _, err := b.Manage("alice@h", Management{Name: "#svc@h", Allow: ptr([]string{})}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#svc@h", Owner: "#svc@h"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Lookup("#peer@h", "#svc@h"); ok {
		t.Fatal("restart restored a deliberately cleared grant")
	}
}
