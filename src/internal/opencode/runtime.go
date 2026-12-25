package opencode

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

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
	program, dir string
	args         []string // the person's own, with "--" and the first prompt
	env, tools   []string
	password     string
	server       *runtimeserver.Server
	client       *Client
}

// NewRuntime is for one start in dir. program is OpenCode's; args are Args.Rest
// and the first prompt behind "--"; tools is the command of the session's bus
// tools. env is the person's, of which the launcher's own settings are left out.
func NewRuntime(program, dir string, args, env, tools []string) *Runtime {
	env = slices.DeleteFunc(slices.Clone(env), func(set string) bool {
		return strings.HasPrefix(set, "AGENT_BUS_") || strings.HasPrefix(set, "AB_TAB_TITLE=")
	})
	return &Runtime{program: program, dir: dir, args: args, env: append(env, "PWD="+dir), tools: tools, password: rand.Text()}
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
	env, err := ServerEnv(r.env, place.Settings, r.password, r.tools)
	if err != nil {
		return err
	}
	server, err := runtimeserver.Start(ctx, runtimeserver.Options{Name: "OpenCode server", Command: Serve(r.program), Env: env, Dir: r.dir, Log: log, Prefix: Prefix, Scheme: Scheme})
	if err != nil {
		return err
	}
	client := New(server.URL, r.password, server.Check)
	if err := client.Ready(ctx); err != nil {
		return server.Failed(err)
	}
	r.server, r.client = server, client
	return nil
}

func (r *Runtime) Sessions(ctx context.Context) ([]launcher.Session, error) {
	list, err := r.client.Sessions(ctx, r.dir)
	var out []launcher.Session
	for _, s := range list {
		out = append(out, launcher.Session{ID: s.ID, Title: s.Title})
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
	return launcher.Session{ID: s.ID, Title: s.Title}, err
}

func (r *Runtime) Command(session launcher.Session, settings []string, first bool) (*exec.Cmd, error) {
	args := r.args
	if !first {
		var err error
		if args, err = arity.WithoutPrompt(args); err != nil {
			return nil, err
		}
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

// Tools belong to the server, which goes on after a reset.
func (r *Runtime) Tools() launcher.Tools { return launcher.ToolsServe }

func (r *Runtime) Down() <-chan struct{} { return r.server.Done() }

func (r *Runtime) Close() error {
	if r.server != nil {
		r.server.Stop()
	}
	return nil
}
