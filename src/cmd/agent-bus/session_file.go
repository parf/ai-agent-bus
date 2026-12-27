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

// A refusal in a session's shell is mostly read by the session's agent. It
// never prints a command for acting as the User: that is theirs to decide.
const (
	ifYouAreTheUser = "If you are the User, use a terminal of your own."
	tellYourUser    = "Tell your User. Acting as them is for them to decide. " + ifYouAreTheUser
)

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
		set, token := os.Getenv(busclient.TokenBusKey), os.Getenv("AGENT_BUS_TOKEN")
		if set == "" || token == "" {
			return nil
		}
		addr, err := addressIn(clientEnv)
		if err != nil {
			return err
		}
		cliAddress = addr // the one checked here is the one called
		return busclient.CheckTokenBus(set, token, addr)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("AGENT_BUS_SESSION_FILE: %v; the launcher session may have ended. Nothing was sent.\n%s", err, tellYourUser)
	}
	var env map[string]any
	if err := json.Unmarshal(data, &env); err != nil {
		return fmt.Errorf("AGENT_BUS_SESSION_FILE %s is not a session file: %v. Nothing was sent.\n%s", path, err, tellYourUser)
	}
	if env["AGENT_BUS_LOST"] == "1" {
		return fmt.Errorf("AGENT_BUS_SESSION_FILE %s: another session has taken over the name %v (--take-over); nothing was sent.\nThis session has no name on the bus any more. %s", path, env["AGENT_BUS_NAME"], tellYourUser)
	}
	bus, _ := env["AGENT_BUS_ADDR"].(string)
	named, by := cliAddress, "--addr"
	if named == "" {
		named, by = os.Getenv("AGENT_BUS_ADDR"), "AGENT_BUS_ADDR"
	}
	if named != bus {
		return fmt.Errorf("AGENT_BUS_SESSION_FILE %s: %s, but %s; nothing was sent.\nFrom this shell only the session's own bus can be called. Another bus, or acting as your User, is for your User to decide. %s", path, sessionBus(bus), namedBus(by, named), ifYouAreTheUser)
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
	return fmt.Sprintf("This shell acts as its session, %s%s. Whether to do this as your User is for them to decide: ask them. %s", sessionName, why, ifYouAreTheUser)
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
