package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/sandbox"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

func TestRunReceiptsOnlyForSlowScripts(t *testing.T) {
	saved := transport
	defer func() { transport = saved }()
	t.Setenv("AGENT_BUS_TOKEN", "fixture")
	for _, tc := range []struct {
		name, delay string
		count       int
	}{{"fast", "0.1", 1}, {"slow", "3", 2}, {"stalled ack", "3", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			posts := make(chan protocol.Envelope, 8)
			ackAt := make(chan time.Time, 1)
			cancelled := make(chan struct{})
			release := make(chan struct{})
			server := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/secret" { // an agent with no bus secret
					http.NotFound(w, r)
					return
				}
				if r.URL.Path == "/config" {
					w.Write([]byte("null"))
					return
				}
				var e protocol.Envelope
				if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
					t.Error(err)
					return
				}
				posts <- e
				if e.Receipt == protocol.ReceiptAck {
					ackAt <- time.Now()
					if tc.name == "stalled ack" {
						select {
						case <-r.Context().Done():
							close(cancelled)
						case <-release:
						}
					}
				}
				w.Write([]byte(`{}`))
			}))
			defer server.Close()
			defer close(release)
			transport = func() (*http.Client, string) { return server.Client(), server.URL }
			dir := t.TempDir()
			script := filepath.Join(dir, "reply.sh")
			if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep "+tc.delay+"\nprintf answer\n"), 0700); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			deadline := start.Add(10 * time.Second)
			if tc.name == "stalled ack" {
				deadline = start.Add(2500 * time.Millisecond)
			}
			handle(agent{Name: "#fixture@h", Script: script, Algo: algoArgs, box: sandbox.Off{}, work: dir, say: io.Discard}, protocol.Envelope{ID: "fixture", From: "caller@h", Deadline: deadline})
			if len(posts) != tc.count {
				t.Fatalf("want exactly %d messages, got %d", tc.count, len(posts))
			}
			if tc.name == "stalled ack" {
				select {
				case <-cancelled:
				case <-time.After(time.Second):
					t.Fatal("ack transport did not cancel at caller deadline")
				}
				if time.Since(start) > 4*time.Second {
					t.Fatal("stalled ack delayed completion beyond the script")
				}
				if e := <-posts; e.Receipt != protocol.ReceiptAck {
					t.Fatalf("expected only attempted ack, got %+v", e)
				}
				return
			}

			if tc.count == 2 {
				if e := <-posts; e.Receipt != protocol.ReceiptAck {
					t.Fatalf("first message is not ack: %+v", e)
				}
				if at := <-ackAt; at.Sub(start) < 1900*time.Millisecond {
					t.Fatalf("ack arrived before slow threshold: %s", at.Sub(start))
				}
			}
			if e := <-posts; e.Receipt != "" || e.Body != "answer" || e.Re != "fixture" {
				t.Fatalf("last message is not answer: %+v", e)
			}
		})
	}
}

// Whoever gets the answer must be able to tell it from a request, whichever way it came about.
func TestRunMarksEveryAnswerAsOne(t *testing.T) {
	saved := transport
	defer func() { transport = saved }()
	t.Setenv("AGENT_BUS_TOKEN", "fixture")
	for _, tc := range []struct{ name, ask, broken, body string }{
		{"the script's", "", "", "answer"},
		{"an ask's", protocol.AskMCP, "", `{"tools":[]}`},
		{"no configuration", "", "/config", "error: configuration unavailable"},
		{"no secret", "", "/secret", "error: bus secret unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent []protocol.Envelope
			server := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == tc.broken:
					w.WriteHeader(http.StatusForbidden)
				case r.URL.Path == "/secret":
					http.NotFound(w, r)
				case r.URL.Path == "/config":
					w.Write([]byte("null"))
				default:
					var e protocol.Envelope
					if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
						t.Error(err)
					}
					sent = append(sent, e)
					w.Write([]byte(`{}`))
				}
			}))
			defer server.Close()
			transport = func() (*http.Client, string) { return server.Client(), server.URL }
			dir := t.TempDir()
			script := filepath.Join(dir, "reply.sh")
			if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf answer\n"), 0700); err != nil {
				t.Fatal(err)
			}
			handle(agent{Name: "#fixture@h", Script: script, Algo: algoArgs, box: sandbox.Off{}, work: dir, say: io.Discard}, protocol.Envelope{
				ID: "m1", From: "caller@h", Ask: tc.ask, ReplyTo: &protocol.ReplyTo{Name: "#third@h", Topic: "t", Tag: "1"}})
			if len(sent) != 1 || sent[0].Body != tc.body || sent[0].Re != "m1" || sent[0].To != "#third@h" || sent[0].Receipt != "" {
				t.Fatalf("sent %+v", sent)
			}
		})
	}
}

// An answer is news about a request, like a receipt: the script isn't run on
// it. A request runs the script whatever else it carries.
func TestRunDoesNotRunOnAnAnswer(t *testing.T) {
	b := core.New()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	daemon := api.New(b, tokens, "owner@h")
	defer daemon.Close()
	server := httptest.NewServer(daemon.Handler())
	defer server.Close()
	const self = "#script@h"
	if _, err := b.Register(protocol.Record{Name: self, Kind: protocol.KindAgent, Owner: "owner@h"}); err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue(self)
	if err != nil {
		t.Fatal(err)
	}
	cliProtocolTransport(t, server)
	t.Setenv("AGENT_BUS_TOKEN", token)
	dir := t.TempDir()
	runs, script := filepath.Join(dir, "runs"), filepath.Join(dir, "answer.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"$AGENT_BUS_MESSAGE_ID\" >>"+runs+"\necho 'an answer'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	ag := agent{Name: self, Script: script, Algo: algoArgs, Instances: 1, box: sandbox.Off{}, work: dir, say: &log}
	var want []string
	for _, e := range []protocol.Envelope{
		{Re: "earlier", Topic: "t", Tag: "1"},
		{Re: "earlier", Topic: "t", Tag: "1", Ask: protocol.AskMCP},
		{Re: "earlier", ReplyTo: &protocol.ReplyTo{Name: self, Topic: "t", Tag: "4"}},
		// A person's Reply in a chat reaches the agent like this.
		{Re: "earlier", ReplyTo: &protocol.ReplyTo{Name: "owner@h", Topic: "t", Tag: "2"}},
		// And a session's `reply` like this.
		{Topic: "t", Tag: "3"},
	} {
		e.From, e.To = "owner@h", self
		if e.Ask == "" {
			e.Body = "a request"
		}
		sent, err := b.Send(e)
		if err != nil {
			t.Fatal(err)
		}
		if e.Tag != "1" {
			want = append(want, sent.ID)
		}
	}
	// The one reader, until its inbox is empty.
	for range 10 {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		e, err := b.Consume(ctx, self, "", "", false, false)
		cancel()
		if err != nil {
			break
		}
		handle(ag, e)
	}
	raw, err := os.ReadFile(runs)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(raw)); !slices.Equal(got, want) {
		t.Fatalf("the script ran %d times, for %v; want %d, for %v", len(got), got, len(want), want)
	}
	if n := strings.Count(log.String(), "is an answer; not run"); n != 3 {
		t.Fatalf("the log names %d answers, want 3:\n%s", n, log.String())
	}
}
