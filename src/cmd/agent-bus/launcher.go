package main

import (
	"fmt"
	"os"

	"github.com/parf/ai-agent-bus/internal/launcher/abagy"
	"github.com/parf/ai-agent-bus/internal/launcher/abclaude"
	"github.com/parf/ai-agent-bus/internal/launcher/abcodex"
	"github.com/parf/ai-agent-bus/internal/launcher/abopencode"
	"github.com/parf/ai-agent-bus/internal/proctitle"
)

// launchers has the Go launcher of each runtime.
var launchers = map[string]func(args []string) int{
	"claude":   abclaude.Main,
	"codex":    abcodex.Main,
	"opencode": abopencode.Main,
	"agy":      abagy.Main,
}

// runLauncher is `agent-bus launcher <runtime> [args]`, which the ab-* scripts run:
// args go to the runtime's launcher as they are. It returns the exit status.
func runLauncher(args []string) int {
	if len(args) > 0 {
		if start := launchers[args[0]]; start != nil {
			// Launchers know each other by "launcher" in the command line, which is empty by now without a title.
			defer proctitle.Start("agent-bus launcher", args[0], nil)()
			return start(args[1:])
		}
	}
	fmt.Fprintln(os.Stderr, "launcher: name the runtime first: claude, codex, opencode or agy")
	return 1
}
