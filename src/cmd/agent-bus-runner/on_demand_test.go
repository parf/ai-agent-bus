package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// An agent with the loop the bundled ones have. It notes each start; a file
// "hold" stops it between its decision to end and its exit.
const onDemandAgent = `import os, sys, time
sys.path.insert(0, os.environ["CLIENT"])
from agent_bus import Bus
here = os.environ["AGENT_BUS_WORK"]
open(here + "/starts", "a").write("s")
idle, used = float(os.environ.get("AGENT_BUS_IDLE") or "inf"), time.monotonic()
with Bus(timeout=5) as bus:
    while True:
        m = bus.consume(wait=0.1, share=True)
        if m is None and time.monotonic() - used >= idle:
            if os.path.exists(here + "/hold"):
                open(here + "/ending", "w").write("e")
                while os.path.exists(here + "/hold"): time.sleep(0.01)
            sys.exit(0)
        if m is None or m.receipt: continue
        if m.body.startswith("long"): time.sleep(2)
        m.reply("did " + m.body)
        used = time.monotonic()
`

// onDemandFixture serves that agent on a real daemon; settings are its
// agent.json's beside the fixture's own.
func onDemandFixture(t *testing.T, settings map[string]any) (*runner, *core.Bus, string) {
	t.Helper()
	client, err := filepath.Abs("../../clients/python")
	if err != nil {
		t.Fatal(err)
	}
	r, b, script := configurationFixture(t, "itself", "exit 1\n")
	program := filepath.Join(filepath.Dir(script), "agent.py")
	if err := os.WriteFile(program, []byte(onDemandAgent), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("CLIENT='"+client+"' exec python3 -B '"+program+"'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{"description": "Test agent", "command": "/bin/sh " + script, "asks": []string{"status"}, "serves": "itself", "processes": 1, "deadline": "5s"}
	for k, v := range settings {
		manifest[k] = v
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(script), "agent.json"), mustJSON(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	r.reload()
	r.mu.Lock()
	s := r.served["#fixture@h"]
	r.mu.Unlock()
	if s == nil {
		t.Fatal("fixture not served")
	}
	return r, b, s.work
}

func ask(t *testing.T, b *core.Bus, body, ask string) {
	t.Helper()
	tag := body + ask
	if _, err := b.Send(protocol.Envelope{From: "owner@h", To: "#fixture@h", Topic: "t", Tag: tag, Body: body, Ask: ask}); err != nil {
		t.Fatal(err)
	}
}

func answer(t *testing.T, b *core.Bus, tag, want string, within time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	e, err := b.Consume(ctx, "owner@h", "t", tag, true, false)
	if err != nil || e.Body != want {
		t.Fatalf("answer to %s: %q %v, want %q", tag, e.Body, err, want)
	}
}

func agentState(r *runner) agentStatus { return r.status().Agents[0] }

func awaitState(t *testing.T, r *runner, want string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); agentState(r).State != want; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("state %+v, want %s", agentState(r), want)
		}
	}
}

func TestOnDemandAgentEndsIdleAndStartsForAMessage(t *testing.T) {
	r, b, work := onDemandFixture(t, map[string]any{"start": "on-demand", "idle": "300ms"})
	awaitState(t, r, "on demand")
	if line := statusLine(r.status()); !strings.HasPrefix(line, "ok:") || !strings.Contains(line, "1 on demand (fixture)") {
		t.Errorf("health line %q", line)
	}
	// Others see an agent that can take a message, and it answers for itself
	// without a start.
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		rec, known := b.Lookup("owner@h", "#fixture@h")
		if !known {
			t.Fatal("no record")
		}
		if rec.Readers != nil && *rec.Readers > 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("no reader while the agent is off: ls would leave it out")
		}
	}
	before, _ := os.ReadFile(filepath.Join(work, "starts"))
	ask(t, b, "", "status")
	answer(t, b, "status", "ok: on demand, starts when a message waits", 5*time.Second)
	if now, _ := os.ReadFile(filepath.Join(work, "starts")); string(now) != string(before) {
		t.Fatalf("a status ask started it: %s, was %s", now, before)
	}
	ask(t, b, "one", "")
	answer(t, b, "one", "did one", 10*time.Second)
	awaitState(t, r, "on demand")
}

// The message that comes after the process has decided to end is the one that
// could be lost.
func TestOnDemandMessageDuringTheExitIsAnswered(t *testing.T) {
	r, b, work := onDemandFixture(t, map[string]any{"start": "on-demand", "idle": "300ms"})
	awaitState(t, r, "on demand")
	hold := filepath.Join(work, "hold")
	if err := os.WriteFile(hold, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ask(t, b, "first", "")
	answer(t, b, "first", "did first", 10*time.Second)
	await(t, filepath.Join(work, "ending"), "e", 10*time.Second)
	ask(t, b, "late", "")
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	answer(t, b, "late", "did late", 10*time.Second)
}

// Work longer than the idle time is finished; a message that comes meanwhile
// starts the process that had ended, and does not wait for the long one.
func TestOnDemandLongWorkIsFinishedAndTheMissingProcessStarts(t *testing.T) {
	r, b, _ := onDemandFixture(t, map[string]any{"start": "on-demand", "idle": "300ms", "processes": 2})
	awaitState(t, r, "on demand")
	ask(t, b, "long", "")
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		r.mu.Lock()
		k := r.served["#fixture@h"].kept
		r.mu.Unlock()
		if n, _ := k.snapshot(); n == 1 && k.idling() {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the free process did not end while the other worked")
		}
	}
	ask(t, b, "short", "")
	answer(t, b, "short", "did short", 1200*time.Millisecond)
	answer(t, b, "long", "did long", 10*time.Second)
}

// The host turns it off with null, for an agent that is off at that moment too.
func TestOnDemandTurnedOffByTheHostStartsTheAgent(t *testing.T) {
	r, _, _ := onDemandFixture(t, map[string]any{"start": "on-demand", "idle": "300ms"})
	awaitState(t, r, "on demand")
	if err := os.MkdirAll(filepath.Join(r.host, "fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.host, "fixture", "agent.json"), []byte(`{"start": null}`), 0600); err != nil {
		t.Fatal(err)
	}
	r.reload()
	awaitState(t, r, "running")
	time.Sleep(600 * time.Millisecond)
	if a := agentState(r); a.State != "running" {
		t.Fatalf("always on after null: %+v", a)
	}
}

func TestStartIsRefusedWhereItMeansNothing(t *testing.T) {
	for want, a := range map[string]agentFile{
		"not on-demand":           {Command: "x", Description: "d", Serves: "itself", Start: "later"},
		"goes with serves itself": {Command: "x", Description: "d", Start: "on-demand"},
	} {
		if _, err := a.check(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("start %q serves %q: %v, want %q", a.Start, a.Serves, err, want)
		}
	}
}
