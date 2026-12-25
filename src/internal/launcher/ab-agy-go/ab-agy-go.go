// Command ab-agy-go is `agent-bus launcher agy` alone, to be tried beside ab-agy. No
// build includes it; the tests' guard knows it by this name
// (src/launchers/bus-guard.ts). In src/:
//
//	go build -o <a folder outside PATH>/ab-agy-go ./internal/launcher/ab-agy-go
package main

import (
	"os"

	"github.com/parf/ai-agent-bus/internal/launcher/abagy"
)

func main() { os.Exit(abagy.Run(os.Args[1:])) }
