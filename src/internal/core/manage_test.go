package core

import (
	"errors"
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

func ptr[T any](v T) *T { return &v }

func TestManagementRejectsPartialInvalidChanges(t *testing.T) {
	b := New()
	known(t, b, "owner@h")
	b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#svc@h", Owner: "owner@h", Descr: "original"})
	for _, tc := range []struct {
		name   string
		change Management
		want   error
	}{
		{"bound", Management{Bound: ptr(-1)}, ErrBound},
		{"ttl", Management{TTL: ptr("0s")}, ErrTTL},
		{"overflow", Management{Full: ptr("overwrite")}, ErrOverflow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.change.Name, tc.change.Descr = "#svc@h", ptr("lost")
			if _, err := b.Manage("owner@h", tc.change); !errors.Is(err, tc.want) {
				t.Fatalf("daemon must refuse invalid %s with %v, got %v", tc.name, tc.want, err)
			}
			got, _ := b.Lookup("owner@h", "#svc@h")
			if got.Descr != "original" {
				t.Fatal("invalid change partly applied")
			}
		})
	}
}

func TestChannelManagersCanRemoveButStrangersCannot(t *testing.T) {
	b := New()
	b.SetDaemonOwner("admin@h")
	known(t, b, "owner@h")
	b.Register(protocol.Record{Name: "news@h", Owner: "owner@h", Allow: []string{"*"}, Kind: protocol.KindPubSub})
	known(t, b, "#subscriber@h", "stranger@h", "maint@h")
	maintainedBy(t, b, "owner@h", "#subscriber@h")
	if _, err := b.Manage("owner@h", Management{Name: "news@h", Subs: ptr([]string{"#subscriber@h"})}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.RemoveRecipient("stranger@h", "news@h", "#subscriber@h"); !errors.Is(err, ErrNotOwner) {
		t.Fatal("stranger removed subscription", err)
	}
	if err := b.SetGroup("admin@h", "@ops", []string{"maint@h"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Manage("owner@h", Management{Name: "news@h", Maintainers: ptr(protocol.MaintainerList{"@ops"})}); err != nil {
		t.Fatal(err)
	}
	r, err := b.RemoveRecipient("maint@h", "news@h", "#subscriber@h")
	if err != nil || len(r.Subs) != 0 {
		t.Fatal("channel maintainer could not remove subscription", err)
	}
}
