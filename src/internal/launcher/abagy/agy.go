// Package abagy is ab-agy in Go: the same names, locks and session files as the
// TypeScript launcher's, so one can go back to that one at any time. `agent-bus
// launcher agy` runs it, and so does ab-agy-go, without the rest of agent-bus.
package abagy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/parf/ai-agent-bus/internal/agy"
	"github.com/parf/ai-agent-bus/internal/launcher"
	"github.com/parf/ai-agent-bus/internal/version"
)

var help = launcher.Help("agy", `-1 and -2 select an agy account: -1 uses the default home, -2 uses ~/.agy2 (or AGY_HOME with 2 appended)
with its own config, sessions and servers; both share one agy login, which agy keeps in the OS keyring.
--3p selects the latest available third-party Claude Sonnet model from `+"`agy models`"+`.
`) + version.Copyright + "\n"

// bindWord is not for the person: the session's first turn runs it.
const bindWord = "--bind-this-session"

// Main runs one start of `agent-bus launcher agy` with args to its end and returns its
// exit status.
func Main(args []string) int { return Run(args, "launcher", "agy") }

// Run is Main for any program: words are its arguments that lead here, before args.
// The session's first turn needs them to find its way back.
func Run(args []string, words ...string) int {
	if len(args) == 1 && args[0] == bindWord {
		said, err := agy.Bind(context.Background(), os.Getenv)
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent-bus: "+err.Error())
			return 1
		}
		fmt.Println(said)
		return 0
	}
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
		fmt.Fprintln(os.Stderr, "agent-bus: Ask AI does not support agy yet")
		return 1
	}
	f := launcher.NewForeground()
	code, err := run(f, args, words)
	if err != nil {
		f.Fail(err.Error())
	}
	f.Close()
	return code
}

// findAgy is agy's program.
func findAgy() (string, error) {
	program, err := exec.LookPath(cmp.Or(os.Getenv("AGY_BIN"), "agy"))
	if err != nil {
		return "", errors.New("agy executable not found; install the runtime or set AGY_BIN")
	}
	return program, nil
}

// findBus is another one in a test, which must never find this machine's own bus.
var findBus = launcher.FindBus

// plain is a start without a bus; why is findBus's error.
func plain(f *launcher.Foreground, program, home string, args []string, why error) (int, error) {
	options, err := launcher.ParseOptions(args)
	if err != nil {
		return 1, err
	}
	cwd, err := launcher.Enter(".")
	if err != nil {
		return 1, err
	}
	start, err := agy.NewPlain(options.Args, os.Getenv("AGY_HOME"), home)
	if err != nil {
		return 1, err
	}
	return f.RunPlain(start.Plain(options, program, cwd, home, os.Environ(), f.Warn), why), nil
}

func run(f *launcher.Foreground, args, words []string) (int, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 1, err
	}
	program, err := findAgy()
	if err != nil {
		return 1, err
	}
	addr, err := findBus(os.Getenv)
	if err != nil {
		return plain(f, program, home, args, err)
	}
	tools, err := launcher.BusTools(os.Environ(), "agy")
	if err != nil {
		return 1, err
	}
	claim, err := launcher.NewClaim("agy", addr, home)
	if err != nil {
		return 1, err
	}
	defer claim.Owner.Close()
	runtime, err := prepare(claim, program, home, args, words, f.Warn)
	if err != nil {
		return 1, errors.Join(err, claim.Locks.Close())
	}
	return f.Run(claim, tools, runtime), nil
}

func prepare(claim *launcher.Claim, program, home string, args, words []string, warn func(string)) (*agy.Runtime, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if args, err = claim.Begin(args, os.Environ()); err != nil {
		return nil, err
	}
	start, err := agy.NewStart(args, claim.Options.Fresh, os.Getenv("AGY_HOME"), home, claim.Cwd)
	if err != nil {
		return nil, err
	}
	start.SayAccount(home, warn)
	claim.Account = start.Account
	claim.AskFor(start.Resume)
	return &agy.Runtime{
		Program: program, Start: start, Prompt: claim.Options.Prompt, Env: start.Env(os.Environ()), Home: cmp.Or(start.Home, home),
		Binds: strings.Join(slices.Concat([]string{quoted(self)}, words, []string{bindWord}), " "), Own: own(claim), Warn: warn,
	}, nil
}

// quoted is path as one word for a shell.
func quoted(path string) string { return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'" }

// own says whether a conversation has the name that this start wants: the one
// asked for, or the directory's.
func own(claim *launcher.Claim) func(id string) (bool, error) {
	return func(id string) (bool, error) {
		saved, err := claim.Bindings.Saved(id)
		if saved == nil || err != nil {
			return false, err
		}
		if claim.Explicit != "" {
			return saved.Name == claim.Explicit || saved.Base == claim.Explicit, nil
		}
		return saved.Base == launcher.AutomaticName("agy", claim.Cwd, claim.Realm, saved), nil
	}
}
