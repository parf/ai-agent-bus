package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/capabilities"
)

// The CLI leg of the capability list's drift check
// (Plans/R1.1/admin-mcp.md#how-drift-is-caught): every command in the help
// table is offered by a capability or named as not exposed, and the list names
// no command the table no longer has.
func cliCommands() []string {
	var names []string
	for _, group := range commandGroups {
		for _, c := range group.commands {
			names = append(names, c.name)
		}
	}
	return names
}

func TestEveryCommandIsOfferedOrNotExposed(t *testing.T) {
	l, err := capabilities.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cliCommands()) < 20 {
		t.Fatalf("read only %d commands from the help table", len(cliCommands()))
	}
	for _, p := range l.Diff(capabilities.Commands, cliCommands()) {
		t.Error(p)
	}
}

// A renamed command fails the check, naming both its old and new name.
func TestARenamedCommandFailsTheCheck(t *testing.T) {
	l, err := capabilities.Load()
	if err != nil {
		t.Fatal(err)
	}
	names := cliCommands()
	i := slices.Index(names, "register")
	if i < 0 {
		t.Fatal("no register command to rename")
	}
	names[i] = "enlist"
	got := strings.Join(l.Diff(capabilities.Commands, names), "\n")
	for _, want := range []string{`names command "register", which the core no longer has`, `has command "enlist"`} {
		if !strings.Contains(got, want) {
			t.Errorf("a renamed command is not named as %q: %q", want, got)
		}
	}
}
