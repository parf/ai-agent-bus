package launcher

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
)

// fileTools read or write a file that Claude names, so Claude asks the person
// for each call. FILE_TOOLS in mcp/tool-access.ts says why.
var fileTools = []string{"ab_bigfile_get", "ab_bigfile_put"}

// BusArgs opens Claude's arguments in an ordinary start: the bus tools that it
// may call without a question, and the channel that brings messages into the
// session. Ask AI's start has tools of its own, some of these denied, and
// --no-chrome.
func BusArgs() []string {
	var tools []string
	for _, name := range mcp.Names() {
		if !slices.Contains(fileTools, name) {
			tools = append(tools, "mcp__plugin_agent-bus_agent-bus__"+name)
		}
	}
	return []string{"--allowedTools", strings.Join(tools, ","), "--channels", "plugin:agent-bus@agent-bus-local"}
}

// quiet turns off what would ask or tell the person something at the start.
var quiet = []string{"CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY=1", "DISABLE_COST_WARNINGS=1", "CLAUDE_CODE_AUTO_CONNECT_IDE=false", "CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL=1"}

// ClaudeEnv is Claude's environment in an ordinary start, made from the
// person's: without the launcher's own settings, a token among them, and quiet
// where the person has not said otherwise. Even an empty value is the person's.
// args are those before "--". Ask AI's start is not made quiet. The caller adds
// what the start itself decides: the session's bus settings, CLAUDE_CONFIG_DIR
// for another account, and the title variables when it has a terminal.
func ClaudeEnv(env, args []string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(set string) bool {
		return strings.HasPrefix(set, "AGENT_BUS_") || strings.HasPrefix(set, "AB_TAB_TITLE=")
	})
	defaults := quiet
	// These two outrank the variable.
	if !slices.Contains(args, "--chrome") && !slices.Contains(args, "--no-chrome") {
		defaults = append(slices.Clone(quiet), "CLAUDE_CODE_ENABLE_CFC=0")
	}
	for _, set := range defaults {
		name, _, _ := strings.Cut(set, "=")
		if !slices.ContainsFunc(env, func(have string) bool { return strings.HasPrefix(have, name+"=") }) {
			env = append(env, set)
		}
	}
	return env
}

type settings map[string]json.RawMessage

// LaunchSettings approves the MCP servers of the project in an ordinary start,
// so that Claude does not ask about them; Ask AI's start has a settings file of
// its own. args are those before "--". Claude takes only the last --settings,
// whole: all that the person gave are merged over ours into one, later keys
// winning, and the caller merges the hooks for the tab's state in later. A file
// is read and never written. Numbers stay as they were written, where the
// TypeScript launcher rounds a long one and makes null of 1e999.
func LaunchSettings(args []string) ([]string, error) {
	all := settings{"enableAllProjectMcpServers": json.RawMessage("true")}
	rest := []string{}
	for i := 0; i < len(args); i++ {
		value, given := strings.CutPrefix(args[i], "--settings=")
		if args[i] == "--settings" {
			if i++; i == len(args) {
				return nil, errors.New("--settings needs a JSON object or a file")
			}
			value, given = args[i], true
		}
		if !given {
			rest = append(rest, args[i])
			continue
		}
		more, err := readSettings(value)
		if err != nil {
			return nil, err
		}
		if all, err = all.with(more); err != nil {
			return nil, err
		}
	}
	text, err := json.Marshal(all)
	return append(rest, "--settings", string(text)), err
}

// readSettings reads the settings themselves or the file that value names.
func readSettings(value string) (settings, error) {
	text, err := []byte(value), error(nil)
	if !strings.HasPrefix(strings.TrimSpace(value), "{") {
		text, err = os.ReadFile(value)
	}
	var read json.RawMessage
	if err == nil {
		err = json.Unmarshal(text, &read)
	}
	if err != nil {
		return nil, fmt.Errorf("--settings is not a JSON object or a readable JSON file: %w", err)
	}
	s, ok := object(read)
	if !ok {
		return nil, errors.New("--settings must be a JSON object")
	}
	if hooks, given := s["hooks"]; given {
		if _, ok := object(hooks); !ok {
			return nil, errors.New("--settings hooks must be a JSON object")
		}
	}
	return s, nil
}

// with adds more: its keys win, but hooks of both run, event by event.
func (s settings) with(more settings) (settings, error) {
	out := maps.Clone(s)
	maps.Copy(out, more)
	ours, ok := object(s["hooks"])
	theirs, also := object(more["hooks"])
	if !ok || !also {
		return out, nil
	}
	events := map[string][]json.RawMessage{}
	for _, hooks := range []settings{ours, theirs} {
		for event, given := range hooks {
			var list []json.RawMessage
			_ = json.Unmarshal(given, &list) // anything but a list counts as none
			events[event] = append(append([]json.RawMessage{}, events[event]...), list...)
		}
	}
	text, err := json.Marshal(events)
	out["hooks"] = text
	return out, err
}

// object reads a JSON object; null is none.
func object(text json.RawMessage) (settings, bool) {
	var o settings
	return o, json.Unmarshal(text, &o) == nil && o != nil
}
