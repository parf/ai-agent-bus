package opencode

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"

	"github.com/parf/ai-agent-bus/internal/asktext"
	"github.com/parf/ai-agent-bus/internal/launcher"
)

// Ask AI has one fresh session. The launcher serves the panel and
// the server runs the person's tools. The terminal gets neither.
type askRuntime struct {
	*Runtime
	config  launcher.AskConfig
	session string
	ready   chan struct{}
	cursor  int64 // only the event reader advances it

	// Under Runtime.mu, shared between the panel and the event reader.
	connected bool
	current   *question
}

func NewAskRuntime(c launcher.AskConfig) launcher.AskRuntime {
	r := newRuntime(c.Program, c.Dir, nil, c.Env, c.Warn)
	return &askRuntime{Runtime: r, config: c, ready: make(chan struct{})}
}

func (a *askRuntime) Open(ctx context.Context, place launcher.Place) error {
	env, err := serverEnv(a.config.ServerEnv, a.password, a.config.OpenCodeMCP)
	if err != nil {
		return err
	}
	return a.open(ctx, place, env, filepath.Join(a.config.RunDir, "server.log"))
}

func (a *askRuntime) New(ctx context.Context, old string) (launcher.Session, error) {
	s, err := a.Runtime.New(ctx, old)
	if err != nil {
		return s, err
	}
	a.session = s.ID
	watching, stop := context.WithCancel(context.Background())
	a.unwatch = stop
	go a.watch(watching)
	return s, nil
}

func (a *askRuntime) Ready(ctx context.Context) (string, error) {
	select {
	case <-a.ready:
		return a.session, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (a *askRuntime) watch(ctx context.Context) {
	ready := sync.OnceFunc(func() { close(a.ready) })
	a.client.watch(ctx, func() error {
		var rows []message
		if err := a.client.ask(ctx, stopWait, http.MethodGet, of(a.session)+"/message?limit=100", nil, &rows); err != nil {
			return err
		}
		a.apply(func(q *question) outcome { return q.recover(rows) })
		ready()
		return nil
	}, a.observe, func() {
		a.mu.Lock()
		a.connected = false
		a.mu.Unlock()
		a.mark("", launcher.MarkNone)
	})
}

func (a *askRuntime) observe(e event) {
	a.marker(e)
	if e.Data.Session != a.session {
		return
	}
	if seq := e.Durable.Seq; seq != nil {
		if *seq <= a.cursor {
			return
		}
		a.cursor = *seq
	}
	a.apply(func(q *question) outcome { return q.observe(e) })
}

// Detach the finished question before calling the bridge.
func (a *askRuntime) apply(update func(*question) outcome) {
	a.mu.Lock()
	a.connected = true // the stream is subscribed and history is in hand
	q := a.current
	if q == nil {
		a.mu.Unlock()
		return
	}
	result := update(q)
	if result == pending {
		a.mu.Unlock()
		return
	}
	a.current = nil
	a.mu.Unlock()
	if text := q.text.Whole(); result == answered && strings.TrimSpace(text) != "" {
		q.finish(text, nil)
	} else {
		q.finish("", errors.New(asktext.UnknownDelivery))
	}
}

func (a *askRuntime) Ask(ctx context.Context, m launcher.Message, finish func(string, error)) error {
	a.mu.Lock()
	if !a.connected {
		a.mu.Unlock()
		return launcher.ErrReconnecting
	}
	q := &question{id: m.ID, finish: finish}
	a.current = q
	a.mu.Unlock()
	if err := a.client.Prompt(ctx, a.session, m.Text, m.ID); err != nil {
		a.clear(q)
		return err
	}
	return nil
}

func (a *askRuntime) Stop(ctx context.Context, id string) error {
	a.mu.Lock()
	q := a.current
	if q == nil || q.id != id {
		a.mu.Unlock()
		return errors.New("The question is no longer active.")
	}
	if !q.started {
		a.mu.Unlock()
		return errors.New("The question is still queued in the OpenCode session.")
	}
	a.mu.Unlock()
	if err := a.client.Interrupt(ctx, a.session); err != nil {
		return err
	}
	a.clear(q)
	return nil
}

func (a *askRuntime) clear(q *question) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current == q {
		a.current = nil
	}
}

func (a *askRuntime) Compact(ctx context.Context) error {
	return a.client.ask(ctx, stopWait, http.MethodPost, of(a.session)+"/compact", struct{}{}, nil)
}
