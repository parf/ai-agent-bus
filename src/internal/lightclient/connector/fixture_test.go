package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

const (
	initialize  = `{"jsonrpc":"2.0","method":"initialize","id":0}`
	initialized = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	welcome     = `{"jsonrpc":"2.0","id":0,"result":{}}`
	call        = `{"jsonrpc":"2.0","method":"tools/call","id":"a"}`
	another     = `{"jsonrpc":"2.0","method":"tools/call","id":2}`
	reply       = `{"jsonrpc":"2.0","id":2,"result":{}}`
	ownID       = "b29f45a5-1877-472e-8aaa-3198932b88de"
	token       = "fixture-credential"
	parentTaken = "#parent was taken over by another session (--take-over); this one no longer receives under that name"
	parentHeld  = "#parent is already read by another session; this one receives nothing under that name. " +
		"Restart this session with --take-over to take the name, or start a separate session."
)

// refused is the answer to a request that was not served: to a tool call one
// that the model reads, to anything else a protocol error.
func refused(q, why string) string {
	var r request
	_ = json.Unmarshal([]byte(q), &r)
	if r.Method == "tools/call" {
		return `{"jsonrpc":"2.0","id":` + string(r.ID) + `,"result":{"content":[{"type":"text","text":"Error: ` + why + `"}],"isError":true}}` + "\n"
	}
	return `{"jsonrpc":"2.0","id":` + string(r.ID) + `,"error":{"code":-32603,"message":"` + why + `"}}` + "\n"
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type fixture struct {
	session *session
	t       *testing.T
	file    string
	input   *io.PipeWriter
	output  chan []byte
	backend chan net.Conn
	evict   chan os.Signal
	done    chan error
}

type writer func([]byte) (int, error)

func (w writer) Write(p []byte) (int, error) { return w(p) }

func snapshot(t *testing.T, file, name, secret string, takeover bool) {
	t.Helper()
	env := map[string]string{"AGENT_BUS_NAME": name, "AGENT_BUS_TOKEN": secret, "AGENT_BUS_RUNTIME": "claude", "AGENT_BUS_ADDR": "/fixture/bus",
		"AGENT_BUS_SESSION_ID": "bound", "AGENT_BUS_CONTROL_TOKEN": "control-secret", "AGENT_BUS_CONTROL_ADDR": "http://127.0.0.1:1"}
	if takeover {
		env["AGENT_BUS_TAKEOVER"] = "1"
	}
	data, err := json.Marshal(env)
	check(t, err)
	check(t, os.WriteFile(file+".new", data, 0600))
	check(t, os.Rename(file+".new", file))
}

func start(t *testing.T, id string, takeover bool) *fixture {
	t.Helper()
	return startWith(t, id, takeover, nil)
}

func startWith(t *testing.T, id string, takeover bool, configure func(*session)) *fixture {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	in, w := io.Pipe()
	dir := t.TempDir()
	check(t, os.Chmod(dir, 0700))
	f := &fixture{t: t, file: filepath.Join(dir, "bus-env.json"), input: w, output: make(chan []byte, 100), backend: make(chan net.Conn), evict: make(chan os.Signal, 1), done: make(chan error, 1)}
	snapshot(t, f.file, "#parent", token, takeover)
	s := &session{file: f.file, runtimeID: id, evict: f.evict, dial: func() (net.Conn, error) {
		a, b := net.Pipe()
		select {
		case f.backend <- b:
			return a, nil
		case <-ctx.Done():
			a.Close()
			b.Close()
			return nil, ctx.Err()
		}
	}, out: writer(func(p []byte) (int, error) {
		select {
		case f.output <- bytes.Clone(p):
			return len(p), nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	})}
	f.session = s
	if configure != nil {
		configure(s)
	}
	go func() { f.done <- s.run(ctx, in); close(f.done) }()
	t.Cleanup(func() {
		cancel()
		w.Close()
		select {
		case err := <-f.done:
			check(t, err)
		case <-time.After(2 * time.Second):
			t.Error("connector did not stop")
		}
	})
	return f
}

type stub struct {
	*link.Conn
	socket net.Conn
	t      *testing.T
}

func (f *fixture) accept() (*stub, link.Attach) {
	f.t.Helper()
	select {
	case b := <-f.backend:
		f.t.Cleanup(func() { b.Close() })
		check(f.t, b.SetDeadline(time.Now().Add(3*time.Second)))
		c := &stub{link.New(b, link.Backend), b, f.t}
		a, err := link.DecodeAttach(c.next(link.TypeAttach))
		check(f.t, err)
		return c, a
	case err := <-f.done:
		f.t.Fatalf("stopped during attach: %v", err)
	case <-time.After(3 * time.Second):
		f.t.Fatal("no attach")
	}
	return nil, link.Attach{}
}

func (c *stub) next(kind link.Type) link.Piece {
	c.t.Helper()
	p, err := c.Next()
	check(c.t, err)
	if p.Type != kind {
		c.t.Fatalf("got %s, want %s", p.Type, kind)
	}
	return p
}

func (c *stub) expect(line string) {
	c.t.Helper()
	b, err := c.Collect(c.next(link.TypeMessage), link.MaxMessage)
	check(c.t, err)
	if string(b) != line {
		c.t.Fatalf("got %.100s, want %.100s", b, line)
	}
}

func (c *stub) restore(changes ...link.Change) {
	c.t.Helper()
	check(c.t, c.Attached(link.Attached{Level: link.Level}))
	for _, want := range changes {
		got, err := c.Change(c.next(link.TypeState))
		check(c.t, err)
		if got.Key != want.Key || !bytes.Equal(got.Value, want.Value) {
			c.t.Fatal("state mismatch")
		}
	}
	c.next(link.TypeRestored)
}
func (f *fixture) send(line string) {
	f.t.Helper()
	_, err := io.WriteString(f.input, line+"\n")
	check(f.t, err)
}
func (f *fixture) read() string {
	f.t.Helper()
	select {
	case b := <-f.output:
		return string(b)
	case <-time.After(2 * time.Second):
		f.t.Fatal("no output")
	}
	return ""
}
func (f *fixture) want(text string) {
	f.t.Helper()
	if got := f.read(); got != text {
		f.t.Fatalf("got %.150q (%d bytes), want %.150q (%d bytes)", got, len(got), text, len(text))
	}
}
func (f *fixture) contains(text string) {
	f.t.Helper()
	if got := f.read(); !strings.Contains(got, text) {
		f.t.Fatalf("got %.150q, missing %q", got, text)
	}
}
func (f *fixture) handshake(c *stub, replay bool) {
	f.t.Helper()
	if !replay {
		f.send(initialize)
	}
	c.expect(initialize)
	check(f.t, c.Answer(json.RawMessage("0"), []byte(welcome)))
	if !replay {
		f.want(welcome + "\n")
		f.send(initialized)
	}
	c.expect(initialized)
}
func (f *fixture) live() *stub {
	f.t.Helper()
	c, a := f.accept()
	if a.Name != "#parent" || a.Token.Reveal() != token || a.Level != link.Level {
		f.t.Fatal("wrong session proof")
	}
	c.restore()
	f.handshake(c, false)
	return c
}
