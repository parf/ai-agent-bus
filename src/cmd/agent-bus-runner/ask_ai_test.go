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

func testAskAIController(ctx context.Context, idle time.Duration, start func(context.Context) (*askai.Session, error), jobs *askai.Jobs) *askai.Controller {
	return askai.NewController(ctx, idle, func(ctx context.Context, _ askai.RuntimeChoice) (*askai.Session, error) {
		return start(ctx)
	}, jobs, nil)
}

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
	r.askAI = testAskAIController(ctx, askAILease, func(context.Context) (*askai.Session, error) {
		starts.Add(1)
		return askai.NewSession(bridge, askai.Runtime{}), nil
	}, nil)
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

func TestAskAIJobReadsRequireTheBoundRunnerOwner(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Ask AI sessions are Linux only")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	jobs, err := askai.OpenJobs(t.TempDir(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	pipe, peer := net.Pipe()
	defer peer.Close()
	_ = peer.SetDeadline(time.Now().Add(time.Second))
	r := &runner{name: "#runner/alice-user@h", person: "alice", realm: "h"}
	r.askAI = testAskAIController(ctx, askAILease, func(context.Context) (*askai.Session, error) {
		return askai.NewSession(pipe, askai.Runtime{}), nil
	}, jobs)
	defer r.askAI.Close()
	e := protocol.Envelope{From: "alice", Roles: []string{"owner"}, Body: `ask-ai {"action":"open"}`}
	r.askAIResult(ctx, e)
	if err := json.NewEncoder(peer).Encode(map[string]string{"kind": "ready"}); err != nil {
		t.Fatal(err)
	}
	e.Body = `ask-ai {"action":"status"}`
	for r.askAIResult(ctx, e).State != askai.Ready {
		if ctx.Err() != nil {
			t.Fatal("the Ask AI job fixture did not become ready")
		}
		time.Sleep(time.Millisecond)
	}
	const id = "72300000-0000-4000-8000-000000000001"
	e.Body = `ask-ai {"action":"prompt","job_id":"` + id + `","prompt":"Alice's private question"}`
	if got := r.askAIResult(ctx, e); got.Job == nil || got.Job.Owner != "alice" || got.Job.State != askai.Accepted {
		t.Fatalf("Alice's job was not recorded: %+v", got)
	}
	var prompt struct{ ID string }
	if err := json.NewDecoder(peer).Decode(&prompt); err != nil || prompt.ID == "" {
		t.Fatalf("Alice's job was not delivered: %+v (%v)", prompt, err)
	}

	e.Body = `ask-ai {"action":"jobs"}`
	if got := r.askAIResult(ctx, e); got.Jobs == nil || len(*got.Jobs) != 1 || (*got.Jobs)[0].Question != "Alice's private question" {
		t.Fatalf("Alice's audit did not return her question: %+v", got)
	}
	for _, body := range []string{`ask-ai {"action":"jobs"}`, `ask-ai {"action":"watch-job","after":-1}`,
		`ask-ai {"action":"watch-job","job_id":"` + id + `","after":1}`} {
		foreign := e
		foreign.From = "bob"
		foreign.Body = body
		if got := r.askAIResult(ctx, foreign); got.State != askai.Failed || got.Job != nil || got.Jobs != nil || !strings.Contains(got.Message, "only") {
			t.Fatalf("a second user read Alice's Ask AI job or audit: %+v", got)
		}
	}
}

// The runner's Ask AI lease is the web session's idle life, and nothing else.
func TestAskAILeaseIsTheWebSessionIdleLife(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	t.Setenv("AGENT_BUS_ASK_AI_IDLE", "1s")
	bridge, session := net.Pipe()
	defer session.Close()
	_ = session.SetDeadline(time.Now().Add(time.Second))
	controller := testAskAIController(ctx, askAILease, func(context.Context) (*askai.Session, error) {
		return askai.NewSession(bridge, askai.Runtime{}), nil
	}, nil)
	defer controller.Close()
	controller.Dispatch(ctx, askai.Request{Action: askai.Open})
	if err := json.NewEncoder(session).Encode(map[string]string{"kind": "ready"}); err != nil {
		t.Fatal(err)
	}
	for {
		got := controller.Dispatch(ctx, askai.Request{Action: askai.Status})
		if got.State == askai.Ready {
			lease := time.Until(time.UnixMilli(got.IdleUntil))
			if lease < auth.IdleLife-time.Minute || lease > auth.IdleLife {
				t.Fatalf("the lease runs %v, want the web session's idle life %v", lease, auth.IdleLife)
			}
			return
		}
		if ctx.Err() != nil {
			t.Fatalf("the session never became ready: %+v", got)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
