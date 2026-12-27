package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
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
		"description": "MCP fixture", "command": "/bin/sh " + script, "help": "native", "asks": []string{"mcp"}, "tags": []string{"mcp"},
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

func TestRunnerClearsMCPTagWhenAPackageStopsOfferingTools(t *testing.T) {
	for _, change := range []string{"drop native help", "disable asks"} {
		for _, mode := range []string{"reload", "restart"} {
			t.Run(change+"/"+mode, func(t *testing.T) {
				const name = "#fixture@h"
				r, b, script := configurationFixture(t, "", `[ "$AGENT_BUS_ASK" = mcp ] && printf '%s' '`+fixtureMCPTools+`'`)
				if _, err := b.Manage(name, core.Management{Name: name, AddToSet: &core.ListDelta{Tags: []string{"operator"}}}); err != nil {
					t.Fatal(err)
				}
				manifest := filepath.Join(filepath.Dir(script), "agent.json")
				fields := map[string]any{"description": "MCP fixture", "command": "/bin/sh " + script, "help": "native", "asks": []string{"mcp"}}
				if err := os.WriteFile(manifest, mustJSON(fields), 0600); err != nil {
					t.Fatal(err)
				}
				r.reload()
				waitForMCPRefresh(t, r, name)
				if rec, ok := b.Lookup(name, name); !ok || !slices.Contains(rec.Tags, "mcp") {
					t.Fatalf("native answer did not add mcp: %v", rec.Tags)
				}

				if change == "drop native help" {
					delete(fields, "help")
				} else {
					fields["asks"] = []string{}
				}
				if err := os.WriteFile(manifest, mustJSON(fields), 0600); err != nil {
					t.Fatal(err)
				}
				if mode == "restart" {
					// A new runner loads the same package and token files.
					// The daemon and its previously discovered tag survive.
					r.mu.Lock()
					r.stop(name, r.served[name], "restart the fixture runner")
					r.mu.Unlock()
					r = &runner{
						ctx: t.Context(), say: io.Discard, served: make(map[string]*served),
						name: r.name, person: r.person, realm: r.realm, host: r.host, agents: r.agents,
						addr: r.addr, bus: r.bus,
					}
					t.Cleanup(r.stopKept)
				}
				r.reload()
				waitForMCPRefresh(t, r, name)
				if rec, ok := b.Lookup(name, name); !ok || slices.Contains(rec.Tags, "mcp") || !slices.Contains(rec.Tags, "operator") {
					t.Fatalf("want the operator tag without stale mcp, got %v", rec.Tags)
				}
			})
		}
	}
}

