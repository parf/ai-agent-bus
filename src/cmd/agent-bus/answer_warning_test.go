package main

import (
	"encoding/json"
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

func TestAnswerWarningCallReadsWhileChecking(t *testing.T) {
	reading := make(chan struct{})
	var checked atomic.Bool
	server := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/status":
			fmt.Fprint(w, `{"you":"#me"}`)
		case "/lookup":
			fmt.Fprintf(w, `{"name":%q,"kind":"agent"}`, r.URL.Query().Get("name"))
		case "/send":
			fmt.Fprint(w, `{"from":"#me","to":"#peer","message_id":"ok"}`)
		case "/may-send":
			select {
			case <-reading:
				checked.Store(true)
			case <-r.Context().Done():
				t.Error("check blocked consume")
				return
			}
			fmt.Fprint(w, `{"who":"#peer","may_send":false}`)
		case "/consume":
			close(reading)
			<-r.Context().Done()
		default:
			t.Error(r.URL)
		}
	}))
	defer server.Close()
	_, stderr, err := cliStdin(t, server.URL, "t", "", "call", "#peer", "question", "--wait", "500ms")
	if err == nil || !checked.Load() || !strings.Contains(stderr, "#peer may not answer #me") || !strings.Contains(stderr, "no answer within") {
		t.Fatalf("checked=%v stderr=%s err=%v", checked.Load(), stderr, err)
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
