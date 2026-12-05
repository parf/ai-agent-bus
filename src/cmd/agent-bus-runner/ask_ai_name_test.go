package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

// T-96: every runtime runs under the person's one Ask AI name, which its tmux
// session shares, and a name over 64 characters is refused by name.
func TestAskAISessionNameIsTheSameForEveryRuntime(t *testing.T) {
	for _, runtime := range []string{"claude", "codex", "opencode"} {
		var opts askaiexec.LauncherOptions
		if err := nameAskAISession(&opts, "alice", "parf.us"); err != nil {
			t.Fatalf("%s: %v", runtime, err)
		}
		if opts.BusName != "#bus/ask-ai-alice@parf.us" || opts.TmuxSession != opts.BusName {
			t.Fatalf("%s: bus %q, tmux %q", runtime, opts.BusName, opts.TmuxSession)
		}
	}
	// "#bus/ask-ai-" is 12 characters: login, "@" and realm get the other 52.
	realm := "node.example"
	fits := strings.Repeat("a", 64-12-1-len(realm))
	var opts askaiexec.LauncherOptions
	if err := nameAskAISession(&opts, fits, realm); err != nil || len(opts.BusName) != 64 {
		t.Fatalf("a 64-character name: %q, %v", opts.BusName, err)
	}
	opts = askaiexec.LauncherOptions{}
	err := nameAskAISession(&opts, fits+"a", realm)
	var p *askai.Prerequisite
	if !errors.As(err, &p) || !strings.Contains(p.Hint, "at most 64") || opts.BusName != "" {
		t.Fatalf("a 65-character name: %v, %q", err, opts.BusName)
	}
}
