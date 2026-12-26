// Package abopencode is ab-opencode in Go: the same names, locks and session files as
// the TypeScript launcher's, so one can go back to that one at any time. `agent-bus
// launcher opencode` runs it, and so does ab-opencode-go, without the rest of agent-bus.
package abopencode

import (
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/parf/ai-agent-bus/internal/launcher"
	"github.com/parf/ai-agent-bus/internal/opencode"
	"github.com/parf/ai-agent-bus/internal/version"
)

// Main runs one ab-opencode start with args to its end and returns its exit status.
func Main(args []string) int {
	own := args
	if i := slices.Index(own, "--"); i >= 0 {
		own = own[:i]
	}
	switch {
	case slices.Contains(own, "-h") || slices.Contains(own, "--help"):
		fmt.Print(launcher.Help("opencode", ""))
		return 0
	case slices.Contains(own, "-V") || slices.Contains(own, "--version"):
		fmt.Print(version.Text())
		return 0
	}
	if why := notYet(own); why != "" {
		fmt.Fprintln(os.Stderr, "agent-bus: "+why)
		return 1
	}
	f := launcher.NewForeground()
	code, err := run(f, args)
	if err != nil {
		f.Warn(err.Error())
	}
	f.Close()
	return code
}

// notYet says what this start asks for that it cannot do, or "".
func notYet(args []string) string {
	if _, ask := os.LookupEnv("AGENT_BUS_ASK_AI_BRIDGE"); ask {
		return "this launcher cannot start Ask AI; start it with AB_LAUNCHER=old"
	}
	if i := slices.IndexFunc(args, func(arg string) bool { return slices.Contains([]string{"-2", "-3", "-4", "-5"}, arg) }); i >= 0 {
		return args[i] + " selects another account, which OpenCode does not have"
	}
	return ""
}

func run(f *launcher.Foreground, args []string) (int, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 1, err
	}
	program, err := opencode.Find(home)
	if err != nil {
		return 1, err
	}
	addr, err := launcher.FindBus(os.Getenv)
	if err != nil {
		start, bad := plain(program, args)
		if bad != nil {
			return 1, bad
		}
		return f.RunPlain(start, err), nil // which refuses all but ErrNoBus
	}
	tools, err := launcher.BusTools(os.Environ(), "opencode")
	if err != nil {
		return 1, err
	}
	claim, err := launcher.NewClaim("opencode", addr, home)
	if err != nil {
		return 1, err
	}
	defer claim.Owner.Close()
	runtime, err := prepare(claim, program, tools, args, f.Warn)
	if err != nil {
		return 1, errors.Join(err, claim.Locks.Close())
	}
	return f.Run(claim, tools, runtime), nil
}

// plain is the start on a machine without a bus.
func plain(program string, args []string) (launcher.Plain, error) {
	options, err := launcher.ParseOptions(args)
	if err != nil {
		return launcher.Plain{}, err
	}
	own, err := opencode.ParseArgs(options.Args)
	if err != nil {
		return launcher.Plain{}, err
	}
	dir, err := launcher.Enter(own.Dir)
	if err != nil {
		return launcher.Plain{}, err
	}
	return opencode.Plain(program, dir, options, own, os.Environ()), nil
}

func prepare(claim *launcher.Claim, program, tools string, args []string, warn func(string)) (*opencode.Runtime, error) {
	args, err := claim.Begin(args, os.Environ())
	if err != nil {
		return nil, err
	}
	own, err := opencode.ParseArgs(args)
	if err != nil {
		return nil, err
	}
	if own.Selects && claim.Options.Fresh {
		return nil, errors.New("--fresh starts a new session; it cannot be combined with a resume selector")
	}
	if own.Dir != "" {
		if err := claim.In(own.Dir); err != nil {
			return nil, err
		}
	}
	claim.AskFor(own.Session)
	return opencode.NewRuntime(program, claim.Cwd, slices.Concat(own.Rest, claim.Options.Prompt), os.Environ(), []string{tools, "connector"}, warn), nil
}
