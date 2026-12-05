package main

import (
	"testing"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// MACP1 slice 2: two people on one Mac, one with a dotted login. A visitor
// other than the runner's own person cannot open, read jobs from, ask or stop
// that person's runner, whatever the action; the check is the existing owner
// rule, tested here for every action and near-miss name.
func TestAskAIRefusesEveryActionFromAnotherVisitor(t *testing.T) {
	r := &runner{name: "#runner/first.last-user@h", person: "first.last", realm: "h"}
	const refusal = "Ask AI is available only to this user-account runner's owner.\n" +
		"Use the account that owns this runner, or ask the node administrator to set up a runner for your own login.\n" + askai.RunnerSetupURL
	actions := []string{
		`{"action":"open"}`, `{"action":"open","runtime":"claude"}`, `{"action":"status"}`, `{"action":"renew"}`,
		`{"action":"reset"}`, `{"action":"compact"}`, `{"action":"stop"}`,
		`{"action":"prompt","job_id":"72300000-0000-4000-8000-000000000001","prompt":"q"}`,
		`{"action":"jobs"}`, `{"action":"watch-job","after":-1}`,
	}
	visitors := []struct {
		name string
		e    protocol.Envelope
	}{
		{"another person", protocol.Envelope{From: "ann", Roles: []string{"owner"}}},
		{"the undotted prefix", protocol.Envelope{From: "first", Roles: []string{"owner"}}},
		{"a longer name", protocol.Envelope{From: "first.last2", Roles: []string{"owner"}}},
		{"the person without the owner role", protocol.Envelope{From: "first.last", Roles: []string{"member"}}},
		{"sent to another runner", protocol.Envelope{From: "first.last", Roles: []string{"owner"}, OriginalTo: "#runner/ann-user@h"}},
		{"answered elsewhere", protocol.Envelope{From: "first.last", Roles: []string{"owner"}, ReplyTo: &protocol.ReplyTo{Name: "ann"}}},
	}
	for _, v := range visitors {
		for _, body := range actions {
			e := v.e
			e.Body = askai.Verb + " " + body
			// r.askAI is nil: a request that passed the check would reach it and panic.
			if got := r.askAIResult(t.Context(), e); got.State != askai.Failed || got.Message != refusal || got.Job != nil || got.Jobs != nil {
				t.Fatalf("%s, %s: %+v", v.name, body, got)
			}
		}
	}
}
