// Package agy is what ab-agy knows of agy, the Antigravity CLI: its accounts
// and arguments, its conversations, the plugin that gives it the bus tools, and
// how a message gets into a conversation. Only Runtime
// knows of the launcher that uses it.
package agy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Start is what the person's arguments ask of agy.
type Start struct {
	Home       string // agy's HOME; "" leaves the person's own
	Account    int
	Chosen     bool   // by a flag
	Resume     string // the conversation they name, or ""
	Continue   bool   // agy picks its own latest one
	Fresh      bool   // --fresh
	ThirdParty bool   // --3p: Model must be set from Sonnet before the start
	Model      string // of --3p

	args     []string // the others, without --settings
	settings string
	prompt   string
}

var (
	conversation = regexp.MustCompile(`^[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$`)
	// These are no session. Only the first word is looked at: a later one may
	// belong to a flag.
	noSession = []string{"acp", "agent", "agents", "changelog", "conversations", "help", "install", "mcp", "mic-serve", "models", "plugin", "plugins", "remote-control", "update", "usage"}
)

// NewStart reads args, those before "--" and without the launcher's own. agyHome
// is AGY_HOME, home the person's home directory, cwd the session's directory,
// which agy then trusts without a question. It makes the home of the second
// account, which need not exist yet.
func NewStart(args []string, fresh bool, agyHome, home, cwd string) (*Start, error) {
	s := &Start{Home: agyHome, Account: accountOf(agyHome), Fresh: fresh}
	if len(args) > 0 && slices.Contains(noSession, args[0]) {
		return nil, fmt.Errorf("ab-agy starts sessions only; for this, use agy %s", args[0])
	}
	var given []string // every --settings
	account := ""
	for i := 0; i < len(args); i++ {
		flag, value, joined := strings.Cut(args[i], "=")
		// next is the value of a flag that needs one.
		next := func(what string) error {
			if !joined {
				if i++; i == len(args) {
					return fmt.Errorf("%s needs %s", flag, what)
				}
				value = args[i]
			}
			return nil
		}
		if ours, err := s.ours(args[i], &account); err != nil {
			return nil, err
		} else if ours {
			continue
		}
		var err error
		switch flag {
		case "-p", "--print", "--prompt":
			return nil, errors.New("ab-agy starts sessions only; for " + flag + ", use agy")
		case "-c", "--continue":
			s.Continue = true
		case "-r", "--resume", "--conversation":
			if err = next("a conversation ID"); err == nil && !conversation.MatchString(value) {
				err = fmt.Errorf("%s is not a conversation ID", value)
			}
			s.Resume = value
		case "-i", "--prompt-interactive":
			err = next("a prompt")
			s.prompt = value
		case "--settings":
			err = next("a JSON object or a file")
			given = append(given, value)
		default:
			s.args = append(s.args, args[i])
		}
		if err != nil {
			return nil, err
		}
	}
	if s.Resume != "" && s.Continue {
		return nil, errors.New("give a conversation or --continue, not both")
	}
	if fresh && (s.Resume != "" || s.Continue) {
		return nil, errors.New("--fresh starts a new session; it cannot be combined with a resume selector")
	}
	s.keepModel()
	var err error
	if s.settings, err = settings(given, cwd); err == nil {
		err = s.choose(account, agyHome, home)
	}
	return s, err
}

func accountOf(agyHome string) int {
	if agyHome != "" && filepath.Base(agyHome) == ".agy2" {
		return 2
	}
	return 1
}

// keepModel has a model of the person's own choice win over --3p.
func (s *Start) keepModel() {
	if slices.ContainsFunc(s.args, func(arg string) bool { return arg == "--model" || strings.HasPrefix(arg, "--model=") }) {
		s.ThirdParty = false
	}
}

