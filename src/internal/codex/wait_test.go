package codex

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/net/websocket"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

// one is a listener with one connection.
type one struct {
	conn chan net.Conn
	done chan struct{}
}

func (o one) Accept() (net.Conn, error) {
	select {
	case c := <-o.conn:
		return c, nil
	case <-o.done:
		return nil, net.ErrClosed
	}
}
func (o one) Close() error   { return nil }
func (o one) Addr() net.Addr { return &net.UnixAddr{} }

// slow is a server on a faked clock: takes says how long it needs for an answer, less
// than 0 for never. ends closes its side.
func slow(t *testing.T, takes func(method string) time.Duration) (r *Runtime, ends func(), err error) {
	ours, its := net.Pipe()
	l := one{make(chan net.Conn, 1), make(chan struct{})}
	l.conn <- its
	t.Cleanup(func() { its.Close(); close(l.done) })
	go http.Serve(l, websocket.Server{Handler: func(ws *websocket.Conn) {
		for d := json.NewDecoder(ws); ; {
			var m struct {
				ID     int
				Method string
			}
			if d.Decode(&m) != nil {
				return
			}
			if wait := takes(m.Method); m.ID > 0 && wait >= 0 {
				time.AfterFunc(wait, func() { ws.Write(yes(m.ID)) })
			}
		}
	}})
	r = &Runtime{dir: "/w", id: "x", watched: true, status: "idle", woken: make(chan struct{}, 1), open: map[string]bool{}}
	r.client, err = greet(t.Context(), ours, func(string, json.RawMessage) {})
	if err == nil {
		t.Cleanup(r.client.Close)
	}
	return r, func() { its.Close() }, err
}

// What ends a start, or gives a message up, waits at least as long as the launcher
// before this one: 30 seconds for an answer, and a minute for what is read of the disk.
func TestASlowCodex(t *testing.T) {
	message := launcher.Message{ID: "m", Text: "one"}
	ask := map[string]func(ctx context.Context, r *Runtime) error{
		"thread/list":       func(ctx context.Context, r *Runtime) error { _, err := r.Sessions(ctx); return err },
		"thread/turns/list": func(ctx context.Context, r *Runtime) error { return r.look(ctx, "x") },
		"turn/start":        func(ctx context.Context, r *Runtime) error { return r.Deliver(ctx, "x", message) },
	}
	for method, late := range map[string]time.Duration{"initialize": 25 * time.Second, "thread/list": 25 * time.Second, "thread/turns/list": 55 * time.Second, "turn/start": 25 * time.Second} {
		for _, never := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				began := time.Now()
				r, _, err := slow(t, func(asked string) time.Duration {
					switch {
					case asked != method:
						return 0
					case never:
						return -1
					}
					return late
				})
				if err == nil && ask[method] != nil {
					err = ask[method](t.Context(), r)
				}
				if took := time.Since(began); never != errors.Is(err, errNoAnswer) || !never && err != nil || took < late || took > late+5*time.Second {
					t.Errorf("%s, never %v: %v after %s", method, never, err, took)
				}
			})
		}
	}
}

func TestADeadCodexIsNotWaitedFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, ends, err := slow(t, func(method string) time.Duration {
			if method == "initialize" {
				return 0
			}
			return -1
		})
		if err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		time.AfterFunc(3*time.Second, ends)
		if _, err := r.Sessions(t.Context()); err == nil || time.Since(began) != 3*time.Second {
			t.Errorf("%v after %s", err, time.Since(began))
		}
	})
}

// A session's end does not wait any longer for a message than it did when ten seconds
// were the limit for every answer.
func TestAnAnswerAtTheEnd(t *testing.T) {
	for ends, want := range map[time.Duration]time.Duration{4 * time.Second: 10 * time.Second, 15 * time.Second: 15 * time.Second} {
		synctest.Test(t, func(t *testing.T) {
			r, _, err := slow(t, func(method string) time.Duration {
				if method == "initialize" {
					return 0
				}
				return -1
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			began := time.Now()
			time.AfterFunc(ends, cancel)
			if err := r.Deliver(ctx, "x", launcher.Message{ID: "m"}); !errors.Is(err, launcher.ErrUnknown) || time.Since(began) != want {
				t.Errorf("the end after %s: %v after %s", ends, err, time.Since(began))
			}
		})
	}
}
