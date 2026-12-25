package agy

import (
	"context"
	"crypto/rand"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

// Runtime is agy as a launcher.Runtime. agy tells a new conversation's ID only
// to the first turn's own shell, so the session has a made-up one until Bind.
type Runtime struct {
	Program string
	Start   *Start
	Prompt  []string // the person's, from "--" on
	Env     []string // agy's, from Start.Env
	Home    string   // where agy's own files are
	Binds   string   // the shell command that the first turn runs, see Bind
	// Own says whether a saved conversation belongs to the name of this start.
	// agy's list is of every directory.
	Own  func(id string) (bool, error)
	Warn func(line string)

	rebind   func(id string) error // Place.Rebind
	bindWait time.Duration         // a minute, unless a test says otherwise
	made     string                // the made-up ID
	inbox    Inbox

	binding sync.Mutex // one Bind at a time
	mu      sync.Mutex
	unbound *time.Timer // says that no Bind has come
	asked   bool        // for a new conversation, which has not told of itself yet
	makes   string      // the conversation that was then made
	called  called
}

var _ launcher.Binder = (*Runtime)(nil)

// Open installs the plugin before agy starts, and finds the model of --3p.
func (r *Runtime) Open(ctx context.Context, place launcher.Place) (err error) {
	r.inbox.Program, r.inbox.Env, r.inbox.Warn = r.Program, slices.Clone(r.Env), r.Warn
	r.rebind = place.Rebind
	for _, set := range place.Settings {
		if file, ok := strings.CutPrefix(set, "AGENT_BUS_SESSION_FILE="); ok {
			r.inbox.Dir = filepath.Dir(file)
		}
		if name, _, _ := strings.Cut(set, "="); strings.EqualFold(name, "NO_PROXY") {
			r.inbox.Env = append(r.inbox.Env, set) // agy's command would take the message and the key to the proxy
		}
	}
	if r.inbox.Dir == "" {
		return errors.New("no place for the session's file") // a mistake of the launcher's
	}
	if r.Start.ThirdParty {
		if r.Start.Model, err = Sonnet(ctx, r.Program, r.Env); err != nil {
			return err
		}
		r.Warn(launcher.Good("3p model: " + r.Start.Model))
	}
	changed, err := Install(r.Home)
	if changed && err == nil {
		r.Warn(launcher.Good("installed the agent-bus plugin for agy"))
	}
	return err
}

// Sessions are without their titles: the session's name is made from its
// directory, and a title would give it another one at each resume.
func (r *Runtime) Sessions(ctx context.Context) (own []launcher.Session, err error) {
	if r.Start.Resume != "" { // it need not be in the list
		return []launcher.Session{{ID: r.Start.Resume}}, nil
	}
	if r.Start.Continue || r.Start.Fresh {
		return nil, nil // with --continue agy picks it, and Bind tells which
	}
	for _, c := range Conversations(ctx, r.Program, r.Env, r.Warn) {
		if ok, err := r.Own(c.ID); err != nil {
			return nil, err
		} else if ok {
			own = append(own, launcher.Session{ID: c.ID})
		}
	}
	return own, ctx.Err()
}

var errReset = errors.New("ab-agy does not reset a session yet; end it and start it again with --fresh")

func (r *Runtime) New(_ context.Context, old string) (launcher.Session, error) {
	if old != "" {
		return launcher.Session{}, errReset
	}
	r.made = launcher.MadeUp + strings.ToLower(rand.Text())
	return launcher.Session{ID: r.made}, nil
}

// NoReset is why a session of agy is not reset.
func (r *Runtime) NoReset() error { return errReset }

// Command has the first turn of every start bind: agy has another server each time.
// Without settings it is only a question whether there can be another start.
func (r *Runtime) Command(session launcher.Session, settings []string, first bool) (*exec.Cmd, error) {
	id := session.ID
	if id == r.made {
		id = ""
	}
	args := r.Start.Args(id, r.Binds, !first)
	if first {
		args = append(args, r.Prompt...)
	}
	cmd := exec.Command(r.Program, args...)
	cmd.Env = slices.Concat(r.Env, settings, []string{"AGENT_BUS_FACE=light-agy"}) // see Install
	if settings == nil {
		return cmd, nil
	}
	r.inbox.Unbind() // the last start's server has gone
	r.isBound()
	r.mu.Lock()
	r.asked = id == "" && !(first && r.Start.Continue)
	r.unbound = time.AfterFunc(or(r.bindWait, time.Minute), func() {
		r.Warn("agy has not connected to the bus: its first turn has not run the bind command yet, and until then no message arrives")
	})
	r.mu.Unlock()
	return cmd, nil
}

// Bind takes what agy's first turn says of itself, see Bind. When another
// launcher has that conversation, messages go where they went before.
func (r *Runtime) Bind(sent []byte) (string, error) {
	b, err := ReadBound(sent)
	if err != nil {
		return "", err
	}
	r.binding.Lock()
	defer r.binding.Unlock()
	if err := r.rebind(b.Conversation); err != nil {
		return "", err
	}
	r.inbox.Bind(b)
	r.isBound()
	r.mu.Lock()
	if r.asked {
		r.asked, r.makes = false, b.Conversation
	}
	r.mu.Unlock()
	return "bound to conversation " + b.Conversation, nil
}

// isBound ends the wait for a first Bind.
func (r *Runtime) isBound() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.unbound != nil {
		r.unbound.Stop()
	}
}

// Deliver has nowhere to put a message before Bind, nor when the launcher means
// another conversation than agy's last Bind did.
func (r *Runtime) Deliver(ctx context.Context, session string, m launcher.Message) error {
	if r.inbox.conversation() != session {
		return ErrNotNow
	}
	return r.inbox.Deliver(ctx, m.ID, "Message from "+m.From, m.Text)
}

func (r *Runtime) Tools() launcher.Tools { return launcher.ToolsEnd }

func (r *Runtime) Down() <-chan struct{} { return nil }

func (r *Runtime) Close() error {
	r.isBound()
	return nil
}