func TestRunnerDiscoversMCPOnAKeptAgent(t *testing.T) {
	r, b, script := configurationFixture(t, "itself", "exec /bin/sleep 30")
	name := "#fixture@h"
	as := r.served[name].bus
	if err := os.WriteFile(filepath.Join(filepath.Dir(script), "agent.json"), mustJSON(map[string]any{
		"description": "Kept MCP fixture", "command": "/bin/sh " + script, "help": "native", "asks": []string{"mcp"}, "serves": "itself",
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
		done := s != nil && r.mcpProbes[name] == nil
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
	if hasTools, answered := probeMCP(ctx, as, "#agent@h"); hasTools || !answered {
		t.Fatalf("want only the correlated empty reply, got tools=%t answered=%t", hasTools, answered)
	}
}

func TestRunnerPreservesMCPTagWithoutAnAnswer(t *testing.T) {
	for _, phase := range []string{"send refused", "consume refused", "consume timed out"} {
		t.Run(phase, func(t *testing.T) {
			var tagged, attempted atomic.Bool
			tagged.Store(true)
			r, s := mcpRefreshFixture(t, func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case "/send":
					if phase == "send refused" {
						attempted.Store(true)
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					_, _ = io.WriteString(w, `{"message_id":"asked"}`)
				case "/consume":
					attempted.Store(true)
					if phase == "consume timed out" {
						select {
						case <-req.Context().Done():
						case <-t.Context().Done():
						}
						return
					}
					w.WriteHeader(http.StatusServiceUnavailable)
				case "/lookup":
					_, _ = io.WriteString(w, `{"tags":["mcp"]}`)
				case "/manage":
					tagged.Store(false)
					_, _ = io.WriteString(w, `{}`)
				default:
					t.Errorf("unexpected path %s", req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			r.mu.Lock()
			r.refreshMCP(t.Context(), s, 250*time.Millisecond)
			r.mu.Unlock()
			waitForMCPRefresh(t, r, s.name)
			if !attempted.Load() || !tagged.Load() {
				t.Fatalf("attempted=%t, previously verified tag still present=%t", attempted.Load(), tagged.Load())
			}
		})
	}
}

func TestRunnerNeverProbesAnUndeclaredMCPAsk(t *testing.T) {
	var sends, removals atomic.Int32
	r, s := mcpRefreshFixture(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/send":
			sends.Add(1)
			http.Error(w, "unexpected ask", http.StatusBadRequest)
		case "/lookup":
			_, _ = io.WriteString(w, `{"tags":["mcp"]}`)
		case "/manage":
			removals.Add(1)
			_, _ = io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected path %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	s.in.Agent.Asks = []string{"status"}
	r.mu.Lock()
	r.refreshMCP(t.Context(), s, time.Second)
	r.mu.Unlock()
	waitForMCPRefresh(t, r, s.name)
	if sends.Load() != 0 || removals.Load() != 1 {
		t.Fatalf("got %d asks and %d stale-tag removals; want no asks and one removal", sends.Load(), removals.Load())
	}
}

func TestRunnerMCPRefreshDoesNotHoldConfigLockDuringHTTP(t *testing.T) {
	for _, path := range []string{"/lookup", "/manage"} {
		t.Run(path, func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})
			var manages atomic.Int32
			var blocked atomic.Bool
			defer close(release)
			r, s := mcpRefreshFixture(t, func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == path && blocked.CompareAndSwap(false, true) {
					close(entered)
					<-release
				}
				switch req.URL.Path {
				case "/send":
					_, _ = io.WriteString(w, `{"message_id":"asked"}`)
				case "/consume":
					_ = json.NewEncoder(w).Encode(protocol.Envelope{From: "#agent@h", To: "#agent@h", Re: "asked", Body: fixtureMCPTools})
				case "/lookup":
					_, _ = io.WriteString(w, `{"tags":[]}`)
				case "/manage":
					manages.Add(1)
					_, _ = io.WriteString(w, `{}`)
				default:
					t.Errorf("unexpected path %s", req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			r.mu.Lock()
			r.refreshMCP(t.Context(), s, time.Second)
			probe := r.mcpProbes[s.name]
			r.mu.Unlock()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatalf("the probe never reached %s", path)
			}
			if !r.mu.TryLock() {
				t.Fatalf("runner configuration was locked during %s", path)
			}
			if path == "/lookup" {
				// Drop native help while its old lookup is still completing.
				s.in.Agent.Help = ""
				r.refreshMCP(t.Context(), s, time.Second)
			}
			r.mu.Unlock()
			// Unblock the request on function return, even on assertion
			// failure. For a superseded lookup, joining its probe first
			// proves the canceled lookup did not admit a write.
			if path == "/lookup" {
				select {
				case <-probe.done:
				case <-time.After(time.Second):
					t.Fatal("a superseded lookup kept its probe alive")
				}
				waitForMCPRefresh(t, r, s.name)
				if n := manages.Load(); n != 0 {
					t.Fatalf("superseded probe published %d updates", n)
				}
			}
		})
	}
}

func mcpRefreshFixture(t *testing.T, handler http.HandlerFunc) (*runner, *served) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	s := &served{name: "#agent@h", bus: &client{http: server.Client(), base: server.URL}}
	s.in.Agent.Help = "native"
	s.in.Agent.Asks = []string{"mcp"}
	return &runner{say: io.Discard, served: map[string]*served{s.name: s}}, s
}

func TestSlowMCPProbeDoesNotDelayStartOrReload(t *testing.T) {
	r, _, script := configurationFixture(t, "itself", "exec /bin/sleep 30")
	name := "#fixture@h"
	as := r.served[name].bus
	r.mu.Lock()
	r.stop(name, r.served[name], "start the native help fixture")
	r.mu.Unlock()
	if err := os.WriteFile(filepath.Join(filepath.Dir(script), "agent.json"), mustJSON(map[string]any{
		"description": "Slow MCP fixture", "command": "/bin/sh " + script, "help": "native", "asks": []string{"mcp"}, "serves": "itself",
	}), 0600); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"start", "reload"} {
		t.Run(phase, func(t *testing.T) {
			applied := make(chan struct{})
			go func() {
				r.reload()
				close(applied)
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second) // the runner's own read ends first
			defer cancel()
			e, got, err := as.next(ctx, 5*time.Second, "", false)
			if err != nil || !got || e.Ask != protocol.AskMCP {
				t.Fatalf("slow agent did not receive the probe: got %t, ask %q, error %v", got, e.Ask, err)
			}
			// The kept agent leaves this request unanswered.
			select {
			case <-applied:
			case <-ctx.Done():
				t.Fatalf("%s waited for an unanswered probe", phase)
			}
			r.mu.Lock()
			pending := r.mcpProbes[name] != nil
			r.mu.Unlock()
			if !pending {
				t.Fatalf("%s returned after the probe finished", phase)
			}
		})
	}
}
