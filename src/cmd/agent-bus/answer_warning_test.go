package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

func TestAnswerWarningAfterAcceptance(t *testing.T) {
	b := core.New()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	daemon := api.New(b, tokens, "owner@h")
	defer daemon.Close()
	server := httptest.NewServer(daemon.Handler())
	defer server.Close()
	for _, rec := range []protocol.Record{
		{Name: "#ask@h", Kind: protocol.KindAgent, Owner: "owner@h"},
		{Name: "#peer@h", Kind: protocol.KindAgent, Owner: "owner@h", Allow: []string{"#ask@h", "#relay@h"}},
		{Name: "#relay@h", Kind: protocol.KindAgent, Owner: "owner@h", Allow: []string{"#ask@h"}, Subs: []string{"#peer@h"}},
		{Name: "#other@h", Kind: protocol.KindAgent, Owner: "owner@h", Allow: []string{"#ask@h"}},
		{Name: "#back@h", Kind: protocol.KindAgent, Owner: "owner@h", Allow: []string{"#peer@h", "#ask@h"}},
	} {
		if _, err := b.Register(rec); err != nil {
			t.Fatal(err)
		}
	}
	token, err := tokens.Issue("#ask@h")
	if err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		args []string
		warn string
	}{
		{[]string{"send", "#peer@h", "question"}, "#ask@h"},
		{[]string{"send", "#peer@h", "--help", "--reply-to", "#back@h"}, ""},
		{[]string{"send", "#peer@h", "--help", "--reply-to", "#other@h"}, "#other@h"},
		{[]string{"send", "#relay@h", "question"}, ""},
	} {
		out, stderr, err := cliStdin(t, server.URL, token, "", tc.args...)
		var sent protocol.SendResult
		if err != nil || json.Unmarshal([]byte(out), &sent) != nil || sent.ID == "" || sent.To != tc.args[1] {
			t.Fatalf("%v: %v stdout=%s stderr=%s", tc.args, err, out, stderr)
		}
		want := protocol.NoReadWaiting(sent.To) + "\n"
		if tc.warn != "" {
			want += "warning: #peer@h may not answer " + tc.warn + ". Check the reply address's Allow. Do not resend.\n"
		}
		if stderr != want || b.Status().Queued != i+1 {
			t.Fatalf("%v: queued=%d stderr=%s", tc.args, b.Status().Queued, stderr)
		}
	}
}

func TestAnswerWarningNeedsAnExplicitDecision(t *testing.T) {
	for _, tc := range []struct {
		test, result string
		code         int
	}{
		{"missing decision", `{"who":"#peer"}`, 200},
		{"other principal", `{"who":"#other","may_send":false}`, 200},
		{"unavailable", `{"who":"#peer","may_send":false}`, 503},
		{"timeout", "", 0},
	} {
		t.Run(tc.test, func(t *testing.T) {
			var sent, checked atomic.Int32
			server := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/send":
					sent.Add(1)
					fmt.Fprint(w, `{"from":"#me","to":"#peer","message_id":"ok"}`)
				case "/lookup":
					if sent.Load() != 1 {
						t.Error("lookup preceded send")
					}
					fmt.Fprint(w, `{"name":"#peer","kind":"agent"}`)
				case "/may-send":
					checked.Add(1)
					if r.URL.Query().Get("who") != "#peer" || r.URL.Query().Get("name") != "#me" {
						t.Error(r.URL)
					}
					if tc.code == 0 {
						select {
						case <-r.Context().Done():
						case <-time.After(2 * time.Second):
							t.Error("check was not cancelled")
						}
						return
					}
					w.WriteHeader(tc.code)
					fmt.Fprint(w, tc.result)
				default:
					t.Error(r.URL)
				}
			}))
			defer server.Close()
			out, stderr, err := cliStdin(t, server.URL, "t", "", "send", "#peer", "question")
			if err != nil || !strings.Contains(out, `"message_id":"ok"`) || stderr != "" || sent.Load() != 1 || checked.Load() != 1 {
				t.Fatalf("sent=%d checked=%d stdout=%s stderr=%s err=%v", sent.Load(), checked.Load(), out, stderr, err)
			}
		})
	}
}

