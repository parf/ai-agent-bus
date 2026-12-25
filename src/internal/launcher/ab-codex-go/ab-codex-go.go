// Command ab-codex-go is `agent-bus launcher codex` as a program of its own, to be
// tried by hand. No build includes it; the tests' guard knows it by this name
// (src/launchers/bus-guard.ts). In src/:
//
//	go build -o <a folder outside PATH>/ab-codex-go ./internal/launcher/ab-codex-go
package main

import (
	"os"

	"github.com/parf/ai-agent-bus/internal/launcher/abcodex"
)

func main() { os.Exit(abcodex.Main(os.Args[1:])) }
