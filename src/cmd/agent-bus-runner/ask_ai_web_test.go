package main

import (
	"bufio"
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
	"strings"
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
	visitor, err := tokens.StartSession(person, "")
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
	const question, answer = "What is on this bus?", "fixture answer"
	ready := make(chan error, 1)
	prompts := make(chan string, 1)
	// The fixture session reports ready, then answers each prompt it is given.
	go func() {
		out := json.NewEncoder(peer)
		err := out.Encode(map[string]string{"kind": "ready"})
		ready <- err
		if err != nil {
			return
		}
		in := bufio.NewScanner(peer)
		for in.Scan() {
			var msg struct{ Kind, ID, Text string }
			if json.Unmarshal(in.Bytes(), &msg) != nil || msg.Kind != "prompt" {
				continue
			}
			select {
			case prompts <- msg.Text:
			default:
			}
			if out.Encode(map[string]string{"kind": askai.Answer, "id": msg.ID, "text": answer}) != nil {
				return
			}
		}
	}()
	var starts atomic.Int32
	r.askAI = testAskAIController(ctx, askAILease, func(context.Context) (*askai.Session, error) {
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
function send(path, fields) {
  return handle(new Request(origin + path, {
    method: "POST",
    headers: { host: "face.fixture", origin, cookie: "agent_bus_session=" + process.env.FIXTURE_VISITOR },
    body: new URLSearchParams(fields),
  }));
}
async function post(action, fields = {}) {
  const response = await send("/ask-ai", { action, ...fields });
  if (response.status !== 200) throw new Error(action + ": HTTP " + response.status);
  return response.json();
}
const open = await post("open");
let status = await post("status");
for (let i = 0; status.state === "starting" && i < 40; i++) {
  await Bun.sleep(25);
  status = await post("status");
}
const empty = await post("jobs");
const prompt = await post("prompt", { prompt: process.env.FIXTURE_QUESTION, job_id: process.env.FIXTURE_JOB });
let jobs = await post("jobs");
for (let i = 0; jobs.jobs?.[0]?.state !== "answer" && i < 40; i++) {
  await Bun.sleep(25);
  jobs = await post("jobs");
}
// Signing out is the face's only way to stop the session.
const signOut = (await send("/signout", {})).status;
console.log(JSON.stringify({ open, status, empty, prompt, jobs, signOut }));
`)
	cmd.Dir = "../../web"
	const job = "6f1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b"
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + t.TempDir(), "FIXTURE_BUS=" + socket, "FIXTURE_VISITOR=" + visitor,
		"FIXTURE_QUESTION=" + question, "FIXTURE_JOB=" + job}
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Fatalf("Web Face fixture: %v: %s", err, exit.Stderr)
		}
		t.Fatalf("Web Face fixture: %v", err)
	}
	var got struct {
		Open, Status, Empty, Prompt, Jobs askai.Result
		SignOut                           int
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("Web Face fixture returned invalid JSON: %v", err)
	}
	if got.Open.State != askai.Starting || starts.Load() != 1 {
		t.Fatalf("Web Face open returned %+v, with %d starts", got.Open, starts.Load())
	}
	if got.Status.State != askai.Ready || got.Status.Runtime != runtimeName || got.Status.Login != "Signed in" || got.Status.IdleUntil <= 0 {
		t.Fatalf("Web Face status did not report the ready session: %+v", got.Status)
	}
	if got.Empty.State != askai.History || got.Empty.Jobs == nil || len(*got.Empty.Jobs) != 0 {
		t.Fatalf("Web Face jobs did not return the runner's empty journal: %+v", got.Empty)
	}
	if got.Prompt.State != "job" || got.Prompt.Job == nil || got.Prompt.Job.ID != job {
		t.Fatalf("Web Face prompt was not admitted as its job: %+v", got.Prompt)
	}
	select {
	case text := <-prompts:
		if !strings.Contains(text, question) {
			t.Fatalf("the session received %q, want the question %q", text, question)
		}
	default:
		t.Fatal("the session never received the prompt")
	}
	if got.Jobs.Jobs == nil || len(*got.Jobs.Jobs) != 1 {
		t.Fatalf("Web Face jobs did not return the one question: %+v", got.Jobs)
	}
	if done := (*got.Jobs.Jobs)[0]; done.ID != job || done.Question != question || done.State != askai.Answer || done.Message != answer {
		t.Fatalf("Web Face jobs did not report the session's answer: %+v", done)
	}
	if got.SignOut != http.StatusSeeOther {
		t.Fatalf("Web Face sign-out returned HTTP %d", got.SignOut)
	}
	select {
	case err := <-ready:
		if err != nil {
			t.Fatalf("fixture channel did not deliver readiness: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("fixture channel never delivered readiness")
	}

	if after := r.askAI.Dispatch(t.Context(), askai.Request{Action: askai.Status}); after.State != askai.Failed || !strings.Contains(after.Message, "Ask AI stopped") {
		t.Fatalf("sign-out left the session running: %+v", after)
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
	// Polls repeat; the order of the distinct actions is the contract.
	want := []string{askai.Open, askai.Status, askai.History, "prompt", askai.History, askai.Stop}
	if got := slices.Compact(slices.Clone(actions)); !slices.Equal(got, want) {
		t.Fatalf("runner received actions %v, want %v in order", actions, want)
	}
}
