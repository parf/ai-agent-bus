package opencode

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher"
	"github.com/parf/ai-agent-bus/internal/runtimeserver"
)

// What OpenCode's interactive options take: ARITY.opencode in
// src/launchers/restart.ts.
var arity = launcher.Arity{
	Prompt: strings.Fields("--prompt -p -cp"),
	One:    strings.Fields("--server -s --session -m --model --agent --port --hostname --log-level"),
	None:   strings.Fields("--standalone --auto -c --continue --print-logs"),
}

// Runtime is OpenCode as a launcher.Runtime: a server with the conversations,
// and a terminal program that is its client.
type Runtime struct {
	program  []string
	dir      string
	args     []string // the person's own, with "--" and the first prompt
	env      []string
	password string
	server   *runtimeserver.Server
	client   *Client
	unwatch  context.CancelFunc
	warn     func(string)
	slow     time.Duration // after this long a start says what it waits for
	late     *time.Timer   // that says it

	mu    sync.Mutex
	id    string // the conversation in the terminal program
	asks  bool   // it waits for the person, for all we know
	state func(mark string)
}

// NewRuntime is for one start in dir. program is OpenCode's; args are Args.Rest
// and the first prompt behind "--". env is the person's, of which the launcher's own settings are left out, and
// warn says one line to them.
func NewRuntime(program, dir string, args, env []string, warn func(string)) *Runtime {
	return newRuntime([]string{program}, dir, args, personal(env, dir), warn)
}

func newRuntime(program []string, dir string, args, env []string, warn func(string)) *Runtime {
	return &Runtime{program: program, dir: dir, args: args, env: env, password: rand.Text(), warn: warn, slow: 5 * time.Second}
}

func (r *Runtime) Open(ctx context.Context, place launcher.Place) error {
	log := ""
	for _, set := range place.Settings {
		if file, ok := strings.CutPrefix(set, "AGENT_BUS_SESSION_FILE="); ok {
			log = filepath.Join(filepath.Dir(file), "server.log")
		}
	}
	if log == "" {
		return errors.New("no place for the session's file") // a mistake of the launcher's
	}
	env, err := ServerEnv(r.env, place.Settings, r.password, []string{place.Tools, "connector"})
	if err != nil {
		return err
	}
	if err := r.open(ctx, place, env, log); err != nil {
		return err
	}
	watching, stop := context.WithCancel(context.Background())
	r.unwatch = stop
	go r.client.watch(watching, nil, r.marker, func() { r.mark("", launcher.MarkNone) })
	return nil
}

func (r *Runtime) marker(e event) {
	if mark, changes := marker(e.Type); changes && e.Data.Session != "" {
		r.mark(e.Data.Session, mark)
	}
}

func (r *Runtime) open(ctx context.Context, place launcher.Place, env []string, log string) error {
	r.saySlow(ctx)
	defer r.late.Stop()
	server, err := runtimeserver.Start(ctx, runtimeserver.Options{Name: "OpenCode server", Command: Serve(r.program), Env: env, Dir: r.dir, Log: log, Prefix: Prefix, Scheme: Scheme})
	if err != nil {
		return err
	}
	client := New(server.URL, r.password, orEnded(server.Check, server.Done()))
	if err := client.Ready(ctx); err != nil {
		r.late.Stop() // Failed takes a moment
		return server.Failed(err)
	}
	r.server, r.client, r.state = server, client, place.State
	return nil
}

// saySlow says what a slow start waits for, unless ctx has ended.
func (r *Runtime) saySlow(ctx context.Context) {
	r.late = time.AfterFunc(r.slow, func() {
		if ctx.Err() == nil {
			r.warn("OpenCode's server is slow to start; still waiting for it, for a minute or so at most. Ctrl-C stops the start")
		}
	})
}

// orEnded is check for a server that closes done. While one ends, its port has no owner
// for a moment, and check would take it for a stranger's.
func orEnded(check func() error, done <-chan struct{}) func() error {
	return func() error {
		err := check()
		if err != nil {
			select {
			case <-done:
				return check()
			case <-time.After(time.Second):
			}
		}
		return err
	}
}

