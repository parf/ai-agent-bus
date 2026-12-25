// Command trial-launcher holds a session as the Go launcher does, with any program for Claude:
// for trials by hand until `agent-bus launcher` is there. Only through
// src/launchers/trial.sh; no build includes it, and the tests' guard knows it by
// this name (src/launchers/bus-guard.ts).
//
//	trial-launcher <name> [<ab-claude option>...] [-- <command>...]
//
// The options choose the session as ab-claude's do, --resume and --take-over among
// them. The command runs in this terminal as Claude does, and gets Claude's
// arguments behind its own, the session's file, and AGENT_BUS_MCP_ENTRY as it is
// set here. Without one the session is held until Ctrl-C.
package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

func main() {
	args, command := os.Args[1:], []string(nil)
	if i := slices.Index(args, "--"); i >= 0 {
		args, command = args[:i], args[i+1:]
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") || slices.Contains(args, "--help") || slices.Contains(args, "--version") {
		fmt.Fprintln(os.Stderr, "usage: trial-launcher <name> [<ab-claude option>...] [-- <command>...]")
		os.Exit(2)
	}
	if len(command) == 0 {
		command = []string{"sh", "-c", "exec sleep infinity"}
	}
	f := launcher.NewForeground()
	code, err := run(f, args[0], args[1:], command)
	if err != nil {
		f.Warn(err.Error())
	}
	f.Close()
	os.Exit(code)
}

func run(f *launcher.Foreground, name string, args, command []string) (int, error) {
	addr, err := launcher.FindBus(os.Getenv)
	if err != nil {
		return 1, err
	}
	if os.Getenv("XDG_STATE_HOME") == "" {
		return 1, errors.New("XDG_STATE_HOME is not set; start it through src/launchers/trial.sh")
	}
	home := os.Getenv("HOME")
	claim, err := launcher.NewClaim("claude", addr, home)
	if err != nil {
		return 1, err
	}
	defer claim.Owner.Close()
	env := append(os.Environ(), "AGENT_BUS_NAME="+name)
	if args, err = claim.Begin(args, env); err != nil {
		return 1, errors.Join(err, claim.Locks.Close())
	}
	runtime, err := launcher.NewClaude(claim, command, args, env, nil, home)
	if err != nil {
		return 1, errors.Join(err, claim.Locks.Close())
	}
	return f.Run(claim, os.Getenv("AGENT_BUS_MCP_ENTRY"), runtime), nil // the program of the session's bus tools
}
