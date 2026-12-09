package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

const fixtureMCPTools = `{"tools":[{"name":"read","inputSchema":{"type":"object"}}]}`

func TestRunnerPublishesOnlyValidMCPToolLists(t *testing.T) {
	r, b, script := configurationFixture(t, "", `[ "$AGENT_BUS_ASK" = mcp ] && cat "$0.answer"`)
	name := "#fixture@h"
	as := r.served[name].bus
	if _, err := b.Manage(name, core.Management{Name: name, AddToSet: &core.ListDelta{Tags: []string{"operator"}}}); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(filepath.Dir(script), "agent.json")
	if err := os.WriteFile(manifest, mustJSON(map[string]any{
		"description": "MCP fixture", "command": "/bin/sh " + script, "help": "native", "tags": []string{"mcp"},
	}), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		phase string
		body  string
		list  bool
	}{
		{"initial malformed answer", `{"tools":[{"name":"read"}]}`, false},
		{"valid answer", fixtureMCPTools, true},
		{"invalid after reload", `{"tools":[{"name":"read","inputSchema":{"type":"array"}}]}`, false},
		{"valid after reload", fixtureMCPTools, true},
		{"empty after reload", `{"tools":[]}`, false},
	} {
		t.Run(tt.phase, func(t *testing.T) {
			if err := os.WriteFile(script+".answer", []byte(tt.body), 0600); err != nil {
				t.Fatal(err)
			}
			r.reload()
			waitForMCPRefresh(t, r, name)
			raw, code, err := as.do(r.ctx, "GET", "/ls", url.Values{"tag": {"mcp"}}, nil)
			var records []protocol.Record
			if err != nil || code != http.StatusOK || json.Unmarshal(raw, &records) != nil {
				t.Fatalf("list mcp: %d %s %v", code, raw, err)
			}
			listed := slices.ContainsFunc(records, func(rec protocol.Record) bool { return rec.Name == name })
			if listed != tt.list {
				t.Fatalf("%s listed for mcp = %t, want %t", name, listed, tt.list)
			}
			if rec, ok := b.Lookup(name, name); !ok || !slices.Contains(rec.Tags, "operator") {
				t.Fatalf("lost the operator tag: %+v", rec.Tags)
			}
		})
	}
}

func TestRunnerDiscoversMCPOnAKeptAgent(t *testing.T) {
	r, b, script := configurationFixture(t, "itself", "exec /bin/sleep 30")
	name := "#fixture@h"
	as := r.served[name].bus
	if err := os.WriteFile(filepath.Join(filepath.Dir(script), "agent.json"), mustJSON(map[string]any{
		"description": "Kept MCP fixture", "command": "/bin/sh " + script, "help": "native", "serves": "itself",
	}), 0600); err != nil {
		t.Fatal(err)
	}
	r.reload()
	ctx, cancel := context.WithTimeout(r.ctx, 3*time.Second)
	defer cancel()
	answered := make(chan error, 1)
	go func() {
		e, got, err := as.next(ctx, 3*time.Second, "", false)
		if err != nil || !got || e.Ask != protocol.AskMCP || e.ReplyTo == nil {
			answered <- fmt.Errorf("kept reader did not get an MCP ask: got %t, ask %q, error %v", got, e.Ask, err)
			return
		}
		back, topic, tag := route(e)
		answered <- as.postContext(ctx, "/send", protocol.Envelope{
			To: back, Topic: topic, Tag: tag, Re: e.ID, Body: fixtureMCPTools,
		}, nil)
	}()
	if err := <-answered; err != nil {
		t.Fatal(err)
	}
	waitForMCPRefresh(t, r, name)
	if rec, ok := b.Lookup(name, name); !ok || !slices.Contains(rec.Tags, "mcp") {
		t.Fatalf("kept agent's tools did not produce the mcp tag: %v", rec.Tags)
	}
}

func waitForMCPRefresh(t *testing.T, r *runner, name string) {
	t.Helper()
	end := time.Now().Add(2 * time.Second)
	for time.Now().Before(end) {
		r.mu.Lock()
		s := r.served[name]
		done := s != nil && s.mcpProbe == nil
		r.mu.Unlock()
		if done {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("MCP refresh for %s did not finish", name)
}

func TestMCPProbeRequiresTheAgentsCorrelatedAnswer(t *testing.T) {
	var sent protocol.Envelope
	seen := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/send":
			if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
				t.Error(err)
			}
			if sent.To != "#agent@h" || sent.Ask != protocol.AskMCP || sent.Body != "" ||
				sent.Wait == "" || sent.TTL == "" || sent.ReplyTo == nil || sent.ReplyTo.Name != sent.To ||
				sent.ReplyTo.Topic == sent.Topic || sent.ReplyTo.Tag == sent.Tag {
				t.Errorf("not a held MCP self-ask: %+v", sent)
			}
			_, _ = w.Write([]byte(`{"message_id":"asked"}`))
		case "/consume":
			seen++
			reply := protocol.Envelope{From: sent.To, To: sent.To, Re: "asked", Body: fixtureMCPTools}
			switch seen {
			case 1:
				reply.Re = "another-message"
			case 2:
				reply.From = "#other@h"
			default:
				reply.Body = `{"tools":[]}`
			}
			_ = json.NewEncoder(w).Encode(reply)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	as := &client{http: server.Client(), base: server.URL}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if probeMCP(ctx, as, "#agent@h") {
		t.Fatal("an unrelated MCP reply supplied a tag")
	}
}