// mark is for the conversation session, or with "" for whichever runs.
func (r *Runtime) mark(session, mark string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if session == "" || session == r.id {
		r.asks = mark == launcher.MarkAsk
		r.state(mark)
	}
}

// begins: the conversation id gets a terminal program. After a crash of the last one
// the launcher has cleared the marker, and the server's question still waits.
func (r *Runtime) begins(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.asks = r.asks && id == r.id; r.asks {
		r.state(launcher.MarkAsk)
	}
	r.id = id
}

func (r *Runtime) Sessions(ctx context.Context) ([]launcher.Session, error) {
	list, err := r.client.Sessions(ctx, r.dir)
	var out []launcher.Session
	for _, s := range list {
		out = append(out, launcher.Session{ID: s.ID, Title: given(s.Title)})
	}
	return out, err
}

// New stops the turn of the old conversation first: it runs in the server, and
// would go on.
func (r *Runtime) New(ctx context.Context, old string) (launcher.Session, error) {
	if old != "" {
		if err := r.client.Interrupt(ctx, old); err != nil {
			return launcher.Session{}, err
		}
	}
	s, err := r.client.NewSession(ctx)
	return launcher.Session{ID: s.ID, Title: given(s.Title)}, err
}

func (r *Runtime) Command(session launcher.Session, settings []string, first bool) (*exec.Cmd, error) {
	args := r.args
	if !first {
		var unsure error
		if args, unsure = arity.WithoutPrompt(args); unsure != nil && settings == nil {
			return nil, unsure
		}
	}
	if settings != nil { // it is started, and not only asked for
		r.begins(session.ID)
	}
	command := Terminal(r.program, r.server.URL, session.ID, args)
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir, cmd.Env = r.dir, TerminalEnv(slices.Concat(r.env, settings), r.password)
	return cmd, nil
}

// Deliver may be told to come again whenever OpenCode did not say no: Prompt
// adds nothing the second time.
func (r *Runtime) Deliver(ctx context.Context, session string, m launcher.Message) error {
	err := r.client.Prompt(ctx, session, m.Text, m.ID)
	var no *Refused
	switch {
	case err == nil:
		return nil
	case !errors.As(err, &no):
		return fmt.Errorf("%w: %w", launcher.ErrNotNow, err)
	case no.conflict == "msg_"+m.ID:
		return nil // the conversation before a reset has it
	}
	return err
}

var _ launcher.Titled = (*Runtime)(nil)

// madeUp is what some versions of OpenCode call a conversation that has no title.
var madeUp = regexp.MustCompile(`^(New|Child) session - \d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$`)

func given(title string) string {
	if madeUp.MatchString(title) {
		return ""
	}
	return title
}

// Title is the person's, or the one that OpenCode takes from their first words.
func (r *Runtime) Title(ctx context.Context, conversation string) (string, error) {
	title, err := r.client.Title(ctx, conversation)
	return given(title), soon(err)
}

func (r *Runtime) SetTitle(ctx context.Context, conversation, title string) error {
	return soon(r.client.SetTitle(ctx, conversation, title))
}

// soon has everything asked again but what OpenCode has refused.
func soon(err error) error {
	var no *Refused
	if err == nil || errors.As(err, &no) {
		return err
	}
	return fmt.Errorf("%w: %w", launcher.ErrNotNow, err)
}

// StartTools is a launcher.ToolStarter's: OpenCode itself leaves them ended.
func (r *Runtime) StartTools(ctx context.Context) error { return r.client.Reconnect(ctx, toolsName) }

var _ launcher.ToolStarter = (*Runtime)(nil)

// Tools belong to the server, which goes on after a reset.
func (r *Runtime) Tools() launcher.Tools { return launcher.ToolsServe }

func (r *Runtime) Down() <-chan struct{} { return r.server.Done() }

func (r *Runtime) Close() error {
	if r.unwatch != nil {
		r.unwatch()
	}
	if r.server != nil {
		r.server.Stop()
	}
	return nil
}
