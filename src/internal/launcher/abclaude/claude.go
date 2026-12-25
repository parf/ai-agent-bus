// Package abclaude is ab-claude in Go: the same names, locks and session files as
// the TypeScript launcher's, so one can go back to that one at any time. `agent-bus
// launcher claude` runs it, and so does ab-claude-go, without the rest of agent-bus.
//
// What it cannot do yet it refuses, and names the TypeScript launcher. Its sessions get the
// light client and never another one.
package abclaude

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"

	"github.com/parf/ai-agent-bus/internal/launcher"
	"github.com/parf/ai-agent-bus/internal/version"
)

var help = launcher.Help("claude", `-2, -3, -4 and -5 select a separate account: the configuration home becomes ~/.claude2 to ~/.claude5,
or the set CLAUDE_CONFIG_DIR with that digit appended. Each account keeps its own login, sessions and servers.
Starts without questions: trusts the launch folder, approves the project's MCP servers and skips Claude's first-run notices.
`) + version.Copyright + "\n"

// Main runs one ab-claude start with args to its end and returns its exit status.
func Main(args []string) int {
	own := args
	if i := slices.Index(own, "--"); i >= 0 {
		own = own[:i]
	}
	switch {
	case slices.Contains(own, "-h") || slices.Contains(own, "--help"):
		fmt.Print(help)
		return 0
	case slices.Contains(own, "-V") || slices.Contains(own, "--version"):
		fmt.Print(version.Text())
		return 0
	}
	if _, ask := os.LookupEnv("AGENT_BUS_ASK_AI_BRIDGE"); ask {
		fmt.Fprintln(os.Stderr, "agent-bus: the new ab-claude cannot start Ask AI yet; use AB_LAUNCHER=old ab-claude")
		return 1
	}
	f := launcher.NewForeground()
	code, err := run(f, args)
	if err != nil {
		f.Fail(err.Error())
	}
	f.Close()
	return code
}

// findBus is another one in a test, which must never find this machine's own bus.
var findBus = launcher.FindBus

// plain is a start without a bus; why is findBus's error.
func plain(f *launcher.Foreground, claude, home string, args []string, why error) (int, error) {
	options, err := launcher.ParseOptions(args)
	if err != nil {
		return 1, err
	}
	cwd, err := launcher.Enter(".")
	if err != nil {
		return 1, err
	}
	p, err := launcher.PlainClaude(options, cwd, []string{claude}, options.Args, os.Environ(), home)
	if err != nil {
		return 1, err
	}
	return f.RunPlain(p, why), nil
}

func run(f *launcher.Foreground, args []string) (int, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 1, err
	}
	claude := os.Getenv("CLAUDE_BIN")
	if claude == "" {
		claude = "claude"
	}
	if claude, err = exec.LookPath(claude); err != nil {
		return 1, errors.New("claude executable not found; install the runtime or set CLAUDE_BIN")
	}
	addr, err := findBus(os.Getenv)
	if err != nil {
		return plain(f, claude, home, args, err)
	}
	claim, err := launcher.NewClaim("claude", addr, home)
	if err != nil {
		return 1, err
	}
	defer claim.Owner.Close()
	if args, err = claim.Begin(args, os.Environ()); err != nil {
		return 1, errors.Join(err, claim.Locks.Close())
	}
	// The plugin's start line asks for the last variable.
	runtime, err := launcher.NewClaude(claim, []string{claude}, args, os.Environ(), []string{"AGENT_BUS_FACE=light"}, home)
	if err != nil {
		return 1, errors.Join(err, claim.Locks.Close())
	}
	self, err := os.Executable()
	if err != nil {
		return 1, errors.Join(err, claim.Locks.Close())
	}
	claim.Ready = runtime.Ready(self, f.Warn)
	return f.Run(claim, "", runtime), nil
}
