package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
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

func TestAskAIWebFaceOnTheRunnerInbox(t *testing.T) {
	if !askAISupported(runtime.GOOS) {
		t.Skip("Ask AI is unavailable on this platform")
	}
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("Bun is needed to run the Web Face")
	}

	const person, runnerName = "alice", "#runner/alice-user@h"
	dir := t.TempDir()
	jobs, err := askai.OpenJobs(dir, person)
	if err != nil {
		t.Fatal(err)
	}
	bus := core.New()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	daemon := api.New(bus, tokens, "admin")
	defer daemon.Close()
	if _, err := bus.SetUser("admin", protocol.User{Name: person}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := tokens.Issue(person); err != nil {
		t.Fatal(err)
	}
	visitor, err := tokens.StartSession(person)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bus.Register(protocol.Record{
		Name: runnerName, Kind: protocol.KindAgent, Owner: person, Allow: []string{"@owner"},
	}); err != nil {
		t.Fatal(err)
	}
	runnerToken, err := tokens.Issue(runnerName)
	if err != nil {
		t.Fatal(err)
	}

	socket := filepath.Join(dir, "bus")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	server := &http.Server{Handler: daemon.Handler()}
	defer server.Close()
	go func() { _ = server.Serve(listener) }()
	dialer := net.Dialer{}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	r := &runner{name: runnerName, person: person, realm: "h", ctx: ctx, say: io.Discard,
		bus: &client{http: &http.Client{Transport: transport, Timeout: 5 * time.Second}, base: "http://unix", token: runnerToken}}
	bridge, peer := net.Pipe()
	defer bridge.Close()
	defer peer.Close()
	const runtimeName = "Claude Code"
	ready := make(chan error, 1)
	go func() {
		ready <- json.NewEncoder(peer).Encode(map[string]string{"kind": "ready"})
	}()
	var starts atomic.Int32
	r.askAI = askai.NewController(ctx, askAILease, func(context.Context) (*askai.Session, error) {
		starts.Add(1)
		return askai.NewSession(bridge, askai.Runtime{Name: runtimeName}), nil
	}, jobs)
	defer r.askAI.Close()

	var calls []protocol.Envelope
	inboxDone := make(chan struct{})
	go func() {
		defer close(inboxDone)
		for {
			e, err := bus.Consume(ctx, runnerName, "web", "", false, false)
			if err != nil {
				return
			}
			calls = append(calls, e)
			r.handle(e)
		}
	}()
	defer func() { cancel(); <-inboxDone }()

	cmd := exec.CommandContext(ctx, bun, "--no-env-file", "-e", `
import { makeHandler } from "./server.ts";
const handle = makeHandler({ daemon: process.env.FIXTURE_BUS, listen: { hostname: "127.0.0.1", port: 0 }, dev: false });
const origin = "http://face.fixture";
async function post(action) {
  const response = await handle(new Request(origin + "/ask-ai", {
    method: "POST",
    headers: { host: "face.fixture", origin, cookie: "agent_bus_session=" + process.env.FIXTURE_VISITOR },
    body: new URLSearchParams({ action }),
  }));
  if (response.status !== 200) throw new Error(action + ": HTTP " + response.status);
  return response.json();
}
const open = await post("open");
let status = await post("status");
for (let i = 0; status.state === "starting" && i < 40; i++) {
  await Bun.sleep(25);
  status = await post("status");
}
console.log(JSON.stringify({ open, status, jobs: await post("jobs") }));
`)
	cmd.Dir = "../../web"
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + t.TempDir(), "FIXTURE_BUS=" + socket, "FIXTURE_VISITOR=" + visitor}
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Fatalf("Web Face fixture: %v: %s", err, exit.Stderr)
		}
		t.Fatalf("Web Face fixture: %v", err)
	}
	var got struct{ Open, Status, Jobs askai.Result }
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("Web Face fixture returned invalid JSON: %v", err)
	}
	if got.Open.State != askai.Starting || starts.Load() != 1 {
		t.Fatalf("Web Face open returned %+v, with %d starts", got.Open, starts.Load())
	}
	if got.Status.State != askai.Ready || got.Status.Runtime != runtimeName || got.Status.Login != "Signed in" || got.Status.IdleUntil <= 0 {
		t.Fatalf("Web Face status did not report the ready session: %+v", got.Status)
	}
	if got.Jobs.State != askai.History || got.Jobs.Jobs == nil || len(*got.Jobs.Jobs) != 0 {
		t.Fatalf("Web Face jobs did not return the runner's empty journal: %+v", got.Jobs)
	}
	select {
	case err := <-ready:
		if err != nil {
			t.Fatalf("fixture channel did not deliver readiness: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("fixture channel never delivered readiness")
	}

	cancel()
	<-inboxDone
	var actions []string
	for _, e := range calls {
		req, err := askai.Decode(e.Body)
		if err != nil || e.From != person || e.To != runnerName || !slices.Contains(e.Roles, "owner") {
			t.Fatalf("Web Face did not reach the authenticated runner inbox: %+v (%v)", e, err)
		}
		actions = append(actions, req.Action)
	}
	if len(actions) < 3 || actions[0] != askai.Open || actions[len(actions)-1] != askai.History {
		t.Fatalf("runner received actions %v, want open, status, jobs", actions)
	}
	for _, action := range actions[1 : len(actions)-1] {
		if action != askai.Status {
			t.Fatalf("runner received actions %v, want only status between open and jobs", actions)
		}
	}
}
