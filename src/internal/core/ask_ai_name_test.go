package core

import (
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// T-96: a person owns #bus/ask-ai-<login>; #bus's special cases match only
// the exact name. With an empty allow list only the person reaches it, not
// another agent they own (J178), and #bus itself stays the daemon's.
func TestAPersonOwnsTheirBusAskAIName(t *testing.T) {
	b, _ := busSetupFixture(t)
	name := "#bus/ask-ai-alice@node.example"
	r, err := b.RegisterNew(protocol.Record{Kind: protocol.KindAgent, Name: name, Owner: "alice@h", Allow: []string{}, Tags: []string{"personal"}})
	if err != nil || r.Owner != "alice@h" || len(r.Allow) != 0 {
		t.Fatalf("register %s: %+v, %v", name, r, err)
	}
	if _, err := b.Send(protocol.Envelope{From: "alice@h", To: name, Body: "hi"}); err != nil {
		t.Fatalf("the person was refused: %v", err)
	}
	for _, from := range []string{"#svc@h", "next@h"} {
		if _, err := b.Send(protocol.Envelope{From: from, To: name, Body: "drive"}); err == nil {
			t.Fatalf("%s reached the person's Ask AI session", from)
		}
	}
	// Both a create and a re-registration of #bus itself are refused: the prefix grants nothing over it.
	for _, register := range []func(protocol.Record) (protocol.Record, error){b.RegisterNew, b.Register} {
		if _, err := register(protocol.Record{Kind: protocol.KindAgent, Name: DaemonAgent, Owner: "alice@h"}); err == nil {
			t.Fatal("a person registered #bus")
		}
	}
	// Not even the daemon's Owner rewrites #bus by registering it: only the daemon writes that record.
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: DaemonAgent, Owner: "owner@h", Descr: "rewritten"}); err == nil {
		t.Fatal("ordinary registration rewrote #bus")
	}
	if b.records[DaemonAgent].Owner != "owner@h" {
		t.Fatalf("#bus changed owner: %+v", b.records[DaemonAgent])
	}
}
