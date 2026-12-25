// Command ab-codex-go is ab-codex in Go, to be tried beside today's: the same
// names, locks and session files, so one can go back to ab-codex at any time. No
// build includes it; the tests' guard knows it by this name
// (src/launchers/bus-guard.ts). In src/:
//
//	go build -o <a folder outside PATH>/ab-codex-go ./internal/launcher/ab-codex-go
//
// What it cannot do yet it refuses, and names ab-codex.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/parf/ai-agent-bus/internal/codex"
	"github.com/parf/ai-agent-bus/internal/launcher"
	"github.com/parf/ai-agent-bus/internal/version"
)

const help = `ab-codex-go: ab-codex in Go, to try. It starts, resumes, resets and takes over as ab-codex does,
with the same names and sessions; go back to ab-codex whenever you like.
Not here yet, use ab-codex: --restart, Ask AI, a start without a bus, renaming a session, the tab's title.
-2, --fresh, --take-over, --tag <a,b> and --descr <purpose> work as in ab-codex --help; other arguments go to Codex.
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

// notYet says what this start asks for that only ab-codex can do, or "".
func notYet(args []string) string {
	if _, ask := os.LookupEnv("AGENT_BUS_ASK_AI_BRIDGE"); ask {
		return "ab-codex-go cannot start Ask AI yet; use ab-codex"
	}
	if slices.ContainsFunc(args, func(arg string) bool { return arg == "--restart" || strings.HasPrefix(arg, "--restart=") }) {
		return "ab-codex-go has no --restart yet; use ab-codex"
	}
	return ""
}

func run(f *launcher.Foreground, args []string) (int, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 1, err
	}
	program, err := codex.Find()
	if err != nil {
		return 1, err
	}
	tools, err := exec.LookPath("agent-bus")
	if err != nil {
		return 1, err
	}
	addr, err := launcher.FindBus(os.Getenv)
	if err != nil {
		return 1, fmt.Errorf("%w; without a bus, use ab-codex", err)
	}
	claim, err := launcher.NewClaim("codex", addr, home)
	if err != nil {
		return 1, err
	}
	defer claim.Owner.Close()
	runtime, err := prepare(claim, home, program, tools, args)
	if err != nil {
		return 1, errors.Join(err, claim.Locks.Close())
	}
	return f.Run(claim, tools, runtime), nil
}

func prepare(claim *launcher.Claim, home, program, tools string, args []string) (*codex.Runtime, error) {
	args, err := second(home, args)
	if err != nil {
		return nil, err
	}
	if args, err = claim.Begin(args, os.Environ()); err != nil {
		return nil, err
	}
	own, err := codex.ParseArgs(args)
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
	runtime := codex.NewRuntime(program, claim.Cwd, own, claim.Options.Prompt, os.Environ(), []string{tools, "connector"})
	claim.Ready = func(ctx context.Context) error { return runtime.Watch(ctx, claim.Session.ID) }
	return runtime, nil
}

// second takes -2 out of args: Codex's second account, which has a home of its own.
func second(home string, args []string) ([]string, error) {
	own := args
	if i := slices.Index(args, "--"); i >= 0 {
		own = args[:i]
	}
	if !slices.Contains(own, "-2") {
		return args, nil
	}
	account := os.Getenv("CODEX_HOME")
	if account == "" {
		account = filepath.Join(home, ".codex")
	}
	account = strings.TrimRight(account, "/") + "2"
	if err := os.MkdirAll(account, 0o700); err != nil {
		return nil, err
	}
	rest := slices.DeleteFunc(slices.Clone(own), func(arg string) bool { return arg == "-2" })
	return append(rest, args[len(own):]...), os.Setenv("CODEX_HOME", account)
}
