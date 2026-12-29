package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	r.client, err = greet(t.Context(), ours, func(string, json.RawMessage) {}, false)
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

// A reset, or an end in the middle of one, waits for what settle asks of a Codex that
// hangs no longer than it did when ten seconds were the limit for every answer. (The
// faked clock stands still while somebody waits for a mutex.)
func TestAResetDoesNotWaitForAHangingCodex(t *testing.T) {
	if settleWait > endWait {
		t.Error("it waits for", settleWait)
	}
	defer func(was time.Duration) { settleWait = was }(settleWait)
	for _, ends := range []bool{false, true} {
		settleWait = 100 * time.Millisecond
		if ends {
			settleWait = time.Hour
		}
		hung, last, hangs := make(chan bool, 1), make(chan string, 99), true
		r := beside(t, func(ws *websocket.Conn, id int, method string) {
			switch {
			case method == "thread/resume" && hangs:
				hangs = false
				hung <- true
			case method == "thread/read":
				fmt.Fprintf(ws, `{"id":%d,"result":{"thread":{"id":"x","cwd":"/w","status":{"type":"idle"}}}}`, id)
			case id > 0:
				last <- method
				ws.Write(yes(id))
			}
		})
		r.watched, r.bound = false, true
		done := make(chan bool, 1)
		go func() { done <- r.settle() }()
		<-hung
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if ends {
			time.AfterFunc(50*time.Millisecond, cancel)
		}
		began := time.Now()
		_, err := r.New(ctx, "x")
		if took := time.Since(began); (err != nil) != ends || took > 20*time.Second {
			t.Errorf("the session ends %v: %v after %s", ends, err, took)
		}
		<-done
		if ends {
			continue
		}
		// Codex may have taken the old conversation up all the same.
		was := ""
		for len(last) > 0 {
			was = <-last
		}
		if was != "thread/unsubscribe" {
			t.Errorf("the old conversation is left with %q", was)
		}
		// The next one is gone along to as ever.
		r.mu.Lock()
		r.turnTo("y", "idle", true)
		r.mu.Unlock()
		if !r.settle() || !r.watches() {
			t.Error("the new conversation is not watched")
		}
	}
}

// The limit may run out just as settle is through. What it ends then is of no use any
// more, and never what the next settle asks with.
func TestALimitThatEndsLate(t *testing.T) {
	defer func(was time.Duration) { settleWait = was }(settleWait)
	settleWait = 0
	r := &Runtime{woken: make(chan struct{}, 1), open: map[string]bool{}}
	for i := range 2000 {
		if _, err := r.New(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		ctx, _ := r.patience()
		time.Sleep(20 * time.Microsecond)
		if ctx.Err() != nil {
			t.Fatalf("after reset %d nothing can be asked any more", i+1)
		}
	}
}
