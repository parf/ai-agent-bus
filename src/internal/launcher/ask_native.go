package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/asktext"
)

// AskConfig is the runner's checked start. Program includes the interpreter
// when there is one. Env is for the terminal, ServerEnv for the server only.
// CodexArgs go on the App Server command, OpenCodeMCP under mcp.servers.
type AskConfig struct {
	client                             []string
	hasAdmin                           bool
	Program, Env, ServerEnv, CodexArgs []string
	OpenCodeMCP                        map[string]any
	Dir, RunDir                        string
	Warn                               func(string)
}

// AskRuntime uses Open, New, Command, Down and Close as in an ordinary start.
// Open gets Place.State and Rebind but no session file or connector. Command
// gets non-nil empty settings. Ready waits for the terminal's conversation
// (20s context) and returns its real id. Ask returns once delivery completes
// and calls finish once on a whole answer or failure, possibly asynchronously.
// Stop is called only after Ask returns and only for the pending question.
type AskRuntime interface {
	Runtime
	Ready(ctx context.Context) (string, error)
	Ask(ctx context.Context, question Message, finish func(answer string, err error)) error
	Stop(ctx context.Context, id string) error
	Compact(ctx context.Context) error
}

// AskNative runs an Ask AI start instead of an ordinary launcher start.
// Call from the runtime's Main when Asked() is true.
func AskNative(runtime string, makeRuntime func(AskConfig) AskRuntime) int {
	f := NewForeground()
	defer f.Close()
	code, err := f.askNative(runtime, makeRuntime)
	if err != nil {
		f.Fail(err.Error())
	}
	return code
}

func (f *Foreground) askNative(kind string, makeRuntime func(AskConfig) AskRuntime) (int, error) {
	c, a, err := askStart(f.ctx, kind, f.Warn)
	if err != nil {
		return 1, err
	}
	defer c.Owner.Close()
	defer c.Locks.Close()
	conn, err := net.Dial("unix", os.Getenv(bridgeKey))
	if err != nil {
		return 1, err
	}
	defer conn.Close()
	out := json.NewEncoder(conn)
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	if a.signInRequired(ctx, kind) {
		login := "codex login"
		if kind == "opencode" {
			login = "opencode auth login"
		}
		text := "Sign in to " + called(kind) + " with `" + login + "` once on your runner host, then select Start or Start again in the Ask AI panel."
		out.Encode(askai.Packet{Kind: "unavailable", Text: text, Login: askai.SignInRequired})
		return 1, errors.New(text)
	}
	// Presence only. No session token, file, inbox, or connector.
	c.Session.Title = "Ask AI"
	n := Named{Base: c.Explicit, Addr: c.Addr}
	if err := c.claim(ctx, &n, c.Explicit, nil); err != nil {
		return 1, err
	}
	a.RunDir, err = NewRun(c.Runs, kind)
	if err != nil {
		return 1, err
	}
	defer os.RemoveAll(a.RunDir)
	a.admin(ctx, c)
	a.nativeTools()
	tab := OpenTab(kind, c.Cwd, os.Getenv("HOME"), f.tty.out >= 0, os.Getenv, func(text string) { f.put(os.Stdout, text) })
	defer tab.Close()
	tab.Bus(n.Name)
	label := "Ask AI · " + called(kind)
	tab.Label(&label)
	a.Env = append(a.Env, tab.Env()...)
	r := makeRuntime(a)
	defer r.Close()
	var mu sync.Mutex
	bound := ""
	bind := func(id string) error {
		mu.Lock()
		defer mu.Unlock()
		if id == "" || strings.HasPrefix(id, MadeUp) {
			return errors.New("missing Ask AI conversation")
		}
		if bound == id {
			return nil
		}
		if ok, err := c.Locks.Lock(kind + ":" + id); err != nil {
			return err
		} else if !ok {
			return errors.New("Ask AI conversation is already open")
		}
		if err := c.Bindings.Save(id, Binding{"Ask AI", "Ask AI"}); err != nil {
			return err
		}
		bound = id
		return nil
	}
	if err := r.Open(ctx, Place{State: tab.State, Rebind: bind}); err != nil {
		return 1, err
	}
	session, err := r.New(ctx, "")
	if err != nil {
		return 1, err
	}
	if !strings.HasPrefix(session.ID, MadeUp) {
		if err := bind(session.ID); err != nil {
			return 1, err
		}
	}
	cmd, err := r.Command(session, []string{}, true)
	if err != nil {
		return 1, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		waiting, stop := context.WithTimeout(ctx, 20*time.Second)
		id, err := r.Ready(waiting)
		stop()
		if err == nil {
			err = bind(id)
		}
		if err != nil {
			why := "Ask AI found no Codex session within 20 seconds."
			if kind == "opencode" {
				why = "Ask AI could not follow the OpenCode session within 20 seconds."
			}
			out.Encode(askai.Packet{Kind: "unavailable", Text: why})
			return
		}
		if out.Encode(askai.Packet{Kind: "ready", ID: id}) == nil {
			serveNative(ctx, conn, out, r)
		}
	}()
	tab.Again()
	ran := f.program(cmd, ended, r.Down(), cancel)
	cancel()
	conn.Close()
	<-ended
	if ran.err != nil {
		return 1, ran.err
	}
	if ran.code < 0 {
		return int(f.code.Load()), nil
	}
	return ran.code, nil
}

