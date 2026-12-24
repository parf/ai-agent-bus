package main

import (
	"encoding/json"
	"fmt"
	"os"
)

// sessionKeys are what a launcher's session file decides for the CLI: who is
// calling and which bus it reaches.
var sessionKeys = []string{"AGENT_BUS_TOKEN", "AGENT_BUS_NAME", "AGENT_BUS_ADDR", "AGENT_BUS_TLS_FINGERPRINT"}

// withoutSession is the command to act as your User from a session's shell.
// The runtime's environment holds the session's token beside the file, so it
// names both.
const withoutSession = "env -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_TOKEN agent-bus …"

// actOutside ends every refusal of a session file. On another bus the token given there
// takes the place of the one in the environment.
const actOutside = "As your User: " + withoutSession + "\nOn another bus: env -u AGENT_BUS_SESSION_FILE AGENT_BUS_TOKEN=<its token> agent-bus --addr=<bus> …"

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
	return nil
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
