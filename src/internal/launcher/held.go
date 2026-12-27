package launcher

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// ErrNoBus is FindBus's error on a machine without a bus: the environment names none
// and has no token for one, and no socket is where one would be. Only then may a
// session start without a bus. A socket that nobody serves or that is
// not to be trusted is another error. A bus that was stopped cleanly took its own away.
var ErrNoBus = errors.New("the bus is not configured")

// FindBus is the address that a launcher with this environment uses: the one it
// names, or else the socket that agent-bus finds. An error says where it looked,
// and why a socket there is not used: its directory may be open to others.
func FindBus(getenv func(string) string) (string, error) {
	if addr := getenv("AGENT_BUS_ADDR"); addr != "" {
		return addr, nil
	}
	token := getenv("AGENT_BUS_TOKEN") != ""
	addr, err := api.DiscoverClientSocketIn(getenv, token)
	if err != nil && !token && errors.Is(err, api.ErrNoSocket) {
		return "", fmt.Errorf("%w: %w", ErrNoBus, err)
	} else if err != nil {
		return "", err
	}
	return addr, nil
}

// NewRun makes a launcher's private directory under runs and marks it as this
// launcher's. The caller removes it at the end.
func NewRun(runs, runtime string) (string, error) {
	if err := os.MkdirAll(runs, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(runs, 0o700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(runs, runtime+"-")
	if err != nil {
		return "", err
	}
	if err := MarkRun(dir); err != nil {
		return "", errors.Join(err, os.RemoveAll(dir))
	}
	return dir, nil
}

// letGoWait is how long the answer to a take-over waits for the old session's
// faces to stop reading. It and what comes before fit in takeOverWait.
const letGoWait = 1500 * time.Millisecond

// Held is a session that has its name, on its launcher's side: it writes the
// session's file, and gives the name to another launcher that takes it over.
type Held struct {
	Owner    *busclient.Client // the person's own
	Self     *busclient.Client // speaks as the session, once it has its name
	Locks    *Locks
	Bindings Bindings
	Session  string                   // the conversation's ID; under mu once Hold was called
	Base     string                   // what its name was made from
	Label    string                   // Named.Label, which is locked
	Start    *Claim                   // for a rename; its Explicit forbids one
	Titles   *titles                  // of a runtime whose conversations have some, or nil
	Renamed  func(name, label string) // called after a rename; may be nil; must not call back
	AskAI    bool
	Dir      string                                                 // the run directory
	Warn     func(line string)                                      // one line for the person
	Cwd      string                                                 // where the session works
	Lost     func()                                                 // called once, when the name has gone; must not call back
	New      func(ctx context.Context, old string) (Session, error) // Runtime.New
	Fresh    func()                                                 // called when what the program last reported no longer holds; must not call back
	Tools    Tools                                                  // Runtime.Tools
	Mover    Mover                                                  // the runtime, when a reset can change its account; or nil
	Account  func(number int)                                       // shows the account in the tab
	NoReset  error                                                  // why the session cannot be reset, or nil

	Give    func(ctx context.Context, session string, m Message) error // Runtime.Deliver
	Answers time.Duration                                              // Answering's, or 0

	hand, giving chan struct{} // see hands
	handMade     sync.Once
	deliveries

	mu     sync.Mutex // one change of the session at a time
	giveUp context.CancelFunc
	resets
	name  string
	env   map[string]string
	forks map[string]*forked // by name
	runs  chan struct{}      // closed by exited; a new one for each run
	ended chan struct{}      // closed by End
	made  sync.Once
	end   sync.Once
}

// Format keeps the session's token and its launcher's key out of every text.
func (h *Held) Format(f fmt.State, _ rune) { fmt.Fprintf(f, "session(%s)", h.Dir) }

func (h *Held) over() chan struct{} {
	h.made.Do(func() { h.ended = make(chan struct{}) })
	return h.ended
}

// Hold writes the session's file, from which on the session can be reached. After
// End it refuses.
func (h *Held) Hold(name string, env map[string]string) error {
	h.mu.Lock() // the control address may answer already
	defer h.mu.Unlock()
	if h.ending() {
		return errors.New("this launcher is ending")
	}
	h.name, h.env = name, maps.Clone(env)
	return WriteSession(h.File(), h.env)
}

// known is the session's name now.
func (h *Held) known() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.name
}

// File is the session's own file.
func (h *Held) File() string { return filepath.Join(h.Dir, "bus-env.json") }

// told are the entries of a session's file that its runtime's environment has too, for
// every program in it to read. Whatever is not named here stays in the file, as the
// launcher's own secrets do.
var told = []string{
	"AGENT_BUS_ADDR", "AGENT_BUS_BIGFILE_DIR", "AGENT_BUS_CONTROL_ADDR", "AGENT_BUS_CWD", "AGENT_BUS_DESCR", lightRelease, "AGENT_BUS_LOST",
	"AGENT_BUS_MCP_ENTRY", "AGENT_BUS_NAME", "AGENT_BUS_PUSH", "AGENT_BUS_RESET_ACCOUNT", "AGENT_BUS_RUNTIME", "AGENT_BUS_SESSION_FILE",
	"AGENT_BUS_SESSION_ID", "AGENT_BUS_TAB_LABEL", "AGENT_BUS_TAKEOVER", "AGENT_BUS_TLS_FINGERPRINT",
}

// ownShell are the runtimes whose shell has their own environment. The session's token
// is in it: a program with a client library reads no file. The shell of the others is
// their server's, which knows only where the file is.
var ownShell = []string{"claude", "agy"}

// settings is what Claude's own environment says of the session. agent-bus in its
// shell wants the address there as well as in the file.
func (h *Held) settings() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for name, value := range h.env {
		if slices.Contains(told, name) || name == "AGENT_BUS_TOKEN" && slices.Contains(ownShell, h.Bindings.runtime) {
			out = append(out, name+"="+value)
			if name == "AGENT_BUS_TOKEN" {
				out = append(out, busclient.TokenBusKey+"="+busclient.TokenBus(value, h.env["AGENT_BUS_ADDR"]))
			}
		}
	}
	slices.Sort(out)
	return out
}

