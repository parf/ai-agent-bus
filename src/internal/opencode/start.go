package opencode

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

// Find is the OpenCode to run: OPENCODE_BIN, else the person's own under
// ~/.local/bin, which may be a wrapper with their settings, else the one in PATH.
func Find(home string) (string, error) {
	named := os.Getenv("OPENCODE_BIN")
	if named == "" {
		if own, err := exec.LookPath(filepath.Join(home, ".local/bin/opencode")); err == nil {
			return own, nil
		}
		named = "opencode"
	}
	program, err := exec.LookPath(named)
	if err != nil {
		return "", errors.New("opencode executable not found; install the runtime or set OPENCODE_BIN")
	}
	return program, nil
}

// Args is what a person's command line asks of OpenCode.
type Args struct {
	Dir     string   // --dir, or ""
	Session string   // the ID or title asked for, or ""
	Selects bool     // a conversation is asked for: this one, or the newest
	Rest    []string // for the terminal program
	Command bool     // Rest starts a command of OpenCode's, and is whole: -s and -c stay in it
}

// These start something else than a conversation in this terminal.
var notHere = []string{"attach", "serve", "web", "run", "service", "api"}

// ParseArgs takes out what the launcher decides itself: the folder and the
// conversation. args end before "--"; what follows it is the first prompt. bus says
// that there is one: without it the launcher has no server, and OpenCode gets what
// that would rule out.
func ParseArgs(args []string, bus bool) (a Args, err error) {
	a.Command = !bus && command(args)
	for i := 0; i < len(args); i++ {
		name, value, given := strings.Cut(args[i], "=")
		into := map[string]*string{"--dir": &a.Dir, "-s": &a.Session, "--session": &a.Session}[name]
		switch {
		case a.Command && name != "--dir":
			a.Selects = a.Selects || into != nil || name == "-c" || name == "--continue"
			a.Rest = append(a.Rest, args[i])
		case into != nil:
			if !given && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				value = args[i]
			}
			if value == "" {
				return Args{}, fmt.Errorf("give %s a value", name)
			}
			*into = value
			a.Selects = a.Selects || name != "--dir"
		case args[i] == "-c" || args[i] == "--continue":
			a.Selects = true
		case bus && name == "--fork":
			return Args{}, errors.New("a forked session cannot be bound by the launcher; start or resume one")
		case bus && (name == "--server" || name == "--standalone" || slices.Contains(notHere, args[i])):
			return Args{}, errors.New("the launcher starts and owns the server; give it interactive arguments only")
		default:
			a.Rest = append(a.Rest, args[i])
		}
	}
	return a, nil
}

// command says whether the first word of args that is no option's is one of notHere.
func command(args []string) bool {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--dir" || slices.Contains(arity.One, args[i]) || slices.Contains(arity.Prompt, args[i]):
			i++
		case !strings.HasPrefix(args[i], "-"):
			return slices.Contains(notHere, args[i])
		}
	}
	return false
}

// personal is the person's environment for a program in dir, without the settings of
// a launcher that this one was started under.
func personal(env []string, dir string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(set string) bool {
		return strings.HasPrefix(set, "AGENT_BUS_") || strings.HasPrefix(set, "AB_TAB_TITLE=")
	})
	return append(env, "PWD="+dir)
}

// Plain is OpenCode where there is no bus: by itself, without a server of the
// launcher's, in the conversation asked for or else the newest of dir.
func Plain(program, dir string, options launcher.Options, own Args, env []string) launcher.Plain {
	which := []string{"--continue"}
	if own.Session != "" {
		which = []string{"--session", own.Session}
	} else if own.Command && own.Selects {
		which = nil
	}
	return launcher.Plain{Runtime: "opencode", Cwd: dir, Options: options, Command: func(more []string, first bool) (*exec.Cmd, error) {
		args := slices.Concat(own.Rest, options.Prompt)
		if !first && !own.Command { // without its word a command would be a session
			args, _ = arity.WithoutPrompt(args) // what may be the prompt is given again
		}
		cmd := exec.Command(program, append(slices.Clone(which), args...)...)
		cmd.Dir, cmd.Env = dir, untitled(append(personal(env, dir), more...))
		return cmd, nil
	}}
}

// Terminal is the command of the terminal program, in the conversation id of the
// server at url. rest is Args.Rest and the first prompt, or what is left of them
// after a reset.
func Terminal(program []string, url, id string, rest []string) []string {
	return slices.Concat(program, []string{"--server", url, "--session", id}, rest)
}

// TerminalEnv is its environment, made of env.
func TerminalEnv(env []string, password string) []string {
	return append(untitled(env), passwordName+"="+password)
}

// untitled has OpenCode leave the terminal's title alone where the launcher writes it.
// OpenCode 2 no longer knows the variable that says so in env, but takes settings of
// its terminal program for one start, over those of the person's file.
func untitled(env []string) []string {
	env = slices.Clone(env)
	if !slices.Contains(env, "OPENCODE_DISABLE_TERMINAL_TITLE=1") {
		return env
	}
	const name = "OPENCODE_CLI_CONFIG_CONTENT="
	settings := map[string]any{}
	for _, set := range env {
		if own, ok := strings.CutPrefix(set, name); ok && own != "" {
			settings = nil // the last one counts
			if json.Unmarshal([]byte(own), &settings) != nil || settings == nil {
				return env // the person's stay as they are
			}
		}
	}
	terminal, _ := settings["terminal"].(map[string]any)
	if terminal == nil {
		terminal = map[string]any{}
	}
	terminal["title"], settings["terminal"] = false, terminal
	text, err := json.Marshal(settings)
	if err != nil {
		return env
	}
	return append(env, name+string(text))
}

// toolsName is what OpenCode calls the session's bus tools.
const toolsName = "agent-bus"

const passwordName = "OPENCODE_SERVER_PASSWORD"

// Serve is the command of the server. It picks its port itself and prints it.
func Serve(program []string) []string {
	return append(slices.Clone(program), "serve", "--port", "0", "--hostname", "127.0.0.1")
}

// The line in which the server prints its address.
const (
	Prefix = "server listening on"
	Scheme = "http"
)

// ServerEnv is the server's environment, made of env. The commands of the
// session run in the server, so its shell finds the session's bus here: settings
// say where the session's file will be, and the address. The password is here
// because a command line can be read by everybody.
//
// tools is the program of the session's bus tools. It is started before the
// session has its name, and waits for the file.
func ServerEnv(env, settings []string, password string, tools []string) ([]string, error) {
	own := map[string]string{"AGENT_BUS_WAIT_FOR_SESSION_FILE": "1"}
	for _, set := range settings {
		name, value, _ := strings.Cut(set, "=")
		own[name] = value
	}
	return serverEnv(slices.Concat(env, settings), password, map[string]any{
		toolsName: map[string]any{"type": "local", "command": tools, "environment": own},
	})
}

func serverEnv(env []string, password string, servers map[string]any) ([]string, error) {
	config, err := json.Marshal(map[string]any{
		"permission": "allow",
		"mcp":        map[string]any{"servers": servers},
	})
	if err != nil {
		return nil, err
	}
	return append(slices.Clone(env), passwordName+"="+password, "OPENCODE_CONFIG_CONTENT="+string(config)), nil
}
