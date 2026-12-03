package main

import (
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/capabilities"
)

// The runner leg of the capability list's drift check
// (Plans/R1.1/admin-mcp.md#how-drift-is-caught): every verb in the runner's
// table, body call or ask, is offered by a capability or named as not exposed,
// and the list names no verb the table no longer has.
func tableVerbs() []string {
	var names []string
	for _, verb := range runnerVerbs {
		names = append(names, verb.name)
	}
	return names
}

func TestEveryRunnerVerbIsOfferedOrNotExposed(t *testing.T) {
	l, err := capabilities.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range l.Diff(capabilities.Verbs, tableVerbs()) {
		t.Error(p)
	}
}

// A renamed verb fails the check, naming both its old and new name.
func TestARenamedVerbFailsTheCheck(t *testing.T) {
	l, err := capabilities.Load()
	if err != nil {
		t.Fatal(err)
	}
	names := tableVerbs()
	for i, name := range names {
		if name == "restart" {
			names[i] = "bounce"
		}
	}
	got := strings.Join(l.Diff(capabilities.Verbs, names), "\n")
	for _, want := range []string{`names verb "restart", which the core no longer has`, `has verb "bounce"`} {
		if !strings.Contains(got, want) {
			t.Errorf("a renamed verb is not named as %q: %q", want, got)
		}
	}
}