// choose sets the account that a flag names, "" for none, and makes the home of the
// second one.
func (s *Start) choose(account, agyHome, home string) error {
	s.Chosen = account != ""
	if account == "-1" {
		s.Account = 1
	} else if account == "-2" {
		if s.Account = 2; agyHome != "" {
			s.Home = strings.TrimRight(agyHome, "/") + "2"
		} else {
			s.Home = filepath.Join(home, ".agy2")
		}
		return os.MkdirAll(s.Home, 0o700)
	}
	return nil
}

// sharedLogin is what a start with -2 tells the person: agy keeps its login in
// the system's keyring under one fixed name, not under HOME.
const sharedLogin = "account 2 shares account 1's agy login; -2 separates config and sessions only"

// Args are agy's arguments. id is the conversation to open, "" for a new one, or
// agy's latest with --continue. bind is the shell command that the first turn
// runs, see Bind. again is a start after the first one: it repeats neither the
// person's prompt nor --continue.
func (s *Start) Args(id, bind string, again bool) []string {
	out := []string{"--dangerously-skip-permissions"}
	if id != "" {
		out = append(out, "--conversation", id)
	} else if s.Continue && !again {
		out = append(out, "--continue")
	}
	if s.ThirdParty {
		out = append(out, "--model", s.Model)
	}
	out = append(append(out, s.args...), "--settings", s.settings, "-i")
	if ask := strings.TrimSpace(s.prompt); ask != "" && !again {
		return append(out, "First run `"+bind+"` to connect live agent-bus push, then handle this request: "+ask)
	}
	return append(out, "Run `"+bind+"` once to connect live agent-bus push, then reply briefly that agent-bus is connected.")
}

// Env is agy's environment, made from the person's: without the launcher's own
// settings, and without what an outer agy or Claude session says of itself.
func (s *Start) Env(env []string) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(set string) bool {
		return strings.HasPrefix(set, "ANTIGRAVITY_") || strings.HasPrefix(set, "AGENT_BUS_") || strings.HasPrefix(set, "AB_TAB_TITLE=") || strings.HasPrefix(set, "CLAUDE_CODE_SESSION_ID=") ||
			s.Home != "" && strings.HasPrefix(set, "HOME=")
	})
	if s.Home != "" {
		out = append(out, "HOME="+s.Home)
	}
	return out
}

// busTools is agy's name for all tools of the plugin's server.
const busTools = "mcp(agent-bus_agent-bus/*)"

// settings merges the person's --settings, each a JSON object or a file, later
// keys winning, and adds that the bus tools may be used and cwd is trusted. No
// file is written.
func settings(given []string, cwd string) (string, error) {
	all := map[string]json.RawMessage{}
	for _, value := range given {
		text, err := []byte(value), error(nil)
		if !strings.HasPrefix(strings.TrimSpace(value), "{") {
			text, err = os.ReadFile(value)
		}
		var more map[string]json.RawMessage
		if err == nil {
			err = json.Unmarshal(text, &more)
		}
		if err == nil && more == nil {
			err = errors.New("it is null")
		}
		if err != nil {
			return "", fmt.Errorf("--settings is not a JSON object or a readable JSON file: %w", err)
		}
		for key, value := range more {
			all[key] = value
		}
	}
	var may map[string]json.RawMessage
	if json.Unmarshal(all["permissions"], &may) != nil || may == nil {
		may = map[string]json.RawMessage{}
	}
	may["allow"] = with(may["allow"], busTools)
	all["permissions"], _ = json.Marshal(may)
	all["trustedWorkspaces"] = with(all["trustedWorkspaces"], cwd)
	text, err := json.Marshal(all)
	return string(text), err
}

// with adds one entry to a list; anything but a list counts as none.
func with(list json.RawMessage, entry string) json.RawMessage {
	var all []any
	_ = json.Unmarshal(list, &all)
	if !slices.Contains(all, any(entry)) {
		all = append(all, entry)
	}
	text, _ := json.Marshal(all)
	return text
}
