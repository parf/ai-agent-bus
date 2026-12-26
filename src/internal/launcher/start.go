package launcher

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
)

// Start is which session a command line asks for.
type Start struct {
	args     []string
	prompt   []string // from "--" on
	fresh    bool
	resume   string // --resume's ID or title
	newID    string // --session-id's
	resuming bool   // --resume is there
	askAI    bool   // Ask AI's own start
	name     string // the bus name asked for, or ""
	refusal  error  // what Take says to any session, or nil
	title    string // what the person calls the session from now on, or ""
}

var (
	resumeFlags   = []string{"-r", "--resume"}
	continueFlags = []string{"-c", "--continue"}
	// Each opens a session the launcher could not tell from another.
	unboundFlags = []string{"--fork-session", "--from-pr", "--cloud", "--remote-control", "--background", "--bg"}
	sessionID    = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)
)

// AskFor is the start of another runtime than Claude: which conversation it asks
// for, by ID or title, or "" for the newest that fits its name.
func (c *Claim) AskFor(resume string) {
	c.Start = Start{fresh: c.Options.Fresh, resume: resume, name: c.Explicit}
}

// NewStart reads args, Claude's own by now, and refuses what cannot be bound to
// one session before anything is locked, asked or written. It reads nothing in
// prompt, which starts with "--" and goes to Claude as it is.
//
// name is AGENT_BUS_NAME as it is set, or "". Capitals and spaces around it do
// not count.
func NewStart(args, prompt []string, fresh bool, name string) (Start, error) {
	return newStart(args, prompt, fresh, false, name)
}

// InAskAI refuses a start in the shell of Claude's Ask AI session, or is nil: the other
// runtimes' shells do not have the variable. The runner starts Ask AI with the TypeScript
// launcher itself, never with an ab-* script.
func InAskAI(runtime string) error {
	if _, ask := os.LookupEnv("AGENT_BUS_ASK_AI_BRIDGE"); !ask {
		return nil
	}
	return fmt.Errorf("this shell belongs to Ask AI; start ab-%s in a terminal of your own", runtime)
}

// NewAskAIStart is NewStart for the start that Ask AI's runner makes. It names
// its session by --session-id, and a restart finds that session's binding. It
// needs a name: under any other than the one the runner sets, nothing would mark
// the session as Ask AI's.
//
// A start is Ask AI's as soon as AGENT_BUS_ASK_AI_BRIDGE is set, even to
// nothing: the caller refuses a path that is empty or relative, and never takes
// it for an ordinary start.
func NewAskAIStart(args, prompt []string, fresh bool, name string) (Start, error) {
	return newStart(args, prompt, fresh, true, name)
}

func newStart(args, prompt []string, fresh, askAI bool, name string) (Start, error) {
	s := Start{askAI: askAI, args: args, prompt: prompt, fresh: fresh, resume: option(args, resumeFlags...), newID: option(args, "--session-id"), resuming: has(args, resumeFlags...), name: strings.ToLower(strings.TrimSpace(name))}
	switch {
	case askAI && s.newID == "":
		return Start{}, errors.New("an Ask AI start needs --session-id <uuid>")
	case fresh && (s.resuming || has(args, continueFlags...) || has(args, "--session-id")):
		return Start{}, errors.New("--fresh starts a new session; it cannot be combined with a resume selector")
	case askAI && s.name == "":
		return Start{}, errors.New("an Ask AI start needs its bus name: the runner sets AGENT_BUS_NAME")
	case has(args, unboundFlags...):
		return Start{}, errors.New("this session mode cannot be bound by the launcher; start an interactive session")
	case s.resuming && s.resume == "":
		return Start{}, errors.New("give a session ID or name to resume")
	case s.newID != "" && !sessionID.MatchString(s.newID):
		return Start{}, errors.New("invalid session ID")
	}
	if has(args, "--dangerously-load-development-channels") {
		s.refusal = errDevelopment
	}
	return s, nil
}

var errDevelopment = errors.New("use the approved agent-bus channel plugin; development channels are not supported")

