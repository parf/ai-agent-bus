package codex

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

// What Codex's interactive options take: ARITY.codex in src/launchers/restart.ts.
var arity = launcher.Arity{
	One: strings.Fields(`-c --config --enable --disable --remote --remote-auth-token-env --env -m --model --local-provider
		-p --profile -s --sandbox -C --cd --add-dir -a --ask-for-approval`),
	Greedy: strings.Fields("-i --image"),
	None: strings.Fields(`--strict-config --cloud --oss --approve-for-me --dangerously-bypass-approvals-and-sandbox --dangerously-bypass-hook-trust
		--worktree --search --no-alt-screen --no-daemon`),
}

// Find is the Codex to run: CODEX_BIN, else the one in PATH.
func Find() (string, error) {
	program, err := exec.LookPath(cmp.Or(os.Getenv("CODEX_BIN"), "codex"))
	if err != nil {
		return "", errors.New("codex executable not found; install the runtime or set CODEX_BIN")
	}
	return program, nil
}

// oldest is the first Codex that answers all that this asks. From forgets on, its
// server lets go of a conversation as soon as it is left, so that a way back to it is
// told: before, it kept each one open for 30 minutes.
var oldest, forgets = [3]int{0, 151, 0}, [3]int{0, 154, 0}

// versionWait is how long Codex may take to say its version.
const versionWait = 10 * time.Second

// newEnough refuses a Codex that is too old, and tells the person what an old one cannot
// do. One that does not say its version is tried, and the person told; so is one that
// says 0.0.0, which was built by hand.
func newEnough(start context.Context, program string, env []string, warn func(string)) error {
	ctx, cancel := context.WithTimeout(start, versionWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "--version")
	cmd.Env, cmd.WaitDelay = env, time.Second
	said, _ := cmd.Output()
	if start.Err() != nil { // the person has stopped it
		return start.Err()
	}
	var v [3]int
	if n, _ := fmt.Sscanf(string(said), "codex-cli %d.%d.%d", &v[0], &v[1], &v[2]); n < 3 {
		warn("Codex did not say its version; trying it")
		return nil
	}
	switch {
	case v == [3]int{} || slices.Compare(v[:], forgets[:]) >= 0:
		return nil
	case slices.Compare(v[:], oldest[:]) < 0:
		return fmt.Errorf("Codex %d.%d.%d is too old, ab-codex needs %d.%d.%d or later: update Codex", v[0], v[1], v[2], oldest[0], oldest[1], oldest[2])
	}
	warn(fmt.Sprintf("Codex %d.%d.%d is old: if you go back to a conversation with /resume within 30 minutes of leaving it, messages still go to the other one; update Codex", v[0], v[1], v[2]))
	return nil
}

// Args is what a person's command line asks of Codex.
type Args struct {
	Dir     string   // -C, or ""
	Session string   // the ID or title asked for, or ""
	Selects bool     // a conversation is asked for: this one, or the newest
	Server  []string // settings, each as it stands behind -c
	Rest    []string // for the terminal program
}

// ParseArgs takes out what the launcher decides itself, the folder and the
// conversation, and what only the server can act on: the conversation runs there.
// args end before "--"; what follows it is the first prompt. bus says that there is
// one: without it the launcher has no server, and Codex gets what that would rule out.
func ParseArgs(args []string, bus bool) (a Args, err error) {
	for i := 0; i < len(args); i++ {
		name, value, given := strings.Cut(args[i], "=")
		switch name {
		case "-C", "--cd", "-c", "--config", "-s", "--sandbox", "-a", "--ask-for-approval":
			if !given && i+1 < len(args) {
				i++
				value = args[i]
			}
			if value == "" {
				return Args{}, fmt.Errorf("give %s a value", name)
			}
			switch name {
			case "-C", "--cd":
				a.Dir = value
			case "-c", "--config":
				a.Server = append(a.Server, value)
			case "-s", "--sandbox":
				a.Server = append(a.Server, "sandbox_mode="+toml(value))
			default:
				a.Server = append(a.Server, "approval_policy="+toml(value))
			}
			continue
		}
		if bus {
			if err := notHere(name, args[i]); err != nil {
				return Args{}, err
			}
		}
		switch args[i] {
		case "fork", "exec": // behind the launcher's resume it would be a prompt
			return Args{}, fmt.Errorf("the launcher supports interactive start and resume; for this, start codex %s itself", args[i])
		case "--dangerously-bypass-approvals-and-sandbox", "--last": // every session has the first; the second is what no ID means
		case "resume":
			a.Selects = true
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				a.Session = args[i]
			}
		default:
			a.Rest = append(a.Rest, args[i])
		}
	}
	return a, nil
}

