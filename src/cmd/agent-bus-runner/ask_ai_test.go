package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

func TestAskAIOwnerBindsOneSessionForPanelAndCLI(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Ask AI sessions are Linux only")
	}
	r := &runner{name: "#runner/alice-user@h", person: "alice", realm: "h"}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	panel := protocol.Envelope{From: "alice", Roles: []string{"owner"}, Topic: "web", Body: `ask-ai {"action":"open"}`}
	cli := panel
	cli.Topic = "ask-ai"
	if got := r.askAIResult(ctx, panel); got != askai.Off() {
		t.Fatalf("shipped runner must report startup disabled: %+v", got)
	}

	bridge, session := net.Pipe()
	defer session.Close()
	_ = session.SetDeadline(time.Now().Add(2 * time.Second))
	var starts atomic.Int32
	r.askAI = askai.NewController(ctx, askai.DefaultIdle, func(context.Context) (*askai.Session, error) {
		starts.Add(1)
		return askai.NewSession(bridge, askai.Runtime{}), nil
	})
	defer r.askAI.Close()
	wrongRunner := &runner{name: "#runner/alice@h", person: "alice", realm: "h", askAI: r.askAI}
	if got := wrongRunner.askAIResult(ctx, panel); got != askai.Off() {
		t.Fatalf("system runner accepted an Ask AI open: %+v", got)
	}
	foreign := panel
	foreign.From = "bob"
	maintainer := panel
	maintainer.Roles = []string{"maintainer"}
	forward := panel
	forward.OriginalTo = "#somewhere@h"
	otherReply := panel
	otherReply.ReplyTo = &protocol.ReplyTo{Name: "bob"}
	for _, e := range []protocol.Envelope{foreign, maintainer, forward, otherReply} {
		got := r.askAIResult(ctx, e)
		if got.State != askai.Failed || !strings.Contains(got.Message, "only") {
			t.Fatalf("unbound request admitted: %+v returned %+v", e, got)
		}
	}
	if starts.Load() != 0 {
		t.Fatal("an unauthorized request started a session")
	}

	var wg sync.WaitGroup
	for _, e := range []protocol.Envelope{panel, cli} {
		wg.Go(func() {
			if got := r.askAIResult(ctx, e); got.State != askai.Starting {
				t.Errorf("%s received %+v instead of the shared starting session", e.Topic, got)
			}
		})
	}
	wg.Wait()
	if err := json.NewEncoder(session).Encode(map[string]string{"kind": "ready"}); err != nil {
		t.Fatal(err)
	}
	for r.askAIResult(ctx, cli).State != askai.Ready {
		if ctx.Err() != nil {
			t.Fatal("the CLI never found the panel's ready session")
		}
		time.Sleep(time.Millisecond)
	}
	if starts.Load() != 1 {
		t.Fatalf("concurrent panel and CLI opens started %d sessions; want one", starts.Load())
	}
}

func TestAskAIOnTheRunnerInbox(t *testing.T) {
	const name = "#runner/alice-user@h"
	bus := core.New()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	daemon := api.New(bus, tokens, "alice")
	t.Cleanup(daemon.Close)
	server := httptest.NewServer(daemon.Handler())
	t.Cleanup(server.Close)
	if _, err := bus.Register(protocol.Record{
		Name: name, Kind: protocol.KindAgent, Owner: "alice", Allow: []string{"@owner"},
	}); err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue(name)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	r := &runner{
		name: name, person: "alice", realm: "h", ctx: ctx, say: io.Discard,
		bus: &client{http: server.Client(), base: server.URL, token: token},
	}
	if _, err := bus.Send(protocol.Envelope{
		From: "alice", To: name, Topic: "web", Tag: "fixture",
		Body: `ask-ai {"action":"open"}`,
	}); err != nil {
		t.Fatal(err)
	}
	call, err := bus.Consume(ctx, name, "web", "fixture", false, false)
	if err != nil {
		t.Fatal(err)
	}
	r.handle(call)
	reply, err := bus.Consume(ctx, "alice", "web", "fixture", false, false)
	if err != nil {
		t.Fatal(err)
	}
	var got askai.Result
	if err := json.Unmarshal([]byte(reply.Body), &got); err != nil || got != askai.Off() || reply.From != name {
		t.Fatalf("runner did not report the closed state to its owner: %+v (%v)", reply, err)
	}
}
