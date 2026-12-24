package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/parf/ai-agent-bus/internal/busclient"
)

// sessionKeys are what a launcher's session file decides for the CLI: who is
// calling and which bus it reaches.
var sessionKeys = []string{"AGENT_BUS_TOKEN", "AGENT_BUS_NAME", "AGENT_BUS_ADDR", "AGENT_BUS_TLS_FINGERPRINT"}

// withoutSession is the command to act as your User from a session's shell.
// The runtime's environment holds the session's token beside the file, so it
// names both.
const withoutSession = "env -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_TOKEN agent-bus …"

// actOutside ends every refusal of a session file. On another bus the token given there
// takes the place of the one in the environment; before env, not after it, it
// is no program's argument, which others on the machine could read.
const actOutside = "As your User: " + withoutSession + "\nOn another bus: AGENT_BUS_TOKEN=<its token> env -u AGENT_BUS_SESSION_FILE agent-bus --addr=<bus> …"

// loadSessionFile: a launcher session's runtime carries AGENT_BUS_SESSION_FILE,
// the private file the launcher rewrites on a rename, while the environment it
// started with keeps the old identity. When the variable is set, the file alone
// decides: a key it lacks is unset, and a file that cannot be read refuses the
// call rather than fall back to that stale identity. The file's token is for
// the file's bus alone, and a rename never moves the bus: a call naming any
// other address, by --addr or AGENT_BUS_ADDR, is refused before anything is
// sent. The comparison is of the strings as given, so another spelling of the
// same bus is refused too, and the refusal shows both. A session whose name
// another one took over keeps its file with AGENT_BUS_LOST in it, and the token
// there now speaks for that other session: every call is refused
// (docs/06-launchers.md#the-sessions-shell-after-a-rename).
func loadSessionFile() error {
	path := os.Getenv("AGENT_BUS_SESSION_FILE")
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("AGENT_BUS_SESSION_FILE: %v; the launcher session may have ended.\n%s", err, actOutside)
	}
	var env map[string]any
	if err := json.Unmarshal(data, &env); err != nil {
		return fmt.Errorf("AGENT_BUS_SESSION_FILE %s is not a session file: %v.\n%s", path, err, actOutside)
	}
	if env["AGENT_BUS_LOST"] == "1" {
		return fmt.Errorf("AGENT_BUS_SESSION_FILE %s: another session has taken over the name %v (--take-over); nothing was sent.\n%s", path, env["AGENT_BUS_NAME"], actOutside)
	}
	bus, _ := env["AGENT_BUS_ADDR"].(string)
	named, by := cliAddress, "--addr"
	if named == "" {
		named, by = os.Getenv("AGENT_BUS_ADDR"), "AGENT_BUS_ADDR"
	}
	if named != bus {
		return fmt.Errorf("AGENT_BUS_SESSION_FILE %s: %s, but %s; nothing was sent.\n%s", path, sessionBus(bus), namedBus(by, named), actOutside)
	}
	for _, key := range sessionKeys {
		if v, ok := env[key].(string); ok && v != "" {
			os.Setenv(key, v)
		} else {
			os.Unsetenv(key)
		}
	}
	sessionName, _ = env["AGENT_BUS_NAME"].(string)
	return nil
}

// sessionName is whom the session file made this process, or "" when it acts
// as somebody else.
var sessionName string

// answered is the daemon's last answer, a good one too: an older refusal says
// nothing of what failed after it.
var answered atomic.Pointer[busclient.Refusal]

func heard(code int, body string) { answered.Store(&busclient.Refusal{Status: code, Body: body}) }

// lacksRights says whether a refusal is about what the caller may do. The
// daemon answers 403 for a suspended caller and a failed enrolment too, and
// there another name does not help.
func lacksRights(r *busclient.Refusal) bool {
	var said struct{ Kind string }
	return r.Status == http.StatusForbidden && json.Unmarshal([]byte(r.Body), &said) == nil && (said.Kind == "acl" || said.Kind == "authority")
}

// hidesNoRights are the verbs that answer "no such name" for a record that is
// there and that the caller may not see.
var hidesNoRights = []string{"config", "ls", "manage", "schedule", "secret", "unsubscribe"}

// sessionHint is the line after a refusal for lack of rights of a call made
// under a session's name. Its reader is mostly the session's agent: it says
// whom the shell acts as, and that acting as the User is the User's to want.
func sessionHint(verb string, err error) string {
	if sessionName == "" {
		return ""
	}
	refused := answered.Load()
	errors.As(err, &refused)
	if refused == nil {
		return ""
	}
	why := ""
	switch {
	case lacksRights(refused):
	case refused.Status == http.StatusNotFound && slices.Contains(hidesNoRights, verb) && strings.Contains(err.Error(), "no such name"):
		why = ": the name may not exist, or this session may not see it"
	default:
		return ""
	}
	return fmt.Sprintf("This shell acts as its session, %s%s. Only if your User wants this done as themselves: %s", sessionName, why, withoutSession)
}

// sessionBus says which bus the session file names, its address as written.
func sessionBus(addr string) string {
	if addr == "" {
		return "the session file names no address (the local socket)"
	}
	return fmt.Sprintf("the session's bus is %q", addr)
}

// namedBus says which bus the call names and by what, its address as given.
func namedBus(by, addr string) string {
	if addr == "" {
		return by + " is unset (the local socket)"
	}
	return fmt.Sprintf("%s is %q", by, addr)
}
