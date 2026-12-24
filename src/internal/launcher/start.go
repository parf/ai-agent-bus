package launcher

import (
	"errors"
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
}

var (
	resumeFlags   = []string{"-r", "--resume"}
	continueFlags = []string{"-c", "--continue"}
	// Each opens a session the launcher could not tell from another.
	unboundFlags = []string{"--fork-session", "--from-pr", "--cloud", "--remote-control", "--background", "--bg"}
	sessionID    = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)
)

// NewStart reads args, Claude's own by now, and refuses what cannot be bound to
// one session before anything is locked, asked or written. It reads nothing in
// prompt, which starts with "--" and goes to Claude as it is.
func NewStart(args, prompt []string, fresh bool) (Start, error) {
	s := Start{args: args, prompt: prompt, fresh: fresh, resume: option(args, resumeFlags...), newID: option(args, "--session-id"), resuming: has(args, resumeFlags...)}
	switch {
	case fresh && (s.resuming || has(args, continueFlags...) || has(args, "--session-id")):
		return Start{}, errors.New("--fresh starts a new session; it cannot be combined with a resume selector")
	case has(args, unboundFlags...):
		return Start{}, errors.New("this session mode cannot be bound by the launcher; start an interactive session")
	case s.resuming && s.resume == "":
		return Start{}, errors.New("give a session ID or name to resume")
	case s.newID != "" && !sessionID.MatchString(s.newID):
		return Start{}, errors.New("invalid session ID")
	case has(args, "--dangerously-load-development-channels"):
		return Start{}, errors.New("use the approved agent-bus channel plugin; development channels are not supported")
	}
	return s, nil
}

// Candidates are the sessions this start may take, the best first. None means a
// new one. sessions is the directory's, the newest first; explicit is the bus
// name asked for, or "".
//
// An explicit name takes the newest session that has it. When none does, it
// takes the directory's newest unless that has a name already.
func (s Start) Candidates(sessions []Session, bindings Bindings, explicit string) ([]Session, error) {
	switch {
	case s.newID != "":
		return []Session{{ID: s.newID}}, nil
	case s.resume != "":
		var found []Session
		for _, session := range sessions {
			if session.ID == s.resume || session.Title == s.resume {
				found = append(found, session)
			}
		}
		if len(found) != 1 {
			return nil, errors.New("session selector must match exactly one session in this directory")
		}
		return found, nil
	case s.fresh || len(sessions) == 0:
		return nil, nil
	case explicit == "":
		return sessions[:1], nil
	}
	var mine []Session
	newestBound := false
	for i, session := range sessions {
		saved, err := bindings.Saved(session.ID)
		if err != nil {
			return nil, err
		}
		if saved != nil && saved.fits(explicit) && mine == nil {
			mine = []Session{session}
		}
		newestBound = newestBound || i == 0 && saved != nil
	}
	if mine == nil && !newestBound {
		return sessions[:1], nil
	}
	return mine, nil
}

// Args are Claude's arguments for the session this start took. The mode is
// always auto, whatever the person asked for. The prompt is last: Claude reads
// no option behind "--".
func (s Start) Args(taken Taken) []string {
	args := s.args
	if s.newID == "" && (!s.resuming || has(args, continueFlags...)) {
		args = append(taken.session.startArgs(), slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return slices.Contains(continueFlags, arg) })...)
	}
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
	return append(append(out, "--permission-mode", "auto"), s.prompt...)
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
