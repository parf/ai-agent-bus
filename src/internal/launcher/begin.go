package launcher

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/parf/ai-agent-bus/internal/busclient"
)

// NewClaim is a start of runtime on the bus at addr, with what the environment
// and the working directory say. The caller closes its Owner and, unless Run got
// that far, its Locks. Ready and Start are still missing.
func NewClaim(runtime, addr, home string) (*Claim, error) {
	here, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	route := routeOf(os.Environ(), here)
	if err := reachable(addr, route); err != nil {
		return nil, err
	}
	dial := func(addr, token string) (*busclient.Client, error) {
		return busclient.New(busclient.Options{Addr: addr, Token: token, Tokenless: token == "", Pin: os.Getenv("AGENT_BUS_TLS_FINGERPRINT"), Route: route})
	}
	state := filepath.Join(cmp.Or(os.Getenv("XDG_STATE_HOME"), filepath.Join(home, ".local/state")), "agent-bus/sessions")
	bindings, err := OpenBindings(state, runtime)
	if err != nil {
		return nil, err
	}
	locks, err := OpenLocks(bindings)
	if err != nil {
		return nil, err
	}
	owner, err := dial(addr, os.Getenv("AGENT_BUS_TOKEN"))
	if err != nil {
		return nil, errors.Join(err, locks.Close())
	}
	return &Claim{Owner: owner, Dial: dial, Locks: locks, Bindings: bindings, Runs: filepath.Join(state, "runs"),
		Runtime: runtime, Cwd: here, Addr: addr, Realm: os.Getenv("AGENT_BUS_REALM")}, nil
}

// Begin reads what every launcher takes: its options out of args, which are the
// person's without the program, and the session's name out of env. It gives the
// rest of args, the runtime's own; Options.Prompt has what is behind "--". The
// caller has set Cwd, whose links Begin follows, and closes Locks also after an error.
//
// It takes no session: which there are, the runtime tells once Run has opened it.
func (c *Claim) Begin(args, env []string) (rest []string, err error) {
	if c.Options, err = ParseOptions(args); err != nil {
		return nil, err
	}
	if c.Cwd, err = filepath.EvalSymlinks(c.Cwd); err != nil {
		return nil, err
	}
	c.Explicit = strings.ToLower(strings.TrimSpace(setting(env, "AGENT_BUS_NAME")))
	return c.Options.Args, nil
}
