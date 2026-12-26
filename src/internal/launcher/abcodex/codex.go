// Package abcodex is ab-codex in Go. It has the names, locks and session files of
// the launcher before it, so one can go back at any time.
package abcodex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/parf/ai-agent-bus/internal/codex"
	"github.com/parf/ai-agent-bus/internal/launcher"
	"github.com/parf/ai-agent-bus/internal/version"
)

// own are the lines of --help that only ab-codex has.
const own = `-2 selects a second Codex account: CODEX_HOME becomes ~/.codex2, or the set CODEX_HOME with 2 appended,
with its own login, sessions and threads.
`

// Main starts Codex as args say, and gives the exit status when it has ended.
func Main(args []string) int {
	flags := args
	if i := slices.Index(args, "--"); i >= 0 {
		flags = args[:i]
	}
	switch {
	case slices.Contains(flags, "-h") || slices.Contains(flags, "--help"):
		fmt.Print(launcher.Help("codex", own))
		return 0
	case slices.Contains(flags, "-V") || slices.Contains(flags, "--version"):
		fmt.Print(version.Text())
		return 0
	}
	f := launcher.NewForeground()
	code, err := run(f, args)
	if err != nil {
		f.Warn(err.Error())
	}
	f.Close()
	return code
}

// findBus is another one in a test, which must never find this machine's own bus.
var findBus = launcher.FindBus

func run(f *launcher.Foreground, args []string) (int, error) {
	if err := launcher.InAskAI("codex"); err != nil {
		return 1, err
	}
	home, err := launcher.Home()
	if err != nil {
		return 1, err
	}
	if args, err = account(home, args, f.Warn); err != nil {
		return 1, err
	}
	program, err := codex.Find()
	if err != nil {
		return 1, err
	}
	addr, err := findBus(os.Getenv)
	if err != nil {
		return plain(f, program, args, err)
	}
	tools, err := launcher.BusTools(os.Environ(), "codex")
	if err != nil {
		return 1, err
	}
	claim, err := launcher.NewClaim("codex", addr, home)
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

func prepare(claim *launcher.Claim, program, tools string, args []string, warn func(string)) (*codex.Runtime, error) {
	args, err := claim.Begin(args, os.Environ())
	if err != nil {
		return nil, err
	}
	own, err := codex.ParseArgs(args, true)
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
	claim.Untitled = true // Codex makes one of the first message, by which the person finds it in its list
	runtime := codex.NewRuntime(program, claim.Cwd, own, claim.Options.Prompt, os.Environ(), []string{tools, "connector"}, warn)
	claim.Ready = func(ctx context.Context) error { return runtime.Watch(ctx, claim.Session.ID) }
	return runtime, nil
}

// plain is a start for which no bus was found; why says more.
func plain(f *launcher.Foreground, program string, args []string, why error) (int, error) {
	options, err := launcher.ParseOptions(args)
	if err != nil {
		return 1, err
	}
	own, err := codex.ParseArgs(options.Args, false)
	if err != nil {
		return 1, err
	}
	dir, err := launcher.Enter(own.Dir)
	if err != nil {
		return 1, err
	}
	return f.RunPlain(codex.Plain(program, dir, own, options, os.Environ()), why), nil
}

// account takes -2 out of args: Codex's second account, which has a home of its
// own. Only Claude has more.
func account(home string, args []string, note func(string)) ([]string, error) {
	own := args
	if i := slices.Index(args, "--"); i >= 0 {
		own = args[:i]
	}
	if i := slices.IndexFunc(own, func(arg string) bool { return arg == "-3" || arg == "-4" || arg == "-5" }); i >= 0 {
		return nil, errors.New(own[i] + " selects a Claude account and applies to ab-claude only")
	}
	if !slices.Contains(own, "-2") {
		return args, nil
	}
	second := os.Getenv("CODEX_HOME")
	if second == "" {
		second = filepath.Join(home, ".codex")
	}
	second = strings.TrimRight(second, "/") + "2"
	if err := os.MkdirAll(second, 0o700); err != nil {
		return nil, err
	}
	note("account 2: " + second)
	rest := slices.DeleteFunc(slices.Clone(own), func(arg string) bool { return arg == "-2" })
	return append(rest, args[len(own):]...), os.Setenv("CODEX_HOME", second)
}
