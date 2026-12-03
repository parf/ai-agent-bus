package askai

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAskAIProposalLivesInTheBoundSessionAndCanBeTakenOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	peers := make(chan net.Conn, 2)
	controller := NewController(ctx, DefaultIdle, func(context.Context) (*Session, error) {
		conn, peer := net.Pipe()
		peers <- peer
		return NewSession(conn, Runtime{}), nil
	}, nil)
	defer controller.Close()

	type runtimePeer struct {
		conn  net.Conn
		write *json.Encoder
		read  *json.Decoder
	}
	ready := func() runtimePeer {
		t.Helper()
		select {
		case <-ctx.Done():
			t.Fatal("the proposal fixture runtime did not start")
			return runtimePeer{}
		case peer := <-peers:
			t.Cleanup(func() { _ = peer.Close() })
			_ = peer.SetDeadline(time.Now().Add(time.Second))
			p := runtimePeer{peer, json.NewEncoder(peer), json.NewDecoder(peer)}
			if err := p.write.Encode(packet{Kind: Ready}); err != nil {
				t.Fatal(err)
			}
			awaitAskAIState(t, ctx, controller, Ready)
			return p
		}
	}
	propose := func(p runtimePeer, raw string) packet {
		t.Helper()
		if err := p.write.Encode(packet{Kind: "propose", ID: "shim-request-id", Proposal: json.RawMessage(raw)}); err != nil {
			t.Fatal(err)
		}
		var reply packet
		if err := p.read.Decode(&reply); err != nil || reply.Kind != "proposal-result" || reply.ID != "shim-request-id" || len(reply.Proposal) != 0 {
			t.Fatalf("the shim did not get a receipt without approval data: %+v (%v)", reply, err)
		}
		return reply
	}
	pending := func() *Proposal {
		t.Helper()
		p := controller.Dispatch(ctx, Request{Action: Status}).Proposal
		if p == nil || !proposalID.MatchString(p.ID) {
			t.Fatalf("the bound session has no reviewable proposal: %+v", p)
		}
		return p
	}
	valid := `{"action":"group-members","target":"@alice@h/team","value":["alice@h","#helper@h"]}`
	submit := func(peer runtimePeer) string {
		t.Helper()
		if reply := propose(peer, valid); reply.Text != "" {
			t.Fatalf("valid terminal proposal refused: %s", reply.Text)
		}
		return pending().ID
	}

	controller.Dispatch(ctx, Request{Action: Open})
	peer := ready()
	id := submit(peer)
	if p := pending(); p.Target != "@alice@h/team" || string(p.Value) != `["alice@h","#helper@h"]` {
		t.Fatalf("review does not contain the exact proposal: %+v", p)
	}
	for _, invalid := range []string{
		`{"action":"delete-agent","target":"#helper@h","value":""}`,
		`{"action":"group-members","target":"@team","value":null}`,
		`{"action":"agent-description","target":"#helper@h","value":"x","route":"/unregister"}`,
	} {
		if got := propose(peer, invalid); got.Text == "" || pending().ID != id {
			t.Fatalf("invalid proposal was accepted or replaced the pending one: %s", invalid)
		}
	}
	replacement := submit(peer)
	if id == replacement || controller.Dispatch(ctx, Request{Action: TakeProposal, ProposalID: id}).State != Failed {
		t.Fatal("a replaced proposal still passed confirmation")
	}

	var wg sync.WaitGroup
	results := make(chan Result, 8)
	for range cap(results) {
		wg.Go(func() { results <- controller.Dispatch(ctx, Request{Action: TakeProposal, ProposalID: replacement}) })
	}
	wg.Wait()
	close(results)
	taken := 0
	for result := range results {
		if result.State == "taken" && result.Proposal != nil && result.Proposal.ID == replacement {
			taken++
		}
	}
	if taken != 1 {
		t.Fatalf("concurrent confirmation took the same proposal %d times, want one", taken)
	}

	id = submit(peer)
	if got := controller.Dispatch(ctx, Request{Action: DismissProposal, ProposalID: id}); got.State != "dismissed" {
		t.Fatalf("dismissal did not consume the pending proposal: %+v", got)
	}
	if got := controller.Dispatch(ctx, Request{Action: TakeProposal, ProposalID: id}); got.State != Failed {
		t.Fatal("confirmation took a dismissed proposal")
	}

	id = submit(peer)
	s := controller.session
	s.mu.Lock()
	s.proposal.expires = time.Now().Add(-time.Second)
	s.mu.Unlock()
	if got := controller.Dispatch(ctx, Request{Action: TakeProposal, ProposalID: id}); got.State != Failed {
		t.Fatal("confirmation took an expired proposal")
	}
	id = submit(peer)
	if got := controller.Dispatch(ctx, Request{Action: Reset}); got.State != Starting {
		t.Fatalf("reset did not replace the session: %+v", got)
	}
	peer = ready()
	if got := controller.Dispatch(ctx, Request{Action: TakeProposal, ProposalID: id}); got.State != Failed || got.Proposal != nil {
		t.Fatal("confirmation took a proposal from the previous session")
	}

	id = submit(peer)
	s = controller.session
	_ = peer.conn.Close()
	select {
	case <-s.done:
	case <-ctx.Done():
		t.Fatal("the runtime bridge did not close")
	}
	if got := controller.Dispatch(ctx, Request{Action: TakeProposal, ProposalID: id}); got.State != Failed || !strings.Contains(got.Message, "no longer available") {
		t.Fatalf("confirmation took a proposal after the runtime disconnected: %+v", got)
	}
}

// A proposal's group reads as core reads a group: one mount prefix at most,
// and only on the owner of a prefixed group.
func TestAProposalGroupTakesOneMountPrefixOnItsOwner(t *testing.T) {
	for name, ok := range map[string]bool{
		"@ops@h": true, "@alice@h/team": true, "@g:ops@h": true, "@g:alice@h/team": true,
		"@alice@h/g:team": false, "@g:alice@h/h:team": false, "@g:h:ops@h": false, "@:ops": false,
	} {
		if canonicalGroup(name) != ok {
			t.Errorf("canonicalGroup(%q) = %v, want %v", name, !ok, ok)
		}
	}
}