func TestACallThatCannotBeAnsweredIsNotSent(t *testing.T) {
	b := core.New()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	daemon := api.New(b, tokens, "owner@h")
	defer daemon.Close()
	server := httptest.NewServer(daemon.Handler())
	defer server.Close()
	ask := protocol.Record{Name: "#ask@h", Kind: protocol.KindAgent, Owner: "owner@h"}
	for _, rec := range []protocol.Record{ask,
		{Name: "#peer@h", Kind: protocol.KindAgent, Owner: "owner@h", Allow: []string{"#ask@h", "#relay@h"}, Tags: []string{"crew"}},
		{Name: "#relay@h", Kind: protocol.KindAgent, Owner: "owner@h", Allow: []string{"#ask@h"}, Subs: []string{"#peer@h"}, Tags: []string{"crew"}},
	} {
		if _, err := b.Register(rec); err != nil {
			t.Fatal(err)
		}
	}
	token, err := tokens.Issue("#ask@h")
	if err != nil {
		t.Fatal(err)
	}
	const why = "#peer@h may not answer #ask@h, so nothing was sent: the Allow of #ask@h does not admit #peer@h, or #peer@h is not active. Use send instead if you need no answer."
	call := func(queued int, args ...string) (string, string) {
		t.Helper()
		out, stderr, err := cliStdin(t, server.URL, token, "", append([]string{"call", "--wait=300ms"}, args...)...)
		if err == nil || b.Status().Queued != queued {
			t.Fatalf("%v: err=%v queued=%d, not %d\n%s%s", args, err, b.Status().Queued, queued, out, stderr)
		}
		return out, stderr
	}
	for _, args := range [][]string{{"#peer@h", "question"}, {"#peer@h", "--help"}, {"--body", "#peer@h", "question"}} {
		if out, stderr := call(0, args...); out != "" || !strings.Contains(stderr, why) || strings.Contains(stderr, "check before") {
			t.Errorf("%v: %s%s", args, out, stderr)
		}
	}
	// One of the crew has fan-out and is asked as before.
	if out, _ := call(1, "--tagged=crew", "question"); !strings.Contains(out, "Refused:\n- #peer@h: "+why) || !strings.Contains(out, "No answer:\n- #relay@h: ") {
		t.Errorf("tagged: %s", out)
	}
	// An agent may always answer itself.
	if _, stderr, err := cliStdin(t, server.URL, token, "", "call", "#ask@h", "question", "--wait=300ms"); err != nil {
		t.Errorf("to itself: %v %s", err, stderr)
	}
	ask.Allow = []string{"#peer@h"}
	if _, err := b.Register(ask); err != nil {
		t.Fatal(err)
	}
	if _, stderr := call(2, "#peer@h", "question"); strings.Contains(stderr, "may not answer") {
		t.Errorf("with the Allow: %s", stderr)
	}
}

func TestACallIsSentUnlessTheAnswerIsSurelyRefused(t *testing.T) {
	const agent, no = `{"name":"#peer","kind":"agent"}`, `{"who":"#peer","may_send":false}`
	for _, tc := range []struct {
		test, me, to, lookup, may string
		code                      int
		checks                    int32
		sent                      bool
	}{
		{"a sure no", "#me", "#peer", agent, no, 200, 1, false},
		{"a yes", "#me", "#peer", agent, `{"who":"#peer","may_send":true}`, 200, 1, true},
		{"no decision", "#me", "#peer", agent, `{"who":"#peer"}`, 200, 1, true},
		{"about another", "#me", "#peer", agent, `{"who":"#other","may_send":false}`, 200, 1, true},
		{"unavailable", "#me", "#peer", agent, no, 503, 1, true},
		{"slow", "#me", "#peer", agent, "", 0, 1, true},
		{"unknown", "#me", "#peer", `{}`, no, 200, 0, true},
		{"an agent with deliver_to", "#me", "#peer", `{"name":"#peer","kind":"agent","route_allowed":false}`, no, 200, 0, true},
		{"fan-out", "#me", "#peer", `{"name":"#peer","kind":"agent","subs":["#x"]}`, no, 200, 0, true},
		{"the bus", "#me", "#bus", agent, no, 200, 0, true},
		{"over a mount", "#me", "#far:peer", agent, no, 200, 0, true},
		{"a queue", "#me", "jobs", agent, no, 200, 0, true},
		{"for a person", "alice", "#peer", agent, no, 200, 0, true},
	} {
		t.Run(tc.test, func(t *testing.T) {
			var sent, checked, looked atomic.Int32
			server := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/status":
					fmt.Fprintf(w, `{"you":%q}`, tc.me)
				case "/lookup":
					if name := r.URL.Query().Get("name"); name == tc.me {
						fmt.Fprintf(w, `{"name":%q,"kind":"agent"}`, name)
						return
					}
					looked.Add(1)
					fmt.Fprint(w, tc.lookup)
				case "/may-send":
					checked.Add(1)
					if sent.Load() != 0 || r.URL.Query().Get("name") != tc.me || r.URL.Query().Get("who") != "#peer" {
						t.Errorf("after %d sent: %s", sent.Load(), r.URL)
					}
					if tc.code == 0 {
						<-r.Context().Done()
						return
					}
					w.WriteHeader(tc.code)
					fmt.Fprint(w, tc.may)
				case "/send":
					sent.Add(1)
					fmt.Fprintf(w, `{"from":%q,"to":%q,"message_id":"ok"}`, tc.me, tc.to)
				case "/consume":
					fmt.Fprintf(w, `{"message_id":"a","from":%q,"to":%q,"body":"the answer"}`, tc.to, tc.me)
				default:
					t.Error(r.URL)
				}
			}))
			defer server.Close()
			out, stderr, err := cliStdin(t, server.URL, "t", "", "call", tc.to, "question", "--wait=5s", "--body")
			if checked.Load() != tc.checks || (sent.Load() == 1) != tc.sent {
				t.Fatalf("sent=%d checked=%d", sent.Load(), checked.Load())
			}
			if tc.me == "alice" && looked.Load() != 0 {
				t.Error("a person's call was asked about")
			}
			if tc.sent && (err != nil || out != "the answer\n" || stderr != "") || !tc.sent && (err == nil || out != "") {
				t.Errorf("err=%v stdout=%s stderr=%s", err, out, stderr)
			}
		})
	}
}

