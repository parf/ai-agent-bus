package main

import (
	"fmt"
	"os"

	"github.com/parf/ai-agent-bus/internal/launcher/abagy"
	"github.com/parf/ai-agent-bus/internal/launcher/abclaude"
	"github.com/parf/ai-agent-bus/internal/launcher/abopencode"
	"github.com/parf/ai-agent-bus/internal/proctitle"
)

// launchers has the Go launcher of each runtime, nil where there is none yet.
var launchers = map[string]func(args []string) int{
	"claude":   abclaude.Main,
	"codex":    nil,
	"opencode": abopencode.Main,
	"agy":      abagy.Main,
}

// runLauncher is `agent-bus launcher <runtime> [args]`, which the ab-* scripts run:
// args go to the runtime's launcher as they are. It returns the exit status.
func runLauncher(args []string) int {
	if len(args) > 0 {
		start, known := launchers[args[0]]
		if start != nil {
			// Launchers know each other by "launcher" in the command line, which is empty by now without a title.
			defer proctitle.Start("agent-bus launcher", args[0], nil)()
			return start(args[1:])
		}
		if known {
			fmt.Fprintf(os.Stderr, "launcher: agent-bus cannot start %s yet; use AB_LAUNCHER=old ab-%[1]s\n", args[0])
			return 1
		}
	}
	fmt.Fprintln(os.Stderr, "launcher: name the runtime first: claude, codex, opencode or agy")
	return 1
}
