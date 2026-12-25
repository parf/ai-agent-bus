// Command ab-opencode-go is `agent-bus launcher opencode` alone, to be tried beside
// ab-opencode. No build includes it; the tests' guard knows it by this name
// (src/launchers/bus-guard.ts). In src/:
//
//	go build -o <a folder outside PATH>/ab-opencode-go ./internal/launcher/ab-opencode-go
package main

import (
	"os"

	"github.com/parf/ai-agent-bus/internal/launcher/abopencode"
)

func main() { os.Exit(abopencode.Main(os.Args[1:])) }
