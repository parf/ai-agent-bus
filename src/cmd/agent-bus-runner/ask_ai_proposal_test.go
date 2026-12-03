package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

func TestAskAIProposalUsesCurrentDaemonAuthority(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Ask AI sessions are Linux only")
	}
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("Bun is needed to exercise the Web Face")
	}
	tmp, err := filepath.Abs("../../../tmp")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(tmp, "ask-ai-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "bus.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	bus := core.New()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	daemon := api.New(bus, tokens, "admin")
	defer daemon.Close()
	for _, name := range []string{"alice", "bob"} {
		if _, err := bus.SetUser("admin", protocol.User{Name: name}, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := bus.SetGroup("admin", "@ops", []string{"alice"}); err != nil {
		t.Fatal(err)
	}
	const runnerName = "#runner/alice-user@h"
	if _, err := bus.Register(protocol.Record{
		Name: runnerName, Kind: protocol.KindAgent, Owner: "alice", Allow: []string{"@owner"},
	}); err != nil {
		t.Fatal(err)
	}
	runnerToken, err := tokens.Issue(runnerName)
	if err != nil {
		t.Fatal(err)
	}
	session := func(who string) string {
		t.Helper()
		if _, err := tokens.Issue(who); err != nil {
			t.Fatal(err)
		}
		sid, err := tokens.StartSession(who)
		if err != nil {
			t.Fatal(err)
		}
		return sid
	}
	alice, bob, admin := session("alice"), session("bob"), session("admin")

	type mutation struct {
		who    string
		status int
		detail string
	}
	writes := make(chan mutation, 8)
	handler := daemon.Handler()
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/manage" {
			handler.ServeHTTP(w, req)
			return
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		who, _, _ := tokens.Credential(req.Header.Get(api.HeaderToken))
		var refused struct{ Error string }
		_ = json.Unmarshal(rec.Body.Bytes(), &refused)
		writes <- mutation{who, rec.Code, refused.Error}
		w.Header().Set("Content-Type", rec.Header().Get("Content-Type"))
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	})}
	defer server.Close()
	go func() { _ = server.Serve(listener) }()

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	r := &runner{name: runnerName, person: "alice", realm: "h", ctx: ctx, say: io.Discard}
	dialer := net.Dialer{}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	r.bus = &client{http: &http.Client{Transport: transport, Timeout: 3 * time.Second}, base: "http://unix", token: runnerToken}

	conn, peer := net.Pipe()
	defer peer.Close()
	r.askAI = askai.NewController(ctx, askai.DefaultIdle, func(context.Context) (*askai.Session, error) {
		return askai.NewSession(conn, askai.Runtime{}), nil
	}, nil)
	defer r.askAI.Close()
	start := protocol.Envelope{From: "alice", Roles: []string{"owner"}, Body: `ask-ai {"action":"open"}`}
	r.askAIResult(ctx, start)
	_ = peer.SetDeadline(time.Now().Add(10 * time.Second))
	encoder, decoder := json.NewEncoder(peer), json.NewDecoder(peer)
	if err := encoder.Encode(map[string]string{"kind": "ready"}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			e, err := bus.Consume(ctx, runnerName, "", "", false, false)
			if err != nil {
				return
			}
			r.handle(e)
		}
	}()

	type panelReply struct {
		State    string
		Message  string
		Proposal *struct {
			ID, Title, Target, Effect string
		}
	}
	web := func(credential, action, id string) panelReply {
		t.Helper()
		// Run the real HTTP handler with a fixture session and the private daemon.
		cmd := exec.CommandContext(ctx, bun, "-e", `
import { makeHandler } from "./server.ts";
const { TEST_BUS_SOCKET, TEST_VISITOR_SESSION, TEST_ACTION, TEST_PROPOSAL_ID } = process.env;
const handle = makeHandler({ daemon: TEST_BUS_SOCKET, dev: false, listen: { hostname: "127.0.0.1", port: 0 } });
const response = await handle(new Request("http://ask-ai.test/ask-ai", {
  method: "POST",
  headers: { host: "ask-ai.test", origin: "http://ask-ai.test", cookie: "agent_bus_session=" + TEST_VISITOR_SESSION },
  body: new URLSearchParams({ action: TEST_ACTION, proposal_id: TEST_PROPOSAL_ID }),
}));
console.log(await response.text());
`)
		cmd.Dir = "../../web"
		// The separate admin session also lets the wrong-credential
		// mutation test use a valid credential with broader rights.
		cmd.Env = []string{
			"HOME=" + dir, "TEST_BUS_SOCKET=" + socket, "TEST_VISITOR_SESSION=" + credential,
			"TEST_ACTION=" + action, "TEST_PROPOSAL_ID=" + id, "TEST_ADMIN_SESSION=" + admin,
		}
		out, err := cmd.Output()
		var got panelReply
		if err != nil {
			t.Fatalf("Web Face fixture for %s: %v", action, err)
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("invalid Web Face reply for %s: %v", action, err)
		}
		return got
	}
	nextProposal := func(members []string) string {
		t.Helper()
		if err := encoder.Encode(map[string]any{
			"kind": "propose", "id": "fixture-shim",
			"proposal": map[string]any{"action": "group-members", "target": "@ops", "value": members},
		}); err != nil {
			t.Fatal(err)
		}
		var receipt struct{ Kind, Text string }
		if err := decoder.Decode(&receipt); err != nil || receipt.Kind != "proposal-result" || receipt.Text != "" {
			t.Fatalf("terminal proposal was not admitted for review: %+v (%v)", receipt, err)
		}
		reply := web(alice, "status", "")
		if reply.State != "ready" || reply.Proposal == nil || reply.Proposal.Title != "Replace all group members" ||
			reply.Proposal.Target != "@ops" || reply.Proposal.Effect != strings.Join(members, "\n") {
			t.Fatalf("wrong effect shown before confirmation: %+v", reply)
		}
		if len(writes) != 0 {
			t.Fatal("reviewing a proposal already dispatched a mutation")
		}
		return reply.Proposal.ID
	}
	click := func(id string, status int, members []string) {
		t.Helper()
		got := web(alice, "confirm-proposal", id)
		select {
		case write := <-writes:
			if write.who != "alice" {
				t.Fatalf("the daemon got %q instead of the visitor alice", write.who)
			}
			if status == http.StatusOK {
				if write.status != status || got.State != "applied" {
					t.Fatalf("authorized confirmation did not apply: daemon %d, panel %+v", write.status, got)
				}
			} else if write.status != status || got.State != "failed" || write.detail == "" || got.Message != write.detail {
				t.Fatalf("the panel did not show the daemon's ACL refusal: daemon %+v, panel %+v", write, got)
			}
		default:
			t.Fatal("confirmation did not reach the daemon")
		}
		if got := bus.Groups("admin")["@ops"]; !slices.Equal(got, members) {
			t.Fatalf("group members %v, want %v", got, members)
		}
	}

	first := nextProposal([]string{"bob"})
	foreign := protocol.Envelope{From: "bob", Roles: []string{"owner"}, Body: `ask-ai {"action":"take-proposal","proposal_id":"` + first + `"}`}
	if got := r.askAIResult(ctx, foreign); got.State != askai.Failed || !strings.Contains(got.Message, "only") {
		t.Fatalf("the runner let a second user take the owner's pending proposal: %+v", got)
	}
	if got := web(bob, "status", ""); got.Proposal != nil {
		t.Fatalf("the Web Face exposed Alice's proposal to Bob: %+v", got)
	}
	click(first, http.StatusForbidden, []string{"alice"})

	maintainers := protocol.MaintainerList{"alice"}
	if _, err := bus.Manage("admin", core.Management{Name: "@ops", Maintainers: &maintainers}); err != nil {
		t.Fatal(err)
	}
	click(nextProposal([]string{"bob"}), http.StatusOK, []string{"bob"})

	stale := nextProposal([]string{"alice", "bob"})
	maintainers = nil
	if _, err := bus.Manage("admin", core.Management{Name: "@ops", Maintainers: &maintainers}); err != nil {
		t.Fatal(err)
	}
	click(stale, http.StatusNotFound, []string{"bob"})
}
