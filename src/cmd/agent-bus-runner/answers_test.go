package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