// Candidates are the sessions this start may take, the best first. None means a
// new one. sessions is the directory's, the newest first.
//
// A start under a bus name takes the newest session that has it. When none does, it
// takes the directory's newest unless that has a name already.
//
// An ordinary start passes over the sessions that Ask AI opened, and refuses one
// that is asked for; Ask AI's own start does not. A binding that makes no sense
// stops only a start that needs it. One without a selector and under a bus name
// needs them all: any of them may hold that name.
func (s Start) Candidates(sessions []Session, bindings Bindings) ([]Session, error) {
	asked := sessions
	if s.newID != "" {
		asked = []Session{{ID: s.newID}}
	}
	ours := slices.DeleteFunc(slices.Clone(asked), func(session Session) bool {
		saved, err := bindings.Saved(session.ID)
		return !s.askAI && err == nil && saved != nil && saved.askAI()
	})
	if (s.newID != "" || s.resume != "") && slices.ContainsFunc(asked, s.asksFor) && !slices.ContainsFunc(ours, s.asksFor) {
		return nil, errors.New("that session was opened by Ask AI; an ordinary start does not resume it")
	}
	sessions = ours
	switch {
	case s.newID != "":
		return sessions, nil
	case s.resume != "":
		found := slices.DeleteFunc(sessions, func(session Session) bool { return !s.asksFor(session) })
		if len(found) != 1 {
			return nil, errors.New("session selector must match exactly one session in this directory")
		}
		return found, nil
	case s.fresh || len(sessions) == 0:
		return nil, nil
	case s.name == "":
		return sessions[:1], nil
	}
	var mine []Session
	newestBound := false
	for i, session := range sessions {
		saved, err := bindings.Saved(session.ID)
		if err != nil {
			return nil, err
		}
		if saved != nil && saved.fits(s.name) && mine == nil {
			mine = []Session{session}
		}
		newestBound = newestBound || i == 0 && saved != nil
	}
	if mine == nil && !newestBound {
		return sessions[:1], nil
	}
	return mine, nil
}

// Take reads the binding of the session this start locked, one of its
// Candidates or a new one; nil without one. Under a bus name, a resumed session must have
// that name already.
//
// Which session is right, Candidates decides. Take refuses only another ID than
// --session-id's, another ID or title than --resume's, and an old session under
// --fresh.
func (s Start) Take(session Session, bindings Bindings) (*Binding, error) {
	if s.refusal != nil {
		return nil, s.refusal
	}
	if !s.asksFor(session) {
		return nil, fmt.Errorf("session %q is not the one this start asks for", session.ID)
	}
	saved, err := bindings.Saved(session.ID)
	if err != nil {
		return nil, err
	}
	if saved != nil && s.name != "" && !saved.fits(s.name) {
		return nil, errors.New("resumed session has a different bus name; use its existing identity")
	}
	return saved, nil
}

func (s Start) asksFor(session Session) bool {
	switch {
	case session.ID == "":
		return false
	case s.newID != "":
		return session.ID == s.newID
	case s.resume != "":
		return session.ID == s.resume || session.Title == s.resume
	}
	return !s.fresh || session.File == ""
}

// claudeArgs opens session. The mode is always auto, whatever the person asked
// for. The prompt is last: Claude reads no option behind "--".
func (s Start) claudeArgs(session Session) []string {
	args := s.args
	if s.newID == "" && s.resuming {
		args = resumeByID(args, session.ID)
	}
	if s.newID == "" && (!s.resuming || has(args, continueFlags...)) {
		args = append(session.startArgs(), slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return slices.Contains(continueFlags, arg) })...)
	}
	return append(s.autoMode(args), s.prompt...)
}

func (Start) autoMode(args []string) []string {
	out := []string{}
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--permission-mode":
			i++
		case args[i] == "--enable-auto-mode" || strings.HasPrefix(args[i], "--permission-mode="):
		default:
			out = append(out, args[i])
		}
	}
	return append(out, "--permission-mode", "auto")
}

// resumeByID puts the chosen session's ID in every place where the start asks
// for one: a title may have two sessions, and Claude would look for itself.
// -r=<title> becomes two arguments, since after a one-letter option the "="
// belongs to the value.
func resumeByID(args []string, id string) []string {
	var out []string
	for i, arg := range args {
		switch {
		case slices.Contains(resumeFlags, arg):
			out = append(out, arg, id)
		case i > 0 && slices.Contains(resumeFlags, args[i-1]) && !strings.HasPrefix(arg, "-"):
		case strings.HasPrefix(arg, "-r="):
			out = append(out, "-r", id)
		case strings.HasPrefix(arg, "--resume="):
			out = append(out, "--resume="+id)
		default:
			out = append(out, arg)
		}
	}
	return out
}

// option is the value of the first of names that has one. A next argument that
// starts with a dash is none.
func option(args []string, names ...string) string {
	for i, arg := range args {
		for _, name := range names {
			if value, ok := strings.CutPrefix(arg, name+"="); ok {
				return value
			}
			if arg == name && i+1 < len(args) && args[i+1] != "" && args[i+1][0] != '-' {
				return args[i+1]
			}
		}
	}
	return ""
}

func has(args []string, names ...string) bool {
	return slices.ContainsFunc(args, func(arg string) bool {
		name, _, _ := strings.Cut(arg, "=")
		return slices.Contains(names, name)
	})
}
