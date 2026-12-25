// Command ab-claude-go is `agent-bus launcher claude` alone, to be tried beside
// ab-claude. No build includes it; the tests' guard knows it by this name
// (src/launchers/bus-guard.ts). In src/:
//
//	go build -o <a folder outside PATH>/ab-claude-go ./internal/launcher/ab-claude-go
package main

import (
	"os"

	"github.com/parf/ai-agent-bus/internal/launcher/abclaude"
)

func main() { os.Exit(abclaude.Main(os.Args[1:])) }