// End refuses every later request, and waits for one that is under way: it does
// not leave a name between two sessions.
func (h *Held) End() {
	h.end.Do(func() { close(h.over()) })
	h.mu.Lock()
	h.mu.Unlock()
	h.rest(context.Background(), handWait)
}

func (h *Held) ending() bool {
	select {
	case <-h.over():
		return true
	default:
		return false
	}
}

// pass is Locks.Pass, but for a test.
var pass = (*Locks).Pass

// HandOver is the old launcher's half of a take-over: it passes the lock on name
// to the launcher that waits for it, and has the session stop reading. Whatever
// can refuse comes before the lock is passed; nothing takes the name back after.
func (h *Held) HandOver(name string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.AskAI:
		return "", errors.New("an Ask AI session keeps its name; end it from Ask AI")
	case h.ending():
		return "", errors.New("the session that holds it is ending; try again")
	case h.busy():
		return "", errors.New("a reset of the session that holds it is under way; try again")
	case startTime(os.Getpid()) == "":
		return "", errors.New("a running session cannot be told to let go on this system; end it first")
	}
	// Asked now and not before the wait for h.mu: the asker may have given up.
	nobody := errors.New("the session asked does not hold it any more, or nobody waits for it")
	fork := h.forks[name]
	if name != h.name && fork == nil || !h.Locks.Holds(nameLock(name)) {
		return "", nobody
	}
	if pid, err := h.Locks.Holder(offerLock(name)); err != nil {
		return "", err
	} else if pid == 0 {
		return "", nobody
	}
	lose := h.lose
	if fork != nil {
		lose = func() (func() error, error) { return h.loseTo(fork.key, fork.file, name, &fork.env) }
	}
	undo, err := lose()
	to := 0
	if err == nil {
		to, err = pass(h.Locks, nameLock(name), offerLock(name))
	}
	if to == 0 {
		if err == nil {
			err = errors.New("nobody waits for it any more")
		}
		return "", errors.Join(err, undo())
	}
	// The pid decides, also beside an error: the name is the other's now. First the
	// faces, since a line for a terminal that stands still can wait for ever.
	letGo(h.Dir, name, syscall.Kill)
	if err != nil {
		h.Warn(fmt.Sprintf("a file of %s's lock could not be removed: %v", name, err))
	}
	if fork != nil {
		delete(h.forks, name)
		h.Warn(Good(name + ", a fork of this session, was taken over by another session (--take-over)"))
	} else {
		h.Warn(h.takenOver())
		h.Lost()
	}
	h.unread(context.Background(), name, letGoWait)
	return name + " is passed on", nil
}

func (h *Held) takenOver() string {
	return h.name + " was taken over by another session (--take-over); this one no longer receives under that name"
}

// lose says in the session's files that its name is gone: first in the binding,
// or this conversation, resumed under another name, would drop the new session's
// record; then in the file that every later face of it reads.
func (h *Held) lose() (undo func() error, err error) {
	return h.loseTo(h.Session, h.File(), h.name, &h.env)
}

func (h *Held) loseTo(id, file, name string, env *map[string]string) (undo func() error, err error) {
	undo = func() error { return nil }
	bound, err := h.Bindings.Saved(id)
	if err != nil {
		return undo, err
	}
	before := *env
	undo = func() error {
		*env = before
		err := WriteSession(file, before)
		if bound != nil && bound.Name == name {
			err = errors.Join(err, h.Bindings.Save(id, *bound))
		}
		return err
	}
	if bound != nil && bound.Name == name {
		if err := h.Bindings.Forget(id); err != nil {
			return undo, err
		}
	}
	*env = maps.Clone(before)
	(*env)["AGENT_BUS_LOST"] = "1"
	delete(*env, "AGENT_BUS_TAKEOVER")
	return undo, WriteSession(file, *env)
}

// unread waits until nobody reads name, but not for long: the new session reads
// it either way, and asks again. It says whether they have stopped, or the bus did not tell.
func (h *Held) unread(ctx context.Context, name string, wait time.Duration) bool {
	gone, err := h.surelyUnread(ctx, name, wait)
	return gone || err != nil
}

// surelyUnread is unread that gives the bus's error.
func (h *Held) surelyUnread(ctx context.Context, name string, wait time.Duration) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		records, err := h.Owner.Records(ctx, protocol.KindAgent, "")
		r := find(records, name)
		if ctx.Err() != nil {
			return false, nil
		} else if err != nil {
			return false, err
		}
		if r == nil || r.Readers == nil || *r.Readers == 0 {
			return true, nil
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-h.over():
			return false, nil
		case <-ctx.Done():
			return false, nil
		}
	}
}
