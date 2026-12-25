package delivery

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/lightclient/backend"
	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

// These tests go the whole way: the real daemon, the real backend in a process
// of its own, and a connector that does what the protocol asks and no more.

const helper = "serve-delivery-backend"

func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == helper {
		after, _ := time.ParseDuration(os.Args[3]) // 0 leaves the backend its own
		if err := backend.New(backend.Options{Place: link.Place{Dir: os.Args[2]}, Open: Open, Face: toolsAndMessages, ReadAfter: after, Log: os.Stderr}).Run(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// toolsAndMessages is a face with the least a tool does with a delivery.
func toolsAndMessages(s *backend.Session) backend.Face {
	d := New(s)
	server, err := mcp.New(mcp.Options{Name: d.Name(), Refuse: d.Refusal, Log: s.Logf, Tools: []mcp.Tool{
		{Name: "ab_consume", Call: func(ctx context.Context, a mcp.Args) (mcp.Result, error) {
			waits, _ := a.Maybe("wait")
			if waits != "" {
				s.Logf("the tool waits")
				<-ctx.Done()
			}
			text, ok := d.Again(ctx)
			if waits != "" {
				s.Logf("the tool was cancelled")
			}
			if !ok {
				return mcp.Fail("nothing is kept"), nil
			}
			return mcp.Say(text), nil
		}},
		{Name: "ab_reply", Call: func(ctx context.Context, a mcp.Args) (mcp.Result, error) {
			v, err := a.Needs("message_id", "text")
			if err != nil {
				return mcp.Result{}, err
			}
			d.Answered(v[0])
			r, ok := d.Route(v[0])
			if !ok {
				return mcp.Fail("no route"), nil
			}
			_, err = d.Bus().Send(ctx, r.Reply(v[1]))
			return mcp.Say("replied"), err
		}},
		{Name: "ab_send", Call: func(_ context.Context, a mcp.Args) (mcp.Result, error) {
			v, err := a.Needs("to", "text")
			if err == nil {
				d.Late(json.RawMessage(v[1]))
			}
			return mcp.Say("late"), err
		}},
		{Name: "ab_ls", Call: func(context.Context, mcp.Args) (mcp.Result, error) { return mcp.Say(strconv.Itoa(os.Getpid())), nil }},
	}})
	if err != nil {
		panic(err)
	}
	return d.Face(server)
}

// daemon is the real one, with a user alice who owns the agent #face and a
// #peer that writes to it.
type daemon struct {
	bus        *core.Bus
	addr       string
	token      map[string]string
	peer, face *busclient.Client

	mu   sync.Mutex
	seen map[string]int // path and name -> requests
	hold chan struct{}  // while set, a send of #face reaches the bus and gets no answer
	// cut has every read of #face that confirms a message, and takes one too,
	// end without an answer before it reaches the bus
	cut bool
	old bool // it answers a read with confirm as a daemon that knows none
	// fresh has every message look handed over for the first time, as after a
	// restart of the bus
	fresh bool
}

// noAgain takes the mark of a message handed out again off its answer.
type noAgain struct{ http.ResponseWriter }

func (w noAgain) WriteHeader(code int) {
	w.Header().Del(api.AgainHeader)
	w.ResponseWriter.WriteHeader(code)
}

func (w noAgain) Write(b []byte) (int, error) {
	w.Header().Del(api.AgainHeader)
	return w.ResponseWriter.Write(b)
}

func newDaemon(t *testing.T) *daemon {
	t.Helper()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	d := &daemon{bus: core.New(), token: map[string]string{}, seen: map[string]int{}}
	srv := api.New(d.bus, tokens, "admin@h")
	t.Cleanup(srv.Close)
	if _, err := d.bus.SetUser("admin@h", protocol.User{Name: "alice@h"}, true); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{} // token -> name
	for name, owner := range map[string]string{"#face@h": "alice@h", "#peer@h": "admin@h"} {
		if _, err := d.bus.Register(protocol.Record{Kind: protocol.KindAgent, Name: name, Owner: owner, Descr: "about " + name, Allow: []string{"*"}}); err != nil {
			t.Fatal(err)
		}
		if d.token[name], err = tokens.Issue(name); err != nil {
			t.Fatal(err)
		}
		names[d.token[name]] = name
	}
	real := srv.Handler()
	h := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := names[r.Header.Get(api.HeaderToken)]
		d.mu.Lock()
		d.seen[r.URL.Path+" "+name]++
		hold, cut, old, fresh := d.hold, d.cut, d.old, d.fresh
		d.mu.Unlock()
		if fresh {
			w = noAgain{w}
		}
		if old && r.URL.Query().Has("confirm") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":"unknown query key \"confirm\"","kind":"malformed"}`)
			return
		}
		if q := r.URL.Query(); cut && r.URL.Path == "/consume" && name == "#face@h" && q.Get("confirm") != "" && !q.Has("take") {
			d.mu.Lock()
			d.seen[" cut"]++
			d.mu.Unlock()
			panic(http.ErrAbortHandler)
		}
		if hold != nil && r.URL.Path == "/send" && name == "#face@h" {
			real.ServeHTTP(httptest.NewRecorder(), r)
			<-hold
			panic(http.ErrAbortHandler)
		}
		real.ServeHTTP(w, r)
	}))
	h.Config.ConnContext = api.ConnContext
	h.Config.ErrorLog = log.New(io.Discard, "", 0)
	h.Start()
	t.Cleanup(h.Close)
	d.addr = h.URL
	d.peer, d.face = d.client(t, "#peer@h"), d.client(t, "#face@h")
	return d
}

func (d *daemon) client(t *testing.T, name string) *busclient.Client {
	t.Helper()
	c, err := busclient.New(busclient.Options{Addr: d.addr, Token: d.token[name]})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func (d *daemon) requests(path, name string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.seen[path+" "+name]
}
func (d *daemon) holdSends(c chan struct{}) { d.mu.Lock(); defer d.mu.Unlock(); d.hold = c }

// send is a message or an ask of #peer to #face; it answers its id.
func (d *daemon) send(t *testing.T, e protocol.Envelope) string {
	t.Helper()
	e.To = "#face@h"
	sent, err := d.peer.Send(t.Context(), e)
	if err != nil {
		t.Fatal(err)
	}
	return sent.ID
}

// answer is the next message #peer gets, or nil.
func (d *daemon) answer(t *testing.T, wait time.Duration) *busclient.Message {
	t.Helper()
	m, err := d.peer.Consume(t.Context(), busclient.Read{Wait: wait})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// inbox is what the daemon says of #face's: messages waiting and reads open.
func (d *daemon) inbox(t *testing.T) (queued, readers int) {
	t.Helper()
	raw, err := d.face.Lookup(t.Context(), "#face@h")
	var r protocol.Record
	if err != nil || json.Unmarshal(raw, &r) != nil || r.Readers == nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return r.Queued, *r.Readers
}

// seat is a session of #face: a runtime, and the connector it talks through.
type seat struct {
	t       *testing.T
	command []string
	place   link.Place
	a       link.Attach
	block   link.Block

	c      *net.UnixConn
	conn   *link.Conn
	closed chan struct{}

	mu      sync.Mutex
	written func() error // before an answer is written to the runtime
	// delivered runs after a delivery is written, before its confirm; with
	// false no confirm is sent
	delivered func() bool
	// receives runs when a delivery comes, before it is written; with false the
	// connection ends there
	receives func() bool
	news     chan struct{} // closed at every change
	id       int
	pushed   []pushedLine
	answers  map[int]string
}

type pushedLine struct {
	at   time.Time
	id   string
	text string
}

func newSeat(t *testing.T, d *daemon, readAfter string) *seat {
	t.Helper()
	root, err := os.MkdirTemp("", "lcd-") // a socket's path must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "client")
	c := &seat{t: t, place: link.Place{Dir: dir}, command: []string{exe, helper, dir, readAfter}, news: make(chan struct{}), answers: map[int]string{}, written: func() error { return nil },
		a: link.Attach{Level: link.Level, Name: "#face@h", Token: link.NewSecret(d.token["#face@h"]), Addr: d.addr, Dir: "/work", Runtime: "claude", Attachment: rand.Text()}}
	t.Cleanup(func() {
		if t.Failed() {
			text, _ := os.ReadFile(c.place.Log())
			t.Logf("the backend's log:\n%s", text)
		}
	})
	return c
}

// attach connects, gives the state back and goes through the handshake up to
// the point where the runtime says that it is ready.
func (c *seat) attach() *seat {
	c.t.Helper()
	conn, err := c.place.Dial(c.command...)
	if err != nil {
		c.t.Fatal(err)
	}
	c.c, c.conn, c.closed = conn, link.New(conn, link.Connector), make(chan struct{})
	if err := c.conn.Attach(c.a); err != nil {
		c.t.Fatal(err)
	}
	if p, err := c.conn.Next(); err != nil || p.Type != link.TypeAttached {
		c.t.Fatalf("not attached: %s %s %v", p.Type, p.Data, err)
	}
	for _, change := range c.block.Entries() {
		_ = c.conn.State(change)
	}
	_ = c.conn.Signal(link.TypeRestored)
	go c.listen(c.conn, c.closed)
	c.request("initialize", map[string]any{"protocolVersion": "2025-11-25"})
	pid := c.pid()
	c.t.Cleanup(func() { _ = conn.Close(); _ = syscall.Kill(pid, syscall.SIGKILL) })
	return c
}

func (c *seat) ready() *seat {
	_ = c.conn.Message([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	return c
}

func (c *seat) listen(conn *link.Conn, closed chan struct{}) {
	defer close(closed)
	for {
		p, err := conn.Next()
		if err != nil {
			return
		}
		switch p.Type {
		case link.TypeState:
			change, err := conn.Change(p)
			if err == nil {
				err = c.block.Apply(change)
			}
			if err != nil {
				c.t.Errorf("a change: %v", err)
				return
			}
		case link.TypeDeliver:
			d, err := link.Decode[link.Deliver](p)
			var changes []link.Change
			for err == nil {
				if p, err = conn.Next(); err != nil || p.Type == link.TypeMessage {
					break
				}
				var change link.Change
				change, err = conn.Change(p)
				changes = append(changes, change)
			}
			c.mu.Lock()
			receives := c.receives
			c.mu.Unlock()
			if err == nil && receives != nil && !receives() {
				_ = c.c.Close()
				return
			}
			if err != nil || c.show(conn, p) != nil {
				return
			}
			if err := c.block.Apply(changes...); err != nil {
				c.t.Errorf("a delivery's changes: %v", err)
			}
			c.mu.Lock()
			delivered := c.delivered
			c.mu.Unlock()
			if delivered != nil && !delivered() {
				continue
			}
			_ = conn.Confirm(d.Seq)
		case link.TypeMessage:
			if c.show(conn, p) != nil {
				return
			}
		case link.TypeAnswer:
			head, err := link.Decode[link.Answer](p)
			if err != nil {
				return
			}
			if p, err = conn.Next(); err != nil {
				return
			}
			line, err := conn.Collect(p, link.MaxMessage)
			if err != nil {
				return
			}
			c.mu.Lock()
			written := c.written
			c.mu.Unlock()
			if written() != nil {
				_ = c.c.Close()
				return
			}
			var a struct {
				ID     int
				Result struct {
					Content []struct{ Text string }
				}
			}
			_ = json.Unmarshal(line, &a)
			text := string(line)
			if len(a.Result.Content) > 0 {
				text = a.Result.Content[0].Text
			}
			c.note(func() { c.answers[a.ID] = text })
			if head.Seq != 0 {
				_ = conn.Confirm(head.Seq)
			}
		}
	}
}

func (c *seat) show(conn *link.Conn, p link.Piece) error {
	line, err := conn.Collect(p, link.MaxMessage)
	if err != nil {
		return err
	}
	var n struct {
		notification
		ID   string `json:"message_id"` // of one for a launcher, which has no params
		Text string `json:"text"`
	}
	if err := json.Unmarshal(line, &n); err != nil {
		c.t.Errorf("%s: %v", line, err)
	}
	c.note(func() {
		c.pushed = append(c.pushed, pushedLine{time.Now(), cmp.Or(n.ID, n.Params.Meta.ID), cmp.Or(n.Text, n.Params.Content)})
	})
	return nil
}

func (c *seat) note(f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f()
	close(c.news)
	c.news = make(chan struct{})
}

// until waits for something that the runtime is written.
func (c *seat) until(what string, ok func() bool) {
	c.t.Helper()
	late := time.After(30 * time.Second)
	for {
		c.mu.Lock()
		done, news := ok(), c.news
		c.mu.Unlock()
		if done {
			return
		}
		select {
		case <-news:
		case <-late:
			c.t.Fatalf("not in time: %s", what)
		}
	}
}

func (c *seat) post(method string, params any) (id int) {
	c.mu.Lock()
	c.id++
	id = c.id
	c.mu.Unlock()
	_ = c.conn.Message(encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}))
	return id
}

func (c *seat) answered(id int) (text string) {
	c.t.Helper()
	c.until(fmt.Sprintf("an answer to request %d", id), func() bool { _, ok := c.answers[id]; text = c.answers[id]; return ok })
	return text
}

func (c *seat) request(method string, params any) string {
	c.t.Helper()
	return c.answered(c.post(method, params))
}

func (c *seat) call(name string, args map[string]string) (id int) {
	return c.post("tools/call", map[string]any{"name": name, "arguments": args})
}

func (c *seat) tool(name string, args map[string]string) string {
	c.t.Helper()
	return c.answered(c.call(name, args))
}

// writing has f run for each answer from now on. Its error ends the connection
// before the runtime is written that answer.
func (c *seat) writing(f func() error) { c.mu.Lock(); defer c.mu.Unlock(); c.written = f }

func (c *seat) pid() int {
	c.t.Helper()
	pid, err := strconv.Atoi(c.tool("ab_ls", nil))
	if err != nil {
		c.t.Fatal(err)
	}
	return pid
}

// logged waits for what the backend's side says in its log.
func (c *seat) logged(what string) {
	c.t.Helper()
	for range 2000 {
		if log, _ := os.ReadFile(c.place.Log()); strings.Contains(string(log), what) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	c.t.Fatalf("never logged: %s", what)
}

func (c *seat) shown() (ids []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range c.pushed {
		ids = append(ids, p.id)
	}
	return ids
}

func (c *seat) sees(ids ...string) {
	c.t.Helper()
	c.until(fmt.Sprintf("%v shown", ids), func() bool { return len(c.pushed) >= len(ids) })
	if got := c.shown(); strings.Join(got, " ") != strings.Join(ids, " ") {
		c.t.Fatalf("shown %v, want %v", got, ids)
	}
}

// killed ends the backend as a crash does and waits until the connector knows.
func (c *seat) killed() {
	c.t.Helper()
	if err := syscall.Kill(c.pid(), syscall.SIGKILL); err != nil {
		c.t.Fatal(err)
	}
	c.gone()
}

func (c *seat) gone() {
	c.t.Helper()
	select {
	case <-c.closed:
	case <-time.After(30 * time.Second):
		c.t.Fatal("the connection did not end")
	}
	_ = c.c.Close()
}

func TestNothingIsReadBeforeTheRuntimeListens(t *testing.T) {
	t.Parallel()
	d, gone := newDaemon(t), newDaemon(t)
	id := d.send(t, protocol.Envelope{Body: "early"})
	gone.send(t, protocol.Envelope{Body: "early"})
	untouched := func(when string, d *daemon) {
		t.Helper()
		if queued, readers := d.inbox(t); queued != 1 || readers != 0 || d.requests("/consume", "#face@h") != 0 {
			t.Errorf("%s: %d queued, %d readers", when, queued, readers)
		}
	}
	c, left := newSeat(t, d, "0").attach(), newSeat(t, gone, "0").attach()
	time.Sleep(100 * time.Millisecond)
	untouched("before it is ready", d)
	said := time.Now()
	c.ready()
	left.ready()
	time.Sleep(time.Second)
	untouched("a second after it is ready", d)
	_ = left.c.Close()
	c.sees(id)
	if wait := c.pushed[0].at.Sub(said); wait < 2*time.Second {
		t.Errorf("shown after %s", wait)
	}
	time.Sleep(time.Until(said.Add(2500 * time.Millisecond)))
	untouched("the runtime left during the wait", gone)
}

func TestAKilledBackendTakesNoKeptMessageAndNoProofWithIt(t *testing.T) {
	t.Parallel()
	d := newDaemon(t)
	c := newSeat(t, d, "1ms").attach().ready()
	var ids []string
	for i := range 3 {
		ids = append(ids, d.send(t, protocol.Envelope{Body: fmt.Sprint("body ", i), Topic: fmt.Sprint("t", i), Tag: fmt.Sprint("g", i)}))
	}
	c.sees(ids...)
	before := time.Now()
	c.killed()
	time.Sleep(20 * time.Millisecond)
	c.attach().ready()
	again := func(i int, more string) {
		t.Helper()
		text := c.tool("ab_consume", nil)
		stamp, rest, _ := strings.Cut(strings.TrimPrefix(text, "already pushed at "), ", ")
		at, err := time.Parse(time.RFC3339, stamp)
		if err != nil || at.After(before) || at.Before(before.Add(-time.Minute)) || !strings.HasPrefix(rest, "id "+ids[i]+"; ignore it if you've seen it."+more+"\n") || !strings.HasSuffix(text, fmt.Sprint("\n\n> body ", i)) {
			t.Errorf("message %d is given again as %q", i, text)
		}
	}
	reply := func(i int) {
		t.Helper()
		if said := c.tool("ab_reply", map[string]string{"message_id": ids[i], "text": "answer"}); said != "replied" {
			t.Fatalf("reply: %q", said)
		}
		if m := d.answer(t, 30*time.Second); m == nil || m.Topic != fmt.Sprint("t", i) || m.Tag != fmt.Sprint("g", i) || m.Body != "answer" {
			t.Errorf("the answer to message %d arrives as %+v", i, m)
		}
	}
	again(0, " 2 more kept: call ab_consume again.")
	reply(0) // to an id from a tool, which proves nothing
	again(1, " 1 more kept: call ab_consume again.")
	reply(2) // to an id seen in the channel alone
	c.killed()
	c.attach().ready()
	ids = append(ids, d.send(t, protocol.Envelope{Body: "body 3"}))
	c.sees(ids...)
	if text := c.tool("ab_consume", nil); text != "nothing is kept" {
		t.Errorf("after the proof and another kill: %q", text)
	}
}

func TestAMessageIsKeptUntilTheAnswerWithItIsWritten(t *testing.T) {
	t.Parallel()
	d := newDaemon(t)
	c := newSeat(t, d, "1ms").attach().ready()
	one, two := d.send(t, protocol.Envelope{Body: "first"}), d.send(t, protocol.Envelope{Body: "second"})
	c.sees(one, two)
	c.writing(func() error { return errors.New("cut") })
	c.call("ab_consume", nil)
	c.gone()

	// The session has the answer, and replies before the backend hears so.
	c.writing(func() error { return nil })
	c.attach().ready()
	there, confirm := make(chan struct{}), make(chan struct{})
	var once sync.Once
	c.writing(func() error { once.Do(func() { close(there); <-confirm }); return nil })
	first := c.call("ab_consume", nil)
	<-there
	replied := c.call("ab_reply", map[string]string{"message_id": one, "text": "answer"})
	if m := d.answer(t, 30*time.Second); m == nil || m.Body != "answer" {
		t.Errorf("the answer arrives as %+v", m)
	}
	close(confirm)
	if text := c.answered(first); !strings.Contains(text, " id "+one+";") || !strings.Contains(text, " 1 more kept: ") {
		t.Errorf("after an answer that was cut: %q", text)
	}
	c.answered(replied)
	if text := c.tool("ab_consume", nil); !strings.Contains(text, " id "+two+"; ignore it if you've seen it.\n") {
		t.Errorf("after a reply to an id from a tool: %q", text)
	}
	if text := c.tool("ab_consume", nil); text != "nothing is kept" {
		t.Errorf("a third: %q", text)
	}
}

// The answer of a tool reaches the session, and the backend is killed before it
// hears so. A reply to that message still proves nothing.
func TestAnIDFromAToolProvesNothingToTheNextBackend(t *testing.T) {
	t.Parallel()
	d := newDaemon(t)
	c := newSeat(t, d, "1ms").attach().ready()
	one, two := d.send(t, protocol.Envelope{Body: "first"}), d.send(t, protocol.Envelope{Body: "second"})
	c.sees(one, two)
	pid := c.pid()
	c.writing(func() error { return syscall.Kill(pid, syscall.SIGKILL) })
	if text := c.answered(c.call("ab_consume", nil)); !strings.Contains(text, " id "+one+";") {
		t.Fatalf("given again: %q", text)
	}
	c.gone()
	c.writing(func() error { return nil })
	c.attach().ready()
	c.tool("ab_reply", map[string]string{"message_id": one, "text": "answer"})
	for _, id := range []string{one, two} { // the first once more: it may not have arrived
		if text := c.tool("ab_consume", nil); !strings.Contains(text, " id "+id+";") {
			t.Errorf("after a reply to an id from a tool, %s is given as %q", id, text)
		}
	}
	if text := c.tool("ab_consume", nil); text != "nothing is kept" {
		t.Errorf("a third: %q", text)
	}
}

func TestACallCancelledBeforeItsAnswerCostsNoKeptMessage(t *testing.T) {
	t.Parallel()
	d := newDaemon(t)
	c := newSeat(t, d, "1ms").attach().ready()
	one, two := d.send(t, protocol.Envelope{Body: "first"}), d.send(t, protocol.Envelope{Body: "second"})
	c.sees(one, two)
	id := c.call("ab_consume", map[string]string{"wait": "until cancelled"})
	c.logged("the tool waits") // cancelled any sooner, it never runs
	_ = c.conn.Message(encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": id}}))
	c.logged("the tool was cancelled")
	for _, id := range []string{one, two} {
		if text := c.tool("ab_consume", nil); !strings.Contains(text, " id "+id+";") {
			t.Errorf("after a cancelled call, %s is given as %q", id, text)
		}
	}
}

func TestAMessageTakenForACancelledCallIsShownAsAnyOther(t *testing.T) {
	t.Parallel()
	d := newDaemon(t)
	c := newSeat(t, d, "1ms").attach().ready()
	one := d.send(t, protocol.Envelope{Body: "first"})
	c.sees(one)
	late := func(id string, size int) {
		c.tool("ab_send", map[string]string{"to": "-", "text": string(encode(protocol.Envelope{ID: id, From: "#peer@h", To: "#face@h", Topic: "late", Body: strings.Repeat("x", size)}))})
	}
	began := time.Now()
	late("1111111111111111", 10)
	late("2222222222222222", 2*link.MaxPiece) // a notification could not hold it
	c.sees(one, "1111111111111111", "2222222222222222")
	if took := time.Since(began); took > 30*time.Second { // the open read ends after 55
		t.Errorf("shown after %s", took)
	}
	two := d.send(t, protocol.Envelope{Body: "second"})
	c.sees(one, "1111111111111111", "2222222222222222", two)
	for _, id := range []string{one, "1111111111111111", "2222222222222222", two} {
		if text := c.tool("ab_consume", nil); !strings.Contains(text, " id "+id+";") {
			t.Errorf("%s is not kept: %.200q", id, text)
		}
	}
	c.tool("ab_reply", map[string]string{"message_id": "2222222222222222", "text": "answer"})
	if m := d.answer(t, 30*time.Second); m == nil || m.Topic != "late" {
		t.Errorf("its answer arrives as %+v", m)
	}
}

// A tool of any connector of a Codex session can take a message for a cancelled call. The
// one that reads the inbox shows it, or the next one if that ends first.
func TestAMessageTakenBesideTheReaderIsShown(t *testing.T) {
	t.Parallel()
	d := newDaemon(t)
	launcher := httptest.NewServer(http.NotFoundHandler())
	defer launcher.Close()
	one, two := newSeat(t, d, "1ms"), newSeat(t, d, "1ms")
	two.place, two.command = one.place, one.command
	for _, c := range []*seat{one, two} {
		c.a.Runtime, c.a.ControlAddr, c.a.Control = "codex", launcher.URL, link.NewSecret("key")
		c.attach().ready()
	}
	late := func(id string) {
		two.tool("ab_send", map[string]string{"to": "-", "text": string(encode(protocol.Envelope{ID: id, From: "#peer@h", To: "#face@h", Body: "late"}))})
	}
	late("1111111111111111")
	one.sees("1111111111111111")
	one.mu.Lock()
	one.delivered = func() bool { return false } // the launcher is not done with the next one
	one.mu.Unlock()
	waits := d.send(t, protocol.Envelope{Body: "waits"})
	one.sees("1111111111111111", waits)
	late("2222222222222222")
	time.Sleep(100 * time.Millisecond)
	_ = one.c.Close()
	two.sees(waits, "2222222222222222")
	if got := one.shown(); len(got) != 2 {
		t.Errorf("the first one was shown %v", got)
	}
	if log, _ := os.ReadFile(one.place.Log()); strings.Contains(string(log), "is lost") {
		t.Errorf("the log says that a message is lost: %s", log)
	}
}

func TestAQuestionToTheSessionIsAnsweredOnceByItsBackend(t *testing.T) {
	t.Parallel()
	d := newDaemon(t)
	c := newSeat(t, d, "1ms").attach().ready()
	answered := 0
	asked := func(topic string) string {
		answered++
		return d.send(t, protocol.Envelope{Ask: "help", Topic: topic, Tag: "g"})
	}
	is := func(id, topic string) {
		t.Helper()
		if m := d.answer(t, 30*time.Second); m == nil || m.Re != id || m.Topic != topic || m.Tag != "g" || !strings.Contains(m.Body, "\nRuntime: claude\nCWD: /work\n") {
			t.Errorf("%s: answered with %+v", topic, m)
		}
	}
	is(asked("plain"), "plain")

	// The bus takes the answer, and then the backend or the connection is
	// gone before it hears so.
	for what, end := range map[string]func(){
		"killed": c.killed,
		"cut":    func() { _ = c.c.Close(); c.gone() },
	} {
		release := make(chan struct{})
		d.holdSends(release)
		id := asked(what)
		is(id, what)
		end()
		d.holdSends(nil)
		c.attach().ready()
		close(release)
		is(asked("after "+what), "after "+what)
	}
	if m := d.answer(t, 300*time.Millisecond); m != nil {
		t.Errorf("one more answer: %+v", m)
	}
	if n := d.requests("/send", "#face@h"); n != answered {
		t.Errorf("%d answers to %d questions", n, answered)
	}
	last := d.send(t, protocol.Envelope{Body: "work"})
	c.sees(last) // and none of the questions
}

func TestAnAnswerIsStillGivenWhenTheReadWasGivenUp(t *testing.T) {
	d := newDaemon(t)
	c, err := Open(link.Attach{Name: "#face@h", Token: link.NewSecret(d.token["#face@h"]), Addr: d.addr, Runtime: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if !c.(*Client).AnswerAsk(ended, protocol.Envelope{ID: "0123456789abcdef", From: "#peer@h", To: "#face@h", Ask: "mcp"}) {
		t.Fatal("it is not taken for a question")
	}
	if m := d.answer(t, 0); m == nil || m.Body != `{"tools":[]}` {
		t.Errorf("answered with %+v", m)
	}
}

func TestASuspendedNameAsksSeldomAndReadsAgainWhenItMay(t *testing.T) {
	d := newDaemon(t)
	open := func(barred time.Duration) (*Client, *[]string) {
		c, err := Open(link.Attach{Name: "#face@h", Token: link.NewSecret(d.token["#face@h"]), Addr: d.addr})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		own, said := c.(*Client), &[]string{}
		if own.barred != 30*time.Minute {
			t.Errorf("asks again every %s", own.barred)
		}
		own.barred, own.logf = barred, func(f string, a ...any) { *said = append(*said, fmt.Sprintf(f, a...)) }
		return own, said
	}
	id := d.send(t, protocol.Envelope{Body: "kept for later"})
	if _, err := d.bus.SetUserState("admin@h", "alice@h", protocol.StatusInactive); err != nil {
		t.Fatal(err)
	}
	c, said := open(time.Hour)
	asked := func(times int) { // or not in time, which the counts below show
		for end := time.Now().Add(30 * time.Second); d.requests("/consume", "#face@h") < times && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	go func() { asked(1); time.Sleep(100 * time.Millisecond); cancel() }()
	if m, err := c.Take(ctx, ""); m.Envelope != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("took %s, %v", m.Envelope, err)
	}
	if n := d.requests("/consume", "#face@h"); n != 1 || len(*said) != 1 || !strings.Contains((*said)[0], "suspended") {
		t.Errorf("asked %d times, said %q", n, *said)
	}
	c, said = open(20 * time.Millisecond)
	active := make(chan error, 1)
	go func() {
		asked(3)
		_, err := d.bus.SetUserState("admin@h", "alice@h", protocol.StatusActive)
		active <- err
	}()
	taken, err := c.Take(t.Context(), "")
	m := taken.Envelope
	if err := <-active; err != nil {
		t.Fatal(err)
	}
	if err != nil || !strings.Contains(string(m), id) || len(*said) != 2 {
		t.Errorf("took %s, %v, said %q", m, err, *said)
	}
}

func TestTheBackendIsToldWhichRefusalItWas(t *testing.T) {
	d := newDaemon(t)
	a := link.Attach{Name: "#face@h", Token: link.NewSecret(d.token["#face@h"]), Addr: d.addr}
	t.Setenv("AGENT_BUS_ADDR", d.addr)
	t.Setenv("AGENT_BUS_TOKEN", d.token["#face@h"])
	for what, change := range map[string]func(*link.Attach){"no address": func(a *link.Attach) { a.Addr = "" }, "no token": func(a *link.Attach) { a.Token = link.NewSecret("") }} {
		bad := a
		change(&bad)
		if c, err := Open(bad); err == nil || c != nil {
			t.Errorf("%s: something else was used", what)
		}
	}
	try := func(a link.Attach, wait time.Duration) (who string, whoErr, takeErr error) {
		c, err := Open(a)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		who, whoErr = c.Who(t.Context())
		ctx, cancel := context.WithTimeout(t.Context(), wait)
		defer cancel()
		_, takeErr = c.Take(ctx, "")
		return
	}
	if who, err, take := try(a, 200*time.Millisecond); who != "#face@h" || err != nil || !errors.Is(take, context.DeadlineExceeded) {
		t.Errorf("its own: %q %v %v", who, err, take)
	}
	wrong := a
	wrong.Token = link.NewSecret("unknown")
	if _, err, take := try(wrong, 30*time.Second); !errors.Is(err, backend.ErrCredential) || !errors.Is(take, backend.ErrCredential) {
		t.Errorf("an unknown token: %v, %v", err, take)
	}
	reading, stop := context.WithCancel(t.Context())
	var other sync.WaitGroup
	other.Go(func() { _, _ = d.face.Consume(reading, busclient.Read{Wait: 50 * time.Second}) })
	defer other.Wait()
	defer stop()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, readers := d.inbox(t); readers == 1 {
			break
		} else if time.Now().After(end) {
			t.Fatal("no other reader")
		}
	}
	if _, err, take := try(a, 30*time.Second); err != nil || !errors.Is(take, backend.ErrHeld) || errors.Is(take, backend.ErrCredential) {
		t.Errorf("a second reader: %v, %v", err, take)
	}
}

// A backend that dies after its session was written a message, before the bus
// hears the confirm, leaves that message to the bus; the connector's state tells
// the next backend that the session has it.
func TestAMessageWrittenBeforeItsBackendDiedIsNotShownAgain(t *testing.T) {
	t.Parallel()
	d := newDaemon(t)
	c := newSeat(t, d, "1ms").attach().ready()
	pid := c.pid()
	var once sync.Once
	c.mu.Lock()
	c.delivered = func() (confirm bool) {
		confirm = true
		once.Do(func() { _ = syscall.Kill(pid, syscall.SIGKILL); confirm = false })
		return confirm
	}
	c.mu.Unlock()
	first := d.send(t, protocol.Envelope{Body: "first"})
	c.sees(first)
	c.gone()
	c.attach().ready()
	second := d.send(t, protocol.Envelope{Body: "second"})
	c.sees(first, second)
}

// A session that ends at once after its confirm has the bus hear it: the next
// reader of the name is not handed that message again.
func TestASessionThatEndsAfterItsConfirmLeavesTheBusNothingToHandOutAgain(t *testing.T) {
	t.Parallel()
	d := newDaemon(t)
	c := newSeat(t, d, "1ms").attach().ready()
	d.mu.Lock()
	d.cut = true // the read after the confirm does not reach the bus
	d.mu.Unlock()
	c.sees(d.send(t, protocol.Envelope{Body: "only"}))
	for d.requests("", "cut") == 0 {
		time.Sleep(time.Millisecond)
	}
	_ = c.c.Close()
	c.gone()
	c.logged("#face@h: detached")
	next := d.client(t, "#face@h")
	if m, err := next.Consume(t.Context(), busclient.Read{Wait: 300 * time.Millisecond, Confirms: true}); m != nil || err != nil {
		t.Errorf("the next reader is handed %+v, %v", m, err)
	}
}

// A message whose connector ends before it is written, in a backend that dies
// after that, is still the bus's: the next backend is handed it.
func TestAMessageCutOffBeforeItIsWrittenOutlivesItsBackend(t *testing.T) {
	t.Parallel()
	d := newDaemon(t)
	c := newSeat(t, d, "1ms").attach().ready()
	pid := c.pid()
	c.mu.Lock()
	c.receives = func() bool { return false }
	c.mu.Unlock()
	only := d.send(t, protocol.Envelope{Body: "only"})
	c.gone()
	c.logged("#face@h: detached")
	time.Sleep(300 * time.Millisecond) // for the end of that session's work, which comes after the line
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	for syscall.Kill(pid, 0) == nil {
		time.Sleep(time.Millisecond)
	}
	c.mu.Lock()
	c.receives = nil
	c.mu.Unlock()
	c.attach().ready()
	c.sees(only)
}

// A daemon that knows no confirm refuses the key; the light client then reads
// as it did before, and the session is shown each message.
func TestADaemonWithoutConfirmIsReadAsBefore(t *testing.T) {
	t.Parallel()
	d := newDaemon(t)
	d.mu.Lock()
	d.old = true
	d.mu.Unlock()
	c := newSeat(t, d, "1ms").attach().ready()
	one, two := d.send(t, protocol.Envelope{Body: "one"}), d.send(t, protocol.Envelope{Body: "two"})
	c.sees(one, two)
	c.logged("this bus knows no confirm")
}

// The bus may hand a message out again without saying so, as after its own
// restart: the connector's state still tells that the session has it.
func TestAMessageTheSessionHasIsNotShownAgainUnmarked(t *testing.T) {
	t.Parallel()
	d := newDaemon(t)
	d.mu.Lock()
	d.fresh = true
	d.mu.Unlock()
	c := newSeat(t, d, "1ms").attach().ready()
	pid := c.pid()
	var once sync.Once
	c.mu.Lock()
	c.delivered = func() (confirm bool) {
		confirm = true
		once.Do(func() { _ = syscall.Kill(pid, syscall.SIGKILL); confirm = false })
		return confirm
	}
	c.mu.Unlock()
	first := d.send(t, protocol.Envelope{Body: "first"})
	c.sees(first)
	c.gone()
	c.attach().ready()
	second := d.send(t, protocol.Envelope{Body: "second"})
	c.sees(first, second)
}

// A backend that gives a message up confirms it to the bus from the client of
// whichever attachment it has then, which never took that message itself.
func TestAGivenUpMessageIsConfirmedByAnyClientOfTheName(t *testing.T) {
	t.Parallel()
	d := newDaemon(t)
	d.send(t, protocol.Envelope{Body: "only"})
	m, err := d.client(t, "#face@h").Consume(t.Context(), busclient.Read{Wait: time.Second, Confirms: true})
	if err != nil || m == nil {
		t.Fatalf("took %v, %v", m, err)
	}
	c, err := Open(link.Attach{Name: "#face@h", Token: link.NewSecret(d.token["#face@h"]), Addr: d.addr})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Confirm(t.Context(), m.ID); err != nil {
		t.Fatal(err)
	}
	c.Close()
	if again, err := d.client(t, "#face@h").Consume(t.Context(), busclient.Read{Wait: 300 * time.Millisecond, Confirms: true}); again != nil || err != nil {
		t.Errorf("handed out again: %+v, %v", again, err)
	}
}
