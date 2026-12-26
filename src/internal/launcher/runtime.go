package launcher

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Runtime is what is different when a session is Claude's, Codex's, OpenCode's
// or agy's. Everything else is the launcher's: the name, the locks, the session's
// file, the signals, the terminal and the reset. Only what two of them need is asked here.
type Runtime interface {
	// Open makes ready what the conversations are read from, a server say. The
	// session has no name and no file yet. When ctx ends, Open gives up.
	Open(ctx context.Context, place Place) error
	// Sessions are the directory's conversations, the newest first.
	Sessions(ctx context.Context) ([]Session, error)
	// New is a new conversation. When the runtime tells its ID only later, this
	// one is made up and begins with MadeUp, until Place.Rebind. For a reset old is the one that it
	// follows, which must be at rest before New returns; else old is "".
	New(ctx context.Context, old string) (Session, error)
	// Command is the program for the terminal: at the first start with all that
	// the person asked for, later only with what holds for another conversation
	// too, without their prompt. settings say of the session what its environment has
	// to. Without them it is only asked whether the prompt can be left out: an error
	// says why not. A reset is refused then, and after a crash the program has it once
	// more. It gets its terminal from the launcher and stays in its process group.
	Command(session Session, settings []string, first bool) (*exec.Cmd, error)
	// Deliver gives the conversation session a message, which is a peer's and never the
	// person's. nil says that the runtime has it for certain. ErrNotNow: it is
	// given again with the same id, as often as that is said, also when ctx has
	// ended: a runtime that knows an id again may always say so. After a reset that is
	// to the new conversation. ErrUnknown, or ctx's error alone: it may have arrived,
	// so this session never brings it again. Any other error is a refusal; the third one
	// drops it. An error never quotes the message: it goes to the screen. ctx
	// has no limit of time but the session's.
	Deliver(ctx context.Context, session string, m Message) error
	// Tools says what becomes of the bus tools of a conversation that a reset leaves.
	Tools() Tools
	// Down is closed when the session cannot go on, as when the server has
	// died. nil: that does not happen.
	Down() <-chan struct{}
	// Close ends what Open began, also when Open failed. It comes after the
	// program's end and before the locks are free.
	Close() error
}

// Binder is a Runtime whose conversation tells of itself while it runs, by a
// program of its own that reads the session's file, like the bus tools. Nothing of it
// is checked but the key and the size: the runtime takes only an ID of the form that
// it uses, and only an address of this machine, and then calls Place.Rebind.
type Binder interface {
	// Bind takes what was sent, a JSON value, and answers in words for the
	// program. It may be called again at any time, also twice at once. An error
	// changes nothing and quotes no secret of what was sent.
	Bind(sent []byte) (string, error)
}

// ToolStarter is a Runtime that can bring back the bus tools of the conversation that
// runs, when they have ended without a word.
type ToolStarter interface {
	// StartTools starts them again. nil says that it was asked for, not that they
	// run: the launcher sees that on the bus. It is called once for each loss, with
	// a limit of time, while the program runs.
	StartTools(ctx context.Context) error
}

// Tools is what the bus tools of a conversation do once it has been left.
type Tools int

const (
	ToolsEnd   Tools = iota // they end with the program, and let go of the name
	ToolsServe              // they are the next conversation's too
)

// Place is what a runtime gets of the session it works for.
type Place struct {
	// Settings are for the environment of a program that runs before the session
	// has its name: where its file will be, the bus, the release, and that this
	// machine's own addresses need no proxy. PATH too, when the bus tools are not on
	// the person's.
	Settings []string
	// Tools is the program of the session's bus tools, an agent-bus.
	Tools string
	// State sets the marker in the tab's title: MarkAsk while the session waits for
	// the person, MarkStop after an answer that EndsWithStop, MarkNone once it goes on.
	// A reset and Rebind clear it.
	State func(mark string)
	// Rebind says that the session's conversation is id: the runtime has told it
	// only now, or the person has changed it. It is refused, and nothing is
	// changed, when another launcher has it, and before the session has its name.
	Rebind func(id string) error
}

// lightRelease names the release whose background process all bus tools of a session
// use, a server's and a fork's too: the launcher's own, also when the programs are
// updated while it runs.
const lightRelease = "AGENT_BUS_LIGHT_RELEASE"

// called is a runtime's name for the person.
func called(runtime string) string {
	switch runtime {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	case "opencode":
		return "OpenCode"
	}
	return runtime
}

// MadeUp begins an ID that a runtime made up because its conversation has not told
// of itself yet. The program knows no such conversation.
const MadeUp = "new-"

// resuming is what a person can do when this session cannot go on by itself.
func (h *Held) resuming() string {
	id := oneLine(h.conversation())
	if strings.HasPrefix(id, MadeUp) {
		return fmt.Sprintf("start `ab-%s` again in %s", h.Bindings.runtime, oneLine(h.Cwd))
	}
	how := "--resume " + id
	switch h.Bindings.runtime {
	case "codex":
		how = "resume " + id
	case "opencode":
		how = "--session " + id
	case "agy":
		how = "--conversation " + id
	}
	return fmt.Sprintf("start again in %s to go on with this session, or resume it there with `ab-%s %s`", oneLine(h.Cwd), h.Bindings.runtime, how)
}

// pick takes the session that the start asks for, out of the runtime's.
func (c *Claim) pick(ctx context.Context, runtime Runtime) error {
	sessions, err := runtime.Sessions(ctx)
	if err != nil {
		return err
	}
	if c.Session, err = c.choose(ctx, sessions, runtime); err != nil {
		return err
	}
	if c.Saved, err = c.Start.Take(c.Session, c.Bindings); err != nil {
		return err
	}
	if c.Start.title != "" {
		c.Session.Title = c.Start.title
	}
	return nil
}

// choose locks the first candidate that no launcher has. When all are held, a
// start that asked for one is refused, also with --take-over, which takes a name
// and no conversation; any other start gets a new session.
func (c *Claim) choose(ctx context.Context, sessions []Session, runtime Runtime) (Session, error) {
	candidates, err := c.Start.Candidates(sessions, c.Bindings)
	if err != nil {
		return Session{}, err
	}
	for _, session := range candidates {
		if ok, err := c.Locks.Lock(c.Runtime + ":" + session.ID); ok || err != nil {
			return session, err
		}
	}
	if c.Start.newID != "" {
		return Session{}, errors.New("session already has a launcher")
	}
	if c.Start.resume != "" {
		return Session{}, errors.New("session is already launched (or has a stale launcher lock)")
	}
	session, err := runtime.New(ctx, "")
	if err != nil {
		return Session{}, err
	}
	if ok, err := c.Locks.Lock(c.Runtime + ":" + session.ID); err != nil {
		return Session{}, err
	} else if !ok {
		return Session{}, errors.New("cannot lock new session")
	}
	return session, nil
}
