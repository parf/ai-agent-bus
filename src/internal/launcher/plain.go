package launcher

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/parf/ai-agent-bus/internal/version"
)

// Plain is a start on a machine without a bus: only the runtime's program, with no
// name, no lock and no bus tools.
type Plain struct {
	Runtime, Cwd string
	Title        string // the conversation's, for the tab; may be empty
	Options      Options
	Account      int                     // as Claim.Account
	Ready        func(warn func(string)) // called once before the program; may be nil
	// Command is the program, in the conversation that the person asks for or else in
	// the newest one: after a crash the one that has just ended. env is for its
	// environment, which has nothing of the bus. first is false after a crash: then
	// the prompt is not given again.
	Command func(env []string, first bool) (*exec.Cmd, error)
}

// RunPlain runs p, and gives the launcher's exit code. why is FindBus's error: any
// but ErrNoBus ends the start.
func (f *Foreground) RunPlain(p Plain, why error) int {
	fail := func(err error) int { f.Fail(err.Error()); return 1 }
	switch {
	case !errors.Is(why, ErrNoBus): // there is one, and the person must not lose it unseen
		return fail(why)
	case p.Options.Fresh:
		return fail(errors.New("--fresh starts a named session, and the bus is not configured"))
	case p.Options.TakeOver:
		return fail(errors.New("--take-over takes a name on the bus, and the bus is not configured"))
	}
	if p.Options.Restart > 0 {
		if _, err := p.Command(nil, false); err != nil {
			return fail(fmt.Errorf("--restart: %w", err))
		}
	}
	f.Warn("bus is not configured; starting a plain runtime session")
	home, _ := os.UserHomeDir()
	tab := OpenTab(p.Runtime, p.Cwd, home, f.tty.out >= 0, os.Getenv, func(text string) { f.put(os.Stdout, text) })
	defer tab.Close()
	if p.Account > 0 {
		tab.Account(p.Account)
	}
	if p.Ready != nil {
		p.Ready(f.Warn)
	}
	if p.Title != "" {
		tab.Label(&p.Title) // one that cannot be shown changes nothing
	}
	failures := crashes{first: p.Options.Restart}
	for first := true; ; first = false {
		cmd, err := p.Command(tab.Env(), first)
		if err != nil {
			return fail(err)
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		began := time.Now()
		tab.Again()
		run := f.program(cmd, nil, nil, func() {})
		switch {
		case f.ctx.Err() != nil && (!run.started || run.code < 0):
			return int(f.code.Load())
		case !run.started && (first || failures.first == 0):
			return fail(run.err)
		case !run.started:
			run.code = 1
		case run.code == 0 || failures.first == 0 || f.ctx.Err() != nil:
			return run.code
		}
		how, ran := ended(cmd, run.code), time.Since(began)
		if !run.started { // an update may be replacing its file
			how, ran = "it did not start: "+oneLine(run.err.Error()), 0
		}
		again, err := f.pause(called(p.Runtime), &failures, how, ran, nil, nil)
		if err != nil {
			f.Fail(err.Error())
			return run.code
		} else if !again {
			return int(f.code.Load())
		}
	}
}

// Enter makes dir, as the person gave it, the working directory, and gives its real
// path. It counts from where the launcher really is: PWD may name a link to there. As
// in the TypeScript launcher, ".." takes back the name before it, also a link's.
func Enter(dir string) (string, error) {
	real, err := os.Getwd()
	if err == nil {
		real, err = filepath.EvalSymlinks(real)
	}
	if err == nil && !filepath.IsAbs(dir) {
		dir = filepath.Join(real, dir)
	}
	if err == nil {
		real, err = filepath.EvalSymlinks(filepath.Clean(dir))
	}
	if err == nil {
		err = os.Chdir(real)
	}
	if err != nil {
		return "", err
	}
	real = asSpelled(real)
	return real, os.Setenv("PWD", real)
}

// In has the session work in dir, as the person gave it to the runtime's own option.
func (c *Claim) In(dir string) (err error) {
	c.Cwd, err = Enter(dir)
	return err
}

// choosing is what each runtime's help says of the options that name or choose the session.
var choosing = map[string]string{
	"claude":   "-n, --name <name> titles the session and makes its bus name from it; AGENT_BUS_NAME wins.\n-r, --resume <id or title>, -c, --continue and --session-id <uuid> choose the session; the launcher finds or checks it.\n",
	"codex":    "resume <id or title> chooses the session; the launcher finds it.\n",
	"opencode": "-s, --session <id or title> and -c, --continue choose the session; the launcher finds it.\n",
	"agy":      "-r, --resume, --conversation <id> choose the conversation by its ID; with -c, --continue agy picks its latest.\n",
}

// Help is a launcher's --help. own are the lines that only this one has, each ending
// in a line break, or "".
func Help(runtime, own string) string {
	return fmt.Sprintf(`ab-%s: launch %s with agent-bus tools and messaging.
Discovers your local socket; AGENT_BUS_ADDR overrides discovery. AGENT_BUS_TOKEN supplies a token when needed.
AGENT_BUS_NAME sets the preferred bus identity. Automatic execution and continuation are enforced.
%s%s--descr <purpose> sets an optional record description; defaults to runtime and cwd; resumes refresh automatic descriptions and keep custom purposes.
--tag <a,b> (repeatable) groups sessions for ls filtering and agent-bus call --tagged; --tag '' clears custom tags. Resumes keep tags unless set.
--fresh starts the name's session under a new ID instead of resuming; the old transcript stays on disk and later starts resume the new one. Not with a resume selector.
--take-over takes the bus name from a live session that holds it; that session is told and stops receiving. Without it a live name is refused.
--restart[=<timeout>] restarts a crashed TUI after 30s (default), seconds (10), or minutes (2m). Clean exit quits. Ctrl-C during the wait stops.
Other arguments are forwarded to the runtime. Session state: XDG_STATE_HOME/agent-bus/sessions.
See docs/06-launchers.md#smart-launchers.
%s
`, runtime, runtime, own, choosing[runtime], version.Copyright)
}
