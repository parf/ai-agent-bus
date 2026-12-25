// Command ab-opencode-go is ab-opencode in Go, to be tried beside today's: the
// same names, locks and session files, so one can go back to ab-opencode at any
// time. No build includes it; the tests' guard knows it by this name
// (src/launchers/bus-guard.ts). In src/:
//
//	go build -o <a folder outside PATH>/ab-opencode-go ./internal/launcher/ab-opencode-go
//
// What it cannot do yet it refuses, and names ab-opencode.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/parf/ai-agent-bus/internal/launcher"
	"github.com/parf/ai-agent-bus/internal/opencode"
	"github.com/parf/ai-agent-bus/internal/version"
)

const help = `ab-opencode-go: ab-opencode in Go, to try. It starts, resumes, resets and takes over as ab-opencode does,
with the same names and sessions; go back to ab-opencode whenever you like.
Not here yet, use ab-opencode: --restart, Ask AI, a start without a bus, renaming a session.
--fresh, --take-over, --tag <a,b> and --descr <purpose> work as in ab-opencode --help; other arguments go to OpenCode.
`

func main() {
	args := os.Args[1:]
	if i := slices.Index(args, "--"); i >= 0 {
		args = args[:i]
	}
	switch {
	case slices.Contains(args, "-h") || slices.Contains(args, "--help"):
		fmt.Print(help)
		return
	case slices.Contains(args, "-V") || slices.Contains(args, "--version"):
		fmt.Print(version.Text())
		return
	}
	if why := notYet(args); why != "" {
		fmt.Fprintln(os.Stderr, "agent-bus: "+why)
		os.Exit(1)
	}
	f := launcher.NewForeground()
	code, err := run(f, os.Args[1:])
	if err != nil {
		f.Warn(err.Error())
	}
	f.Close()
	os.Exit(code)
}

// notYet says what this start asks for that it cannot do, or "".
func notYet(args []string) string {
	if _, ask := os.LookupEnv("AGENT_BUS_ASK_AI_BRIDGE"); ask {
		return "ab-opencode-go cannot start Ask AI yet; use ab-opencode"
	}
	if slices.ContainsFunc(args, func(arg string) bool { return arg == "--restart" || strings.HasPrefix(arg, "--restart=") }) {
		return "ab-opencode-go has no --restart yet; use ab-opencode"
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
	tools, err := exec.LookPath("agent-bus")
	if err != nil {
		return 1, err
	}
	addr, err := launcher.FindBus(os.Getenv)
	if err != nil {
		return 1, fmt.Errorf("%w; without a bus, use ab-opencode", err)
	}
	claim, err := launcher.NewClaim("opencode", addr, home)
	if err != nil {
		return 1, err
	}
	defer claim.Owner.Close()
	runtime, err := prepare(claim, program, tools, args)
	if err != nil {
		return 1, errors.Join(err, claim.Locks.Close())
	}
	return f.Run(claim, tools, runtime), nil
}

func prepare(claim *launcher.Claim, program, tools string, args []string) (*opencode.Runtime, error) {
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
		// The same folder must have the same name every time: sessions are found by it.
		if own.Dir, err = filepath.Abs(own.Dir); err == nil {
			claim.Cwd, err = filepath.EvalSymlinks(own.Dir)
		}
		if err != nil {
			return nil, err
		}
	}
	claim.AskFor(own.Session)
	return opencode.NewRuntime(program, claim.Cwd, slices.Concat(own.Rest, claim.Options.Prompt), os.Environ(), []string{tools, "connector"}), nil
}