// ErrReconnecting is safe to show before any attempt at delivery.
var ErrReconnecting = errors.New("OpenCode's native event stream is reconnecting. Try again when the session is ready.")

var questionID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// The runner can ask for a stop before delivery returns. Wait for delivery,
// then interrupt only the same, still pending request within its deadline.
func serveNative(parent context.Context, conn net.Conn, out *json.Encoder, r AskRuntime) {
	ctx, cancel := context.WithCancel(parent)
	var tasks sync.WaitGroup
	defer tasks.Wait()
	defer cancel()
	var lock sync.Mutex
	var pending string
	var delivered chan struct{}
	send := func(p askai.Packet) {
		if out.Encode(p) != nil {
			conn.Close()
		}
	}
	finish := func(p askai.Packet) {
		lock.Lock()
		defer lock.Unlock()
		if p.ID == pending {
			pending = ""
			send(p)
		}
	}
	in := json.NewDecoder(conn)
	for {
		var p askai.Packet
		if in.Decode(&p) != nil || !questionID.MatchString(p.ID) {
			return
		}
		switch p.Kind {
		case "compact":
			tasks.Go(func() {
				reply := askai.Packet{Kind: "compact-result", ID: p.ID}
				if r.Compact(ctx) != nil {
					reply.Text = "The selected Ask AI session could not compact its current conversation."
				}
				lock.Lock()
				defer lock.Unlock()
				send(reply)
			})
		case "stop":
			sent := delivered
			until := time.Now().Add(2500 * time.Millisecond)
			tasks.Go(func() {
				stop, end := context.WithDeadline(ctx, until)
				defer end()
				select {
				case <-sent:
				case <-stop.Done():
					return
				}
				lock.Lock()
				same := pending == p.ID
				lock.Unlock()
				if same && stop.Err() == nil && r.Stop(stop, p.ID) == nil {
					finish(askai.Packet{Kind: "failed", ID: p.ID, Text: "The question was stopped."})
				}
			})
		case "prompt":
			lock.Lock()
			if pending != "" {
				send(askai.Packet{Kind: "failed", ID: p.ID, Text: "The selected Ask AI session is still processing the previous question."})
				lock.Unlock()
				continue
			}
			pending = p.ID
			lock.Unlock()
			sent := make(chan struct{})
			delivered = sent
			tasks.Go(func() {
				defer close(sent)
				done := func(answer string, err error) {
					reply := askai.Packet{Kind: "answer", ID: p.ID, Text: asktext.Bound(answer)}
					if err != nil || strings.TrimSpace(answer) == "" {
						reply.Kind, reply.Text = "failed", asktext.UnknownDelivery
						if errors.Is(err, ErrReconnecting) {
							reply.Text = ErrReconnecting.Error()
						}
					}
					finish(reply)
				}
				question := Message{ID: p.ID, Text: "Ask AI instructions: " + askInstructions + " " + postHint + "\n\n" + p.Text}
				if err := r.Ask(ctx, question, done); err != nil {
					done("", err)
				}
			})
		default:
			return
		}
	}
}
