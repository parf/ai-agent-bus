package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// Whoever gets an answer must be able to tell it from a request, and one the
// daemon refuses is said in the log.
func TestTheRunnersAnswersNameTheRequest(t *testing.T) {
	var sent []protocol.Envelope
	refuse := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e protocol.Envelope
		if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
			t.Error(err)
		}
		sent = append(sent, e)
		if refuse {
			http.Error(w, "far/#x is a mounted name", http.StatusBadRequest)
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer server.Close()
	var log bytes.Buffer
	r := &runner{name: "#runner@h", say: &log, bus: &client{http: server.Client(), base: server.URL, token: "t"}}
	e := protocol.Envelope{ID: "m1", From: "caller@h", To: "#script@h", Topic: "t", Tag: "1"}
	r.answerAs(r.bus, e, "the agent's")
	r.answer(e, "the runner's")
	e.ReplyTo = &protocol.ReplyTo{Name: "#third@h", Topic: "elsewhere", Tag: "2"}
	r.answerAs(r.bus, e, "redirected")
	if len(sent) != 3 {
		t.Fatalf("sent %d messages, want 3", len(sent))
	}
	for i, to := range []string{"caller@h", "caller@h", "#third@h"} {
		if sent[i].To != to || sent[i].Re != "m1" || sent[i].Receipt != "" {
			t.Fatalf("answer %d: %+v", i, sent[i])
		}
	}
	refuse = true
	r.answerAs(r.bus, e, "refused")
	r.answer(e, "refused")
	if got := log.String(); len(sent) != 5 || strings.Count(got, "could not answer m1: far/#x is a mounted name") != 2 {
		t.Fatalf("after %d sends the log says %q", len(sent), got)
	}
}

// An answer is news about a request, like a receipt: the script isn't run on
// it. A request runs the script whatever else it carries.
func TestAScriptAgentDoesNotRunOnAnAnswer(t *testing.T) {
	runs := filepath.Join(t.TempDir(), "runs")
	log := &lockedOutput{}
	_, b, _ := configurationFixtureOutput(t, "", `echo "$AGENT_BUS_MESSAGE_ID" >>`+runs+`; echo "an answer"`, log)
	const self = "#fixture@h"
	send := func(e protocol.Envelope) string {
		t.Helper()
		e.From, e.To = "owner@h", self
		if e.Ask == "" {
			e.Body = "a request"
		}
		sent, err := b.Send(e)
		if err != nil {
			t.Fatal(err)
		}
		return sent.ID
	}
	send(protocol.Envelope{Re: "earlier", Topic: "t", Tag: "1"})
	send(protocol.Envelope{Re: "earlier", Topic: "t", Tag: "1", Ask: protocol.AskMCP})
	want := []string{
		send(protocol.Envelope{Re: "earlier", ReplyTo: &protocol.ReplyTo{Name: self, Topic: "t", Tag: "4"}}),
		// A person's Reply in a chat reaches the agent like this.
		send(protocol.Envelope{Re: "earlier", ReplyTo: &protocol.ReplyTo{Name: "owner@h", Topic: "t", Tag: "2"}}),
		// And a session's `reply` like this.
		send(protocol.Envelope{Topic: "t", Tag: "3"}),
	}
	send(protocol.Envelope{Re: "earlier", Receipt: protocol.ReceiptDone})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, tag := range []string{"2", "3"} {
		if e, err := b.Consume(ctx, "owner@h", "t", tag, false, false); err != nil || e.Body != "an answer" {
			t.Fatalf("the request tagged %s: answer %+v, %v", tag, e, err)
		}
	}
	const notRun = "is an answer; not run"
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && strings.Count(log.String(), notRun) < 3; {
		time.Sleep(10 * time.Millisecond)
	}
	raw, err := os.ReadFile(runs)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(raw)); !slices.Equal(got, want) {
		t.Fatalf("the script ran %d times, for %v; want %d, for %v", len(got), got, len(want), want)
	}
	if n := strings.Count(log.String(), notRun); n != 3 {
		t.Fatalf("the log names %d answers, want 3:\n%s", n, log.String())
	}
}

// The runner's own inbox keeps the same rule.
func TestTheRunnerDoesNotActOnAnAnswer(t *testing.T) {
	r, b, _ := configurationFixture(t, "", "echo fixture")
	for _, tc := range []struct {
		name    string
		e       protocol.Envelope
		answers int
	}{
		{"an answer", protocol.Envelope{Re: "earlier", Body: "status"}, 0},
		{"an answer that asks", protocol.Envelope{Re: "earlier", Ask: protocol.AskHelp}, 0},
		{"a receipt", protocol.Envelope{Re: "earlier", Receipt: protocol.ReceiptAck}, 0},
		{"a request", protocol.Envelope{Body: "status"}, 1},
		{"a Reply that wants an answer", protocol.Envelope{Re: "earlier", Body: "status", ReplyTo: &protocol.ReplyTo{Name: "owner@h", Topic: "t"}}, 1},
	} {
		tc.e.ID, tc.e.From, tc.e.To, tc.e.Topic = "0123456789abcdef", "owner@h", r.name, "t"
		r.handle(tc.e)
		got := 0
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			_, err := b.Consume(ctx, "owner@h", "t", "", false, false)
			cancel()
			if err != nil {
				break
			}
			got++
		}
		if got != tc.answers {
			t.Errorf("%s: %d answers, want %d", tc.name, got, tc.answers)
		}
	}
}