// notHere refuses what a session on the launcher's own server cannot have. name is
// arg without its value.
func notHere(name, arg string) error {
	switch name {
	case "--remote", "--remote-auth-token-env", "--worktree":
		return errors.New("the launcher owns its App Server, authentication and working directory; remote/worktree mode is not supported")
	case "-p", "--profile":
		return errors.New("select profiles with CODEX_HOME before using the launcher")
	}
	if arg == "--approve-for-me" {
		return errors.New("set the desired approval policy explicitly for the App Server")
	}
	return nil
}

// free is how the other launchers start their sessions too.
var free = []string{`approval_policy="never"`, `sandbox_mode="danger-full-access"`}

// trust keeps Codex from asking about the folder.
func trust(dir string) string { return "projects={" + toml(dir) + `={trust_level="trusted"}}` }

// Serve is the command of the App Server, which listens on the Unix socket. own are
// the person's settings; the launcher's come later, so they win.
//
// Each conversation has bus tools of its own: they start with it, not at the first
// call, and end as soon as nobody watches it. tools is their program. It is started
// before the session has its name, and waits for the file; settings say where that
// will be, and the bus. Files are the person's: those two tools ask.
func Serve(program, dir, socket string, own, settings, tools []string) []string {
	out := []string{program, "app-server"}
	env := []string{`AGENT_BUS_WAIT_FOR_SESSION_FILE="1"`}
	for _, set := range settings {
		// Everybody can read a command line, so these and no others; the server has all of
		// them in its environment.
		switch name, value, _ := strings.Cut(set, "="); name {
		case "AGENT_BUS_SESSION_FILE", "AGENT_BUS_ADDR", "AGENT_BUS_LIGHT_RELEASE":
			env = append(env, name+"="+toml(value))
		}
	}
	var args []string
	for _, arg := range tools[1:] {
		args = append(args, toml(arg))
	}
	for _, set := range slices.Concat(own, free, []string{
		"thread_unload_delay_secs=0",
		"features.mcp_lazy_stdio_startup=false",
		fmt.Sprintf(`mcp_servers.agent-bus={command=%s,args=[%s],env={%s},enabled=true,tool_timeout_sec=%d,default_tools_approval_mode="approve",tools={ab_bigfile_put={approval_mode="prompt"},ab_bigfile_get={approval_mode="prompt"}}}`,
			toml(tools[0]), strings.Join(args, ","), strings.Join(env, ","), callMost),
		trust(dir),
	}) {
		out = append(out, "-c", set)
	}
	return append(out, "--listen", "unix://"+socket)
}

// callMost is how many seconds Codex waits for a bus tool: longer than the longest
// ab_call, which is five minutes.
const callMost = 330

// Terminal is the command of the terminal program, in the conversation id of the
// server at url; without an ID it opens one itself. Codex refuses settings of
// permission together with an ID. Without a url it is its own server. titled says
// that the tab has its title already. rest is Args.Rest and the first prompt, or
// what is left of them after a reset.
func Terminal(program, url, dir, id string, titled bool, rest []string) []string {
	out := []string{program, "-c", "notice.hide_rate_limit_model_nudge=true", "-c", `tui.resume_cwd="current"`, "-c", "tui.show_tooltips=false",
		"-c", "tui.show_server_version_notice=false", "-c", "check_for_update_on_startup=false"}
	if titled {
		out = append(out, "-c", "tui.terminal_title=[]")
	}
	if url != "" {
		out = append(out, "--remote", url)
	}
	out = append(out, "-C", dir)
	if id != "" {
		out = append(out, "resume", id)
	} else {
		for _, set := range append(slices.Clone(free), trust(dir)) {
			out = append(out, "-c", set)
		}
	}
	return append(out, rest...)
}

// Plain is Codex on a machine without a bus, in the conversation asked for or else
// in the folder's newest one.
func Plain(program, dir string, own Args, options launcher.Options, env []string) launcher.Plain {
	env = cleared(env, dir)
	return launcher.Plain{Runtime: "codex", Cwd: dir, Options: options, Command: func(settings []string, first bool) (*exec.Cmd, error) {
		args := slices.Concat(own.Rest, options.Prompt)
		if !first {
			args, _ = arity.WithoutPrompt(args) // what may be the prompt is given again
		}
		rest := []string{"--dangerously-bypass-approvals-and-sandbox", "-c", trust(dir)}
		for _, set := range own.Server {
			rest = append(rest, "-c", set)
		}
		command := Terminal(program, "", dir, cmp.Or(own.Session, "--last"), titled(settings), append(rest, args...))
		cmd := exec.Command(command[0], command[1:]...)
		cmd.Dir, cmd.Env = dir, slices.Concat(env, settings)
		return cmd, nil
	}}
}

// toml is text as a string of Codex's settings.
func toml(text string) string {
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	e.Encode(text) // a string always can be
	return strings.TrimSuffix(out.String(), "\n")
}