// A check that hangs takes half of a short wait at most, so the question is still asked.
func TestASlowCheckLeavesAShortWaitItsCall(t *testing.T) {
	var sent atomic.Int32
	server := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/status":
			fmt.Fprint(w, `{"you":"#me"}`)
		case r.URL.Path == "/lookup" && r.URL.Query().Get("name") == "#me":
			fmt.Fprint(w, `{"name":"#me","kind":"agent"}`)
		case r.URL.Path == "/send":
			sent.Add(1)
			fmt.Fprint(w, `{"from":"#me","to":"#peer","message_id":"ok"}`)
		default:
			<-r.Context().Done()
		}
	}))
	defer server.Close()
	_, stderr, err := cliStdin(t, server.URL, "t", "", "call", "#peer", "question", "--wait=190ms")
	if err == nil || sent.Load() != 1 || !strings.Contains(stderr, "no answer within 190ms (the work may have been done; check before you send it again)") {
		t.Fatalf("sent=%d stderr=%s err=%v", sent.Load(), stderr, err)
	}
}

func TestAnswerWarningOnlyDirectRequests(t *testing.T) {
	for _, e := range []protocol.Envelope{
		{From: "alice", To: "#peer"}, {From: "#me", To: "jobs"}, {From: "#me", To: "#bus"},
		{From: "#me", To: "#far:peer"}, {From: "#me", To: "#peer", Re: "x"}, {From: "#me", To: "#peer", Receipt: "ack"},
	} {
		e.ID = "id"
		if got := answerRoute(protocol.SendResult{Envelope: e}); got != "" {
			t.Errorf("unexpected route %q for %+v", got, e)
		}
	}
}

// An answer that comes before the call reads meets the caller's full inbox.
func TestCallSaysThatItsOwnInboxIsFull(t *testing.T) {
	b := core.New()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	daemon := api.New(b, tokens, "owner@h")
	defer daemon.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		daemon.Handler().ServeHTTP(w, r)
		if r.URL.Path != "/send" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		asked, err := b.Consume(ctx, "#peer@h", "", "", false, false)
		if err != nil {
			t.Error(err)
			return
		}
		if _, err := b.Send(protocol.Envelope{From: "#peer@h", To: "#ask@h", Topic: asked.Topic, Tag: asked.Tag, Body: "answer"}); !errors.Is(err, core.ErrFull) {
			t.Errorf("the answer to a full inbox: %v", err)
		}
	}))
	defer server.Close()
	for _, rec := range []protocol.Record{
		{Name: "#ask@h", Kind: protocol.KindAgent, Owner: "owner@h", Allow: []string{"#peer@h"}, Bound: 1},
		{Name: "#peer@h", Kind: protocol.KindAgent, Owner: "owner@h", Allow: []string{"#ask@h"}},
	} {
		if _, err := b.Register(rec); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Send(protocol.Envelope{From: "#peer@h", To: "#ask@h", Body: "old"}); err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue("#ask@h")
	if err != nil {
		t.Fatal(err)
	}
	_, stderr, err := cliStdin(t, server.URL, token, "", "call", "#peer@h", "question", "--wait", "2s")
	const lost = "the answer came, but your own inbox #ask@h is full (1 messages), so it was refused and is lost. The request may have been carried out, so check before you send it again. " +
		"Empty the inbox first: agent-bus consume --inbox='#ask@h' --follow"
	if err == nil || !strings.Contains(stderr, lost) {
		t.Fatalf("%v: %s", err, stderr)
	}
}
