package launcher

import (
	"fmt"
	"slices"
	"strings"
)

// Arity is what a runtime's interactive options take, so that a prompt among them
// can be told from a value: ARITY in src/launchers/restart.ts.
type Arity struct {
	Prompt []string // the prompt itself
	One    []string // the next argument, whatever it is
	Maybe  []string // the next argument, unless it is an option
	Many   []string // all until the next option
	Greedy []string // as many, so that a second one cannot be told from the prompt
	None   []string
}

var claudeArity = Arity{
	One: strings.Fields(`--agent --agents --append-system-prompt --channels --append-system-prompt-file --autocompact --debug-file --effort
		--environment --fallback-model --input-format --json-schema --max-budget-usd --model -n --name
		--output-format --permission-mode --permission-prompts --plugin-dir --plugin-url --remote-control-session-name-prefix
		--session-id --setting-sources --settings --system-prompt --system-prompt-file --system-prompt-snapshot`),
	Maybe: strings.Fields(`--cloud -d --debug --from-pr --prompt-suggestions --remote-control -r --resume --teleport -w --worktree`),
	Many:  strings.Fields(`--add-dir --allowedTools --allowed-tools --betas --disallowedTools --disallowed-tools --file --mcp-config --tools`),
	None: strings.Fields(`--allow-account-switch --allow-dangerously-skip-permissions --ax-screen-reader --bg --background --bare --brief
		--chrome -c --continue --dangerously-skip-permissions --desktop --disable-slash-commands --exclude-dynamic-system-prompt-sections
		--fork-session --forward-subagent-text --ide --include-hook-events --include-partial-messages --no-chrome
		--no-session-persistence -p --print --replay-user-messages --restricted --safe-mode --strict-mcp-config --tmux --verbose`),
}

// WithoutPrompt leaves out the prompt that the first start was given. When an
// option is not known, what follows it may be its value or the prompt: that stays, and
// unsure says so without quoting it. A reset is refused then, and a restart has it again.
func (a Arity) WithoutPrompt(args []string) (out []string, unsure error) {
	out = []string{}
	option := func(i int) bool { return i < len(args) && len(args[i]) > 1 && args[i][0] == '-' }
	value := func(i int) bool { return i < len(args) && !option(i) }
	for i := 0; i < len(args) && args[i] != "--"; i++ {
		if !option(i) {
			continue
		}
		name, _, given := strings.Cut(args[i], "=")
		if slices.Contains(a.Prompt, name) {
			if !given {
				i++
			}
			continue
		}
		out = append(out, args[i])
		if given && strings.HasPrefix(name, "--") {
			continue
		}
		name = args[i]
		unclear := false
		switch {
		case slices.Contains(a.One, name), slices.Contains(a.Greedy, name):
			if i+1 < len(args) {
				i++
				out = append(out, args[i])
			}
			unclear = slices.Contains(a.Greedy, name) && value(i+1)
		case slices.Contains(a.Many, name):
			for ; value(i + 1); i++ {
				out = append(out, args[i+1])
			}
		case slices.Contains(a.Maybe, name):
			if value(i + 1) {
				i++
				out = append(out, args[i])
			}
		case !slices.Contains(a.None, name):
			unclear = value(i + 1)
		}
		if !unclear {
			continue
		}
		for ; value(i + 1); i++ {
			out = append(out, args[i+1])
		}
		if unsure == nil {
			unsure = fmt.Errorf("cannot tell whether the argument after %s is its value or the startup prompt; start the session with %s=<value>", name, name)
		}
	}
	return out, unsure
}

// again is Claude's arguments for one more start of this launcher: those of the
// first one, for the conversation id and without the prompt. The error is WithoutPrompt's.
func (c *Claude) again(args []string, id string) ([]string, error) {
	var rest []string
	for i := 0; i < len(args); i++ {
		name, _, given := strings.Cut(args[i], "=")
		switch {
		case args[i] == "--":
			rest = append(rest, args[i:]...)
			i = len(args)
		case slices.Contains(continueFlags, args[i]):
		case !slices.Contains(resumeFlags, name) && name != "--session-id":
			rest = append(rest, args[i])
		case !given:
			i++ // its value: this start has named its conversation
		}
	}
	rest, err := claudeArity.WithoutPrompt(rest)
	return append(Session{ID: id, File: c.file(id)}.startArgs(), rest...), err
}
