package core

import (
	"errors"
	"testing"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A registration that would answer a credential asks check first, before
// anything is created: a refusal leaves no record and mints nothing. One that
// passes the check creates the agent and answers its token.
func TestARegistrationRefusedByItsCheckLeavesNothing(t *testing.T) {
	b := New()
	b.SetDaemonOwner("owner@h")
	if _, err := b.SetUser("owner@h", protocol.User{Name: "alice@h"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Register(protocol.Record{Name: "#svc@h", Owner: "alice@h", Kind: protocol.KindAgent}); err != nil {
		t.Fatal(err)
	}
	minted := 0
	mint := func(string, ports.CredentialPair) (string, error) { minted++; return "fresh", nil }
	gone := errors.New("gone")
	asked := 0
	_, tok, err := b.RegisterIssuing(protocol.Record{Name: "#new@h", Owner: "#svc@h", Kind: protocol.KindAgent}, false, mint,
		func() error { asked++; return gone })
	if !errors.Is(err, gone) || tok != "" || asked != 1 {
		t.Errorf("the check's refusal: token %q, err %v, asked %d", tok, err, asked)
	}
	if _, has := b.Lookup("owner@h", "#new@h"); has {
		t.Error("the refused registration left its record behind")
	}
	if minted != 0 {
		t.Error("the refused registration minted a token")
	}
	_, tok, err = b.RegisterIssuing(protocol.Record{Name: "#made@h", Owner: "#svc@h", Kind: protocol.KindAgent}, false, mint,
		func() error { return nil })
	if err != nil || tok != "fresh" {
		t.Fatalf("a registration that passed its check: token %q, err %v", tok, err)
	}
	if _, has := b.Lookup("owner@h", "#made@h"); !has {
		t.Error("the lookup does not see the agent that was made")
	}
}
