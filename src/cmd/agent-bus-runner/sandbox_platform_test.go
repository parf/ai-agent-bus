package main

import (
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/agentmeta"
)

// T-100: a desktop agent such as say runs with the sandbox off unless its entry
// says on, and macOS has no sandbox setting at all: a key there is refused by name.
func TestSandboxDefaultsForDesktopAgentsAndMacOS(t *testing.T) {
	desktop := agentFile{Needs: &agentmeta.Needs{Desktop: true}}
	r := &runner{}
	r.probe.Do(func() {}) // as a host whose sandbox works
	if box, why := r.sandboxFor(installed{Key: "say", Agent: desktop}); why != "" || box.Name() != "off" {
		t.Fatalf("say with no key: %v %s", box, why)
	}
	if box, why := r.sandboxFor(installed{Key: "say", Agent: desktop, Host: hostEntry{Sandbox: "on"}}); why != "" || box.Name() != "bwrap" {
		t.Fatalf("say with sandbox on: %v %s", box, why)
	}
	if box, why := r.sandboxFor(installed{Key: "db"}); why != "" || box.Name() != "bwrap" {
		t.Fatalf("an ordinary agent: %v %s", box, why)
	}

	old := runnerGOOS
	runnerGOOS = "darwin"
	defer func() { runnerGOOS = old }()
	for _, value := range []string{"on", "off"} {
		if err := checkSandboxKey("say", value); err == nil || !strings.Contains(err.Error(), "say: sandbox is not a setting on macOS") {
			t.Fatalf("darwin sandbox %q: %v", value, err)
		}
		if _, why := r.sandboxFor(installed{Key: "say", Host: hostEntry{Sandbox: value}}); !strings.Contains(why, "not a setting on macOS") {
			t.Fatalf("darwin start with sandbox %q: %s", value, why)
		}
	}
	if box, why := r.sandboxFor(installed{Key: "db"}); why != "" || box.Name() != "off" {
		t.Fatalf("darwin with no key: %v %s", box, why)
	}
}
