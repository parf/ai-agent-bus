package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"github.com/parf/ai-agent-bus/internal/launcher"
	"github.com/parf/ai-agent-bus/internal/runtimeserver"
)

// held is what the launcher is to a runtime.
type held struct {
	mu     sync.Mutex
	bound  []string
	marks  []string // in the tab, one after the other
	refuse int      // this often it is not ready
	file   string   // the session's
}

func (h *held) rebind(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.refuse > 0 {
		h.refuse--
		return errors.New("the session has no name yet; try again")
	}
	h.bound = append(h.bound, id)
	return nil
}

func (h *held) all() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.bound)
}

func (h *held) mark(mark string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.marks) == 0 || h.marks[len(h.marks)-1] != mark {
		h.marks = append(h.marks, mark)
	}
}

func (h *held) shown() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.marks)
}

// opened is a runtime whose server is the stand-in, with a home of its own.
func opened(t *testing.T, args ...string) (*Runtime, *held) {
	t.Helper()
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("AGENT_BUS_TOKEN", "the-person's")
	t.Setenv("NO_PROXY", "another-host")
	own, err := ParseArgs(args, true)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(run, 0o700); err != nil {
		t.Fatal(err)
	}
	h := &held{file: filepath.Join(run, "bus-env.json")}
	r := NewRuntime(os.Args[0], dir, own, nil, os.Environ(), func(line string) { t.Error("it says " + line) })
	t.Cleanup(func() { r.Close() })
	if err := r.Open(t.Context(), launcher.Place{Tools: os.Args[0], Settings: []string{"AGENT_BUS_SESSION_FILE=" + h.file, "AGENT_BUS_ADDR=/bus.sock", "NO_PROXY=the-bus"}, Rebind: h.rebind, State: h.mark}); err != nil {
		t.Fatal(err)
	}
	if server := fmt.Sprint(events(t, "server")); !strings.Contains(server, `mcp_servers.agent-bus={command=\"`+os.Args[0]+`\",`) {
		t.Errorf("the server has other bus tools: %s", server)
	}
	// The stand-in tells a connection nothing before it has read "initialized" from it,
	// and Dial does not wait for that. Once it answers a later question, it has read it.
	if _, err := r.Sessions(t.Context()); err != nil {
		t.Fatal(err)
	}
	return r, h
}

// person is the terminal program of a runtime.
type person struct {
	*Client
	id string
}

func sits(t *testing.T, r *Runtime, method string, params map[string]any) person {
	t.Helper()
	c, err := Dial(t.Context(), strings.TrimPrefix(r.server.URL, "unix://"), func(string, json.RawMessage) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	is, err := get[struct{ Thread thread }](t.Context(), c, askWait, method, params)
	if err != nil {
		t.Fatal(err)
	}
	return person{c, is.Thread.ID}
}

func (p person) says(t *testing.T, text string) {
	t.Helper()
	if err := p.ask(t.Context(), askWait, "turn/start", map[string]any{"threadId": p.id, "input": []any{map[string]any{"text": text}}}, nil); err != nil {
		t.Fatal(err)
	}
}

// events are what the stand-in has written down of one kind.
func events(t *testing.T, kind string) (out []string) {
	t.Helper()
	text, _ := os.ReadFile(filepath.Join(home(), "events"))
	for line := range strings.Lines(string(text)) {
		var e struct {
			Kind string
			Data json.RawMessage
		}
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		if e.Kind == kind {
			out = append(out, string(e.Data))
		}
	}
	return out
}

func eventually(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !is(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not within five seconds: %s", what)
		}
	}
}

func (r *Runtime) watches() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.watched
}

// The terminal program opens the conversation; the launcher learns which one it is,
// takes no other for it, and keeps it when the terminal program's connection breaks.
func TestAFreshConversation(t *testing.T) {
	r, h := opened(t)
	h.refuse = 2
	s, err := r.New(t.Context(), "")
	if err != nil || !strings.HasPrefix(s.ID, madeUp) {
		t.Fatalf("got %v, %v", s, err)
	}
	if err := r.Watch(t.Context(), s.ID); err != nil {
		t.Fatal(err)
	}
	sits(t, r, "thread/start", map[string]any{"cwd": "/elsewhere"})
	sits(t, r, "thread/start", map[string]any{"cwd": r.dir, "parentThreadId": "a-parent"})
	sits(t, r, "thread/start", map[string]any{"cwd": r.dir, "ephemeral": true})
	m := launcher.Message{ID: "a1", From: "#peer", Text: "hold it"}
	if err := r.Deliver(t.Context(), s.ID, m); !errors.Is(err, launcher.ErrNotNow) {
		t.Fatalf("before there is a conversation: %v", err)
	}
	p := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	eventually(t, "the launcher is told of it", func() bool { return len(h.all()) > 0 })
	if err := r.Deliver(t.Context(), p.id, m); err != nil {
		t.Fatal(err)
	}
	if want := []string{`{"client":"agent-bus:a1","text":"hold it","to":"` + p.id + `"}`}; !slices.Equal(events(t, "said"), want) {
		t.Errorf("said %q", events(t, "said"))
	}
	eventually(t, "it is watched", r.watches)
	eventually(t, "the launcher sees the turn that its message has started", func() bool { return r.turnNow() != "" })
	p.Close()
	if err := r.client.ask(t.Context(), askWait, "turn/interrupt", map[string]any{"threadId": p.id, "turnId": r.turnNow()}, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // long enough for the stand-in to give it up
	if closed := events(t, "closed"); slices.Contains(closed, `"`+p.id+`"`) {
		t.Fatal("a break in the terminal program's connection has ended the conversation")
	}
	again := sits(t, r, "thread/resume", map[string]any{"threadId": p.id})
	if want := []string{p.id}; again.id != p.id || !slices.Equal(h.all(), want) {
		t.Errorf("bound to %q, want %q", h.all(), want)
	}
	if n := len(events(t, "tools")); n != 4 {
		t.Errorf("bus tools have started %d times for four conversations", n)
	}
}

// The session goes along to the conversation that the terminal program shows. What
// still runs in the old one goes on to its end.
func TestGoingAlong(t *testing.T) {
	r, h := opened(t)
	if _, err := r.New(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	closed := func(p person) bool { return slices.Contains(events(t, "closed"), `"`+p.id+`"`) }
	one := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	one.says(t, "hold it")
	eventually(t, "it is watched", r.watches)
	eventually(t, "its turn is known", func() bool { return r.turnNow() != "" })
	turn := r.turnNow()
	two := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	one.Close()
	eventually(t, "the launcher is told of the new one", func() bool { return slices.Equal(h.all(), []string{one.id, two.id}) })
	if err := r.Deliver(t.Context(), one.id, launcher.Message{ID: "a1", Text: "late"}); !errors.Is(err, launcher.ErrNotNow) {
		t.Errorf("to the one that was left: %v", err)
	}
	if err := r.Deliver(t.Context(), two.id, launcher.Message{ID: "a1", Text: "enough"}); err != nil {
		t.Error(err)
	}
	if got := events(t, "asked"); closed(one) || slices.ContainsFunc(got, func(one string) bool { return strings.Contains(one, "turn/interrupt") }) {
		t.Errorf("the turn that ran in the old one was ended: %q", got)
	}
	if err := r.client.ask(t.Context(), askWait, "turn/interrupt", map[string]any{"threadId": one.id, "turnId": turn}, nil); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the old one ends when it is at rest", func() bool { return closed(one) })
	// Of an older one that is opened there is less word. A helper has as much.
	helper := sits(t, r, "thread/start", map[string]any{"cwd": r.dir, "parentThreadId": two.id})
	helper.says(t, "one")
	helper.Close()
	eventually(t, "the helper ends", func() bool { return closed(helper) })
	sits(t, r, "thread/resume", map[string]any{"threadId": helper.id})
	eventually(t, "the new one is watched", r.watches)
	two.Close()
	sits(t, r, "thread/resume", map[string]any{"threadId": one.id})
	eventually(t, "the launcher is told that the first is open again", func() bool { return slices.Equal(h.all(), []string{one.id, two.id, one.id}) })
	eventually(t, "the second ends", func() bool { return closed(two) })
	eventually(t, "the first is watched again", r.watches)
	if err := r.Deliver(t.Context(), one.id, launcher.Message{ID: "a2", Text: "back"}); err != nil {
		t.Error(err)
	}
}

// Codex's answer that the launcher watches a conversation may come when the terminal
// program has just left that. Then it is let go of too, or its bus tools would stay.
// The one that the terminal program opened last counts, in whichever way.
func TestTwoQuickSwitches(t *testing.T) {
	read := make(chan string, 9)
	r := beside(t, func(ws *websocket.Conn, id int, method string) {
		if id > 0 && method != "thread/read" {
			ws.Write(yes(id))
		} else if id > 0 {
			fmt.Fprintf(ws, `{"id":%d,"result":{"thread":{"id":"seen","cwd":"/w","status":{"type":"idle"}}}}`, id)
			read <- method
		}
	})
	r.rebind = func(string) error { return nil }
	older := func(id, status string) { // /resume
		r.told("thread/status/changed", json.RawMessage(`{"threadId":"`+id+`","status":{"type":"`+status+`"}}`))
	}
	started := func(id string) { // /new
		r.told("thread/started", json.RawMessage(`{"thread":{"id":"`+id+`","cwd":"/w","status":{"type":"idle"}}}`))
	}
	in := func(want, what string) {
		t.Helper()
		r.settle()
		if id, _, _ := r.now(); id != want {
			t.Errorf("%s: the session is in %q, not %q", what, id, want)
		}
	}
	older("a", "idle")
	started("b")
	in("b", "/resume, then /new")
	started("c")
	older("d", "idle")
	in("d", "/new, then /resume")
	older("e", "idle")
	older("f", "idle")
	in("f", "/resume twice")
	older("g", "idle")
	older("g", "notLoaded")
	in("f", "one that is closed again")
	older("h", "idle")
	if _, err := r.New(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	in("", "/resume, then a reset")
}

// Until Codex has answered, and until the launcher can go along, both are tried again.
func TestGoingAlongLater(t *testing.T) {
	busy := true
	r := beside(t, func(ws *websocket.Conn, id int, method string) {
		if busy && method == "thread/read" {
			fmt.Fprintf(ws, `{"id":%d,"error":{"code":%d,"message":"overloaded"}}`, id, overloaded)
		} else if method == "thread/read" {
			fmt.Fprintf(ws, `{"id":%d,"result":{"thread":{"id":"y","cwd":"/w","status":{"type":"idle"}}}}`, id)
		} else if id > 0 {
			ws.Write(yes(id))
		}
	})
	var said []string
	held := errors.New("another launcher has that session")
	r.rebind, r.warn = func(string) error { return held }, func(line string) { said = append(said, line) }
	r.told("thread/status/changed", json.RawMessage(`{"threadId":"y","status":{"type":"idle"}}`))
	if r.settle() {
		t.Error("Codex had no time, and nobody asks it again")
	}
	busy = false
	for range 3 {
		if id, _, _ := r.now(); r.settle() || r.watches() {
			t.Errorf("in %q: it goes on without the launcher", id)
		}
	}
	if len(said) != 0 {
		t.Errorf("said at once: %q", said)
	}
	r.since = time.Now().Add(-time.Minute)
	for range 3 {
		r.settle()
	}
	if len(said) != 1 || !strings.Contains(said[0], held.Error()) {
		t.Errorf("after a while it says %q", said)
	}
	held = nil
	if id, _, _ := r.now(); !r.settle() || !r.watches() || id != "y" {
		t.Errorf("the session is in %q", id)
	}
}

func TestALateWatch(t *testing.T) {
	left := make(chan bool, 1)
	r := beside(t, func(ws *websocket.Conn, id int, method string) {
		switch method {
		case "thread/resume":
			ws.Write([]byte(`{"method":"thread/started","params":{"thread":{"id":"y","cwd":"/w","status":{"type":"idle"}}}}`))
		case "thread/unsubscribe":
			left <- true
		}
		if id > 0 {
			ws.Write(yes(id))
		}
	})
	r.watched, r.rebind = false, func(string) error { return nil }
	r.watch(t.Context(), "x")
	if id, _, _ := r.now(); id != "y" || r.watches() {
		t.Fatalf("the session is in %q", id)
	}
	r.settle()
	if len(left) != 1 {
		t.Error("the old one is still watched")
	}
}

func TestLostTools(t *testing.T) {
	r, _ := opened(t)
	if _, err := r.New(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	p := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	tools := func() (all []struct {
		Of  string
		Pid int
	}) {
		for _, one := range events(t, "tools") {
			all = append(all, struct {
				Of  string
				Pid int
			}{})
			if err := json.Unmarshal([]byte(one), &all[len(all)-1]); err != nil {
				t.Fatal(err)
			}
		}
		return all
	}
	eventually(t, "it has bus tools", func() bool { return len(tools()) == 1 })
	if err := syscall.Kill(tools()[0].Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, "they have ended", func() bool { return len(events(t, "tools ended")) == 1 })
	if err := r.StartTools(t.Context()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "they are there again", func() bool { all := tools(); return len(all) == 2 && all[1].Of == p.id })
}

// The model's commands have the server's environment, and call the bus with it.
func TestTheServerHasTheSettings(t *testing.T) {
	_, h := opened(t)
	var has map[string]string
	if err := json.Unmarshal([]byte(events(t, "server has")[0]), &has); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"AGENT_BUS_SESSION_FILE": h.file, "NO_PROXY": "the-bus"} {
		if has[name] != want {
			t.Errorf("the server has %s=%q, not the launcher's", name, has[name])
		}
	}
}

func (r *Runtime) turnNow() string { _, _, turn := r.now(); return turn }

func TestAReset(t *testing.T) {
	r, h := opened(t)
	if _, err := r.New(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	p := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	p.says(t, "hold it")
	eventually(t, "it is watched", r.watches)
	p.Close()
	// For a moment the server takes nothing. That is no word on the conversation.
	refuse := filepath.Join(home(), "refuse")
	for _, method := range []string{"thread/read", "turn/interrupt"} {
		if err := os.WriteFile(refuse, []byte(method+` {"code":-32001,"message":"Server overloaded; retry later."}`), 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		if s, err := r.New(ctx, p.id); err == nil {
			t.Fatalf("a new one beside the old one: %v", s)
		}
		cancel()
	}
	time.AfterFunc(500*time.Millisecond, func() { os.Remove(refuse) })
	s, err := r.New(t.Context(), p.id)
	if err != nil || !strings.HasPrefix(s.ID, madeUp) {
		t.Fatalf("got %v, %v", s, err)
	}
	eventually(t, "the old conversation's bus tools end", func() bool { return len(events(t, "tools ended")) == 1 })
	if got := events(t, "asked"); !slices.ContainsFunc(got, func(one string) bool { return strings.Contains(one, "turn/interrupt "+p.id) }) {
		t.Errorf("its turn was left running: %q", got)
	}
	next := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	eventually(t, "the launcher is told of the new one", func() bool { return slices.Equal(h.all(), []string{p.id, next.id}) })
	if err := r.Deliver(t.Context(), next.id, launcher.Message{ID: "a2", Text: "two"}); err != nil {
		t.Error(err)
	}
	// The way back, when the launcher cannot go on with a new one.
	if _, err := r.Command(launcher.Session{ID: p.id}, []string{}, false); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the old one is watched again", r.watches)
	if err := r.Deliver(t.Context(), p.id, launcher.Message{ID: "a3", Text: "three"}); err != nil {
		t.Error(err)
	}
	if want := []string{p.id, next.id}; !slices.Equal(h.all(), want) {
		t.Errorf("bound to %q, want %q", h.all(), want)
	}
	if r.Tools() != launcher.ToolsServe {
		t.Error("the server's bus tools are asked to end")
	}
}

func TestAnOldConversation(t *testing.T) {
	r, h := opened(t)
	p := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	p.says(t, "one")
	other := sits(t, r, "thread/start", map[string]any{"cwd": "/elsewhere"})
	other.says(t, "two")
	p.Close()
	if _, err := r.New(t.Context(), p.id); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it is given up", func() bool { return len(events(t, "closed")) == 1 })
	known := h.all()
	list, err := r.Sessions(t.Context())
	if want := []launcher.Session{{ID: p.id, Title: "one"}}; err != nil || !reflect.DeepEqual(list, want) {
		t.Fatalf("got %v, %v", list, err)
	}
	writer := filepath.Join(home(), "writer")
	busy := func() {
		if err := os.WriteFile(writer, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	busy()
	if err := r.Watch(t.Context(), p.id); err == nil || !strings.Contains(err.Error(), "another Codex has that conversation open") {
		t.Fatalf("got %v", err)
	}
	busy()
	time.AfterFunc(300*time.Millisecond, func() { os.Remove(writer) })
	if err := r.Watch(t.Context(), p.id); err != nil {
		t.Fatal(err)
	}
	if err := r.Deliver(t.Context(), p.id, launcher.Message{ID: "a1", Text: "three"}); err != nil {
		t.Error(err)
	}
	if got := h.all(); !slices.Equal(got, known) {
		t.Errorf("the launcher was told what it knows: %q", got)
	}
}

func TestDeliver(t *testing.T) {
	r, _ := opened(t)
	if _, err := r.New(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	p := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	p.says(t, "hold it")
	eventually(t, "the turn is known", func() bool { return r.turnNow() != "" })
	n := 0
	deliver := func(ctx context.Context) error {
		n++
		return r.Deliver(ctx, p.id, launcher.Message{ID: "m", From: "#peer", Text: "the secret text"})
	}
	if err := deliver(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := events(t, "asked"); !strings.Contains(got[len(got)-1], "turn/steer") {
		t.Errorf("the running turn did not get it: %q", got)
	}
	refuse := filepath.Join(home(), "refuse")
	for _, c := range []struct{ says, want string }{
		{`turn/steer {"code":-32001,"message":"Server overloaded; retry later."}`, "later"},
		{`turn/steer {"code":-32600,"message":"x","data":{"codexErrorInfo":{"activeTurnNotSteerable":{"turnKind":"review"}}}}`, "later"},
		{`turn/steer {"code":-32603,"message":"failed to submit turn input: ActiveTurnNotSteerable { turn_kind: Compact }"}`, "later"},
		{`turn/steer {"code":-32600,"message":"no active turn to steer: the secret text"}`, "Codex refused it (-32600)"},
	} {
		if err := os.WriteFile(refuse, []byte(c.says), 0o600); err != nil {
			t.Fatal(err)
		}
		err := deliver(t.Context())
		if errors.Is(err, launcher.ErrNotNow) != (c.want == "later") || c.want != "later" && (err == nil || err.Error() != c.want) || err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", c.says, err)
		}
	}
	os.Remove(refuse)
	turnIs := func(id string) {
		r.mu.Lock()
		r.turn = id
		r.mu.Unlock()
	}
	turnIs("")
	if err := deliver(t.Context()); !errors.Is(err, launcher.ErrNotNow) {
		t.Errorf("a turn runs, nobody knows which: %v", err)
	}
	turnIs("turn-of-before") // it has ended, and this connection has not heard of it
	if err := deliver(t.Context()); !errors.Is(err, launcher.ErrNotNow) {
		t.Errorf("a wrong turn: %v", err)
	}
	if err := deliver(t.Context()); err != nil {
		t.Errorf("after a look at the right one: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := deliver(ctx); !errors.Is(err, launcher.ErrNotNow) {
		t.Errorf("before it is sent, when the session ends: %v", err)
	}
	if said := events(t, "said"); len(said) != 3 { // the person's, and two of ours
		t.Errorf("said %q", said)
	}
	if err := os.WriteFile(refuse, []byte("turn/steer now it dies"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := deliver(t.Context()); !errors.Is(err, launcher.ErrUnknown) {
		t.Errorf("sent, and never answered: %v", err)
	}
	select {
	case <-r.Down():
	case <-time.After(5 * time.Second):
		t.Fatal("the server's end went unnoticed")
	}
	if err := deliver(t.Context()); !errors.Is(err, launcher.ErrNotNow) {
		t.Errorf("without a server nothing is sent: %v", err)
	}
	if at, err := os.Stat(r.folder); err != nil || at.Mode().Perm() != 0o700 {
		t.Errorf("the socket asks for no password, so nobody else may reach it: %v, %v", at, err)
	}
	if err := r.Close(); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(r.folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket's folder is still there: %v", err)
	}
}

// Without a message it is gone when the terminal program's connection breaks. That
// one opens another, and the messages wait for it.
func TestAnEmptyConversationIsGone(t *testing.T) {
	r, h := opened(t)
	if _, err := r.New(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	p := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	eventually(t, "the launcher is told of it", func() bool { return len(h.all()) == 1 })
	p.Close()
	eventually(t, "it is gone", func() bool { _, status, _ := r.now(); return status == "notLoaded" })
	if err := r.Deliver(t.Context(), p.id, launcher.Message{ID: "a1", Text: "one"}); !errors.Is(err, launcher.ErrNotNow) {
		t.Errorf("got %v", err)
	}
	if cmd, err := r.Command(launcher.Session{ID: p.id}, []string{}, false); err != nil || slices.Contains(cmd.Args, "resume") {
		t.Errorf("a crash before the first message, and then: %v, %v", cmd, err)
	}
	next := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	eventually(t, "the launcher is told of the next", func() bool { return slices.Equal(h.all(), []string{p.id, next.id}) })
	if err := r.Deliver(t.Context(), next.id, launcher.Message{ID: "a1", Text: "one"}); err != nil {
		t.Error(err)
	}
	// A reset finds nothing to stop in one that is gone.
	if _, err := r.New(t.Context(), next.id); err != nil {
		t.Fatal(err)
	}
	last := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	last.Close()
	eventually(t, "it is gone", func() bool { _, status, _ := r.now(); return status == "notLoaded" })
	if _, err := r.New(t.Context(), last.id); err != nil {
		t.Error(err)
	}
}

func TestTheMarker(t *testing.T) {
	r, h := opened(t)
	if _, err := r.New(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	p := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	p.says(t, "hold it")
	eventually(t, "it is watched", r.watches)
	eventually(t, "the turn is known", func() bool { return r.turnNow() != "" })
	hears := func(text string) {
		t.Helper()
		if err := r.Deliver(t.Context(), p.id, launcher.Message{ID: text, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	// Asked on the launcher's connection, the answer comes after all that it was told.
	rests := func() {
		t.Helper()
		eventually(t, "the turn ends", func() bool { turns, err := r.running(t.Context(), p.id); return err == nil && len(turns) == 0 })
	}
	shows := func(marks ...string) bool { return slices.Equal(h.shown(), marks) }
	helper := sits(t, r, "thread/start", map[string]any{"cwd": r.dir, "parentThreadId": p.id})
	helper.says(t, "ask")
	eventually(t, "the helper asks", func() bool {
		is, err := get[struct {
			Thread struct {
				Status struct{ ActiveFlags []string }
			}
		}](t.Context(), r.client, askWait, "thread/read", map[string]any{"threadId": helper.id})
		return err == nil && len(is.Thread.Status.ActiveFlags) == 1
	})
	hears("enough")
	rests()
	p.says(t, "answer it waits 🟥🟥🟥|no, it goes on")
	rests()
	if !shows("") {
		t.Fatalf("only the last answer counts, and no helper's question: %q", h.shown())
	}
	p.says(t, "answer nearly|it waits 🟥🟥🟥\n")
	rests()
	if !shows("", launcher.MarkStop) {
		t.Fatalf("it waits for the person: %q", h.shown())
	}
	want := []string{"", launcher.MarkStop, "", launcher.MarkAsk}
	p.says(t, "choose")
	eventually(t, "it asks the person", func() bool { return shows(want...) })
	hears("yes")
	want = append(want, "")
	eventually(t, "it goes on", func() bool { return shows(want...) })
	hears("enough")
	rests()
	want = append(want, launcher.MarkAsk)
	p.says(t, "ask")
	eventually(t, "it waits for an approval", func() bool { return shows(want...) })
	if err := p.ask(t.Context(), askWait, "turn/interrupt", map[string]any{"threadId": p.id, "turnId": r.turnNow()}, nil); err != nil {
		t.Fatal(err)
	}
	rests()
	if want = append(want, ""); !shows(want...) {
		t.Fatalf("the person has stopped it, and nobody is asked any more: %q", h.shown())
	}
}

// Codex 0.180.0 lets the model ask beside its turn, which goes on: no flag of the
// conversation tells of it. The answer comes as a message of the person's.
func TestAQuestionBesideTheTurn(t *testing.T) {
	item := func(thread, item string) string {
		return `item/completed {"threadId":"` + thread + `","turnId":"1","item":` + item + `}`
	}
	asks := func(titles ...string) string {
		var questions []map[string]any
		for _, title := range titles {
			questions = append(questions, map[string]any{"title": title, "options": []string{"Red", "Blue"}})
		}
		text, _ := json.Marshal(questions)
		return `{"type":"agentMessage","id":"call_1","text":"Which?\n- Red\n- Blue","phase":"final_answer","delivery":"async","questions":` + string(text) + `}`
	}
	says := func(text string) string {
		quoted, _ := json.Marshal(text)
		return item("x", `{"type":"userMessage","id":"m","clientId":null,"content":[{"type":"text","text":`+string(quoted)+`,"text_elements":[]}]}`)
	}
	const answer = `{"answer":"Blue","question":"Which?","questionItemId":"[\"request_user_input_async\",\"call_1\",0]"}`
	replies := func(json string) string {
		return says("<send_user_message_question_reply>\n" + json + "\n</send_user_message_question_reply>")
	}
	question, reply := item("x", asks("Which?")), replies("["+answer+"]")
	const (
		begins   = `turn/started {"threadId":"x","turn":{"id":"2","status":"inProgress"}}`
		ends     = `turn/completed {"threadId":"x","turn":{"id":"1","status":"completed"}}`
		active   = `thread/status/changed {"threadId":"x","status":{"type":"active","activeFlags":[]}}`
		approval = `thread/status/changed {"threadId":"x","status":{"type":"active","activeFlags":["waitingOnApproval"]}}`
		idle     = `thread/status/changed {"threadId":"x","status":{"type":"idle"}}`
		other    = `thread/started {"thread":{"id":"y","cwd":"/w","status":{"type":"idle"}}}`
		crash    = "" // the terminal program ends and is started again
		none     = launcher.MarkNone
		ask      = launcher.MarkAsk
		stop     = launcher.MarkStop
	)
	for what, c := range map[string]struct{ told, shown []string }{
		"it is answered":                 {[]string{question, reply, active}, []string{ask, none}},
		"an answer without brackets":     {[]string{question, replies(answer)}, []string{ask, none}},
		"the turn ends":                  {[]string{question, ends, active}, []string{ask, none}},
		"the turn ends with the marker":  {[]string{question, item("x", `{"type":"agentMessage","text":"I wait 🟥🟥🟥"}`), ends, idle}, []string{ask, stop}},
		"another turn":                   {[]string{question, begins, active}, []string{ask, none}},
		"nothing runs any more":          {[]string{question, idle, active}, []string{ask, none}},
		"the conversation is closed":     {[]string{question, `thread/closed {"threadId":"x"}`, active}, []string{ask, none}},
		"another conversation":           {[]string{question, other}, []string{ask, none}},
		"a turn in another conversation": {[]string{question, other, strings.Replace(active, `"x"`, `"y"`, 1)}, []string{ask, none}},
		"a crash":                        {[]string{question, crash, active}, []string{ask, none}},
		"a crash with an approval open":  {[]string{question, approval, crash}, []string{ask}},
		"one after the other":            {[]string{question, reply, question, reply}, []string{ask, none, ask, none}},
		"two are open":                   {[]string{question, question, reply, active}, []string{ask}},
		"both are answered":              {[]string{question, question, reply, reply}, []string{ask, none}},
		"two in one message":             {[]string{item("x", asks("Which?", "And why?")), reply}, []string{ask}},
		"two in one answer":              {[]string{question, question, replies("[" + answer + "," + answer + "]")}, []string{ask, none}},
		"an approval ends first":         {[]string{question, approval, active, reply}, []string{ask, none}},
		"an approval is still open":      {[]string{question, approval, reply}, []string{ask}},
		"an approval ends last":          {[]string{question, approval, reply, active}, []string{ask, none}},
		"other messages":                 {[]string{question, item("x", `{"type":"agentMessage","text":"I go on","questions":null}`), says("from #peer: <send_user_message_question_reply>[]")}, []string{ask}},
		"a message without the field":    {[]string{item("x", `{"type":"agentMessage","text":"I go on"}`), says("go on")}, nil},
		"the field in another form":      {[]string{item("x", `{"type":"agentMessage","text":"I wait 🟥🟥🟥","questions":"x"}`), ends}, []string{stop}},
		"a helper's":                     {[]string{item("helper", asks("Which?"))}, nil},
	} {
		h := &held{}
		r := &Runtime{dir: "/w", id: "x", watched: true, status: "active", turn: "1", mark: h.mark, woken: make(chan struct{}, 1), open: map[string]bool{"x": true}, server: &runtimeserver.Server{}}
		for _, one := range c.told {
			if one == crash {
				if _, err := r.Command(launcher.Session{ID: "x"}, nil, false); err != nil {
					t.Fatal(err)
				}
				continue
			}
			method, params, _ := strings.Cut(one, " ")
			if !json.Valid([]byte(params)) {
				t.Fatal(params)
			}
			r.told(method, json.RawMessage(params))
		}
		if got := h.shown(); !slices.Equal(got, c.shown) {
			t.Errorf("%s: the tab shows %q, not %q", what, got, c.shown)
		}
	}
}

// A reset knows its conversation only by the ID that New has made up. That one stands for
// the first conversation that the terminal program opens then, never for another one.
func TestTitlesAfterAReset(t *testing.T) {
	r, _ := opened(t)
	old := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	old.says(t, "old words")
	eventually(t, "it is watched", r.watches)
	if err := r.SetTitle(t.Context(), old.id, "the person's"); err != nil {
		t.Fatal(err)
	}
	old.Close()
	fresh, err := r.New(t.Context(), old.id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Title(t.Context(), fresh.ID); !errors.Is(err, launcher.ErrNotNow) {
		t.Errorf("before it is open: %v", err)
	}
	p := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	p.says(t, "new words")
	eventually(t, "the new one is watched", r.watches)
	if got, err := r.Title(t.Context(), fresh.ID); got != "new words" || err != nil {
		t.Errorf("it is called %q, %v", got, err)
	}
	if err := r.SetTitle(t.Context(), fresh.ID, "goes along"); err != nil {
		t.Error(err)
	}
	if got, err := r.Title(t.Context(), p.id); got != "goes along" || err != nil {
		t.Errorf("then it is called %q, %v", got, err)
	}
	sits(t, r, "thread/resume", map[string]any{"threadId": old.id})
	eventually(t, "the old one is watched again", func() bool { id, _, _ := r.now(); return id == old.id && r.watches() })
	if err := r.SetTitle(t.Context(), fresh.ID, "goes along"); !errors.Is(err, launcher.ErrElsewhere) {
		t.Errorf("in another one: %v", err)
	}
	if got, err := r.Title(t.Context(), old.id); got != "the person's" || err != nil {
		t.Errorf("the old one is called %q, %v", got, err)
	}
}

func TestTitles(t *testing.T) {
	r, _ := opened(t)
	if _, err := r.New(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	p := sits(t, r, "thread/start", map[string]any{"cwd": r.dir})
	is := func(want string, no error) {
		t.Helper()
		if got, err := r.Title(t.Context(), p.id); got != want || !errors.Is(err, no) {
			t.Errorf("got %q, %v; want %q, %v", got, err, want, no)
		}
	}
	is("", launcher.ErrNotNow)
	if err := r.SetTitle(t.Context(), p.id, "too early"); !errors.Is(err, launcher.ErrNotNow) {
		t.Errorf("without a message Codex may have nowhere to keep it: %v", err)
	}
	p.says(t, "hold it")
	eventually(t, "it is watched", r.watches)
	is("hold it", nil) // Codex's own
	if err := r.SetTitle(t.Context(), p.id, "#codex/x"); err != nil {
		t.Error(err)
	}
	is("#codex/x", nil)
	if err := p.ask(t.Context(), askWait, "thread/name/set", map[string]any{"threadId": p.id, "name": "the person's"}, nil); err != nil {
		t.Fatal(err)
	}
	is("the person's", nil)
	if got, err := r.Title(t.Context(), "another"); !errors.Is(err, launcher.ErrNotNow) {
		t.Errorf("not the session's: %q, %v", got, err)
	}
	refuse := filepath.Join(home(), "refuse")
	for says, later := range map[string]bool{
		`{"code":-32001,"message":"Server overloaded; retry later."}`: true,
		`{"code":-32600,"message":"thread name must not be empty"}`:   false,
	} {
		if err := os.WriteFile(refuse, []byte("thread/name/set "+says), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := r.SetTitle(t.Context(), p.id, "x"); err == nil || errors.Is(err, launcher.ErrNotNow) != later {
			t.Errorf("%s: %v", says, err)
		}
	}
	if err := os.WriteFile(refuse, []byte("thread/read now it dies"), 0o600); err != nil {
		t.Fatal(err)
	}
	is("", launcher.ErrNotNow)
}

// beside is a runtime with a conversation, whose server's words are the test's own.
func beside(t *testing.T, says func(ws *websocket.Conn, id int, method string)) *Runtime {
	t.Helper()
	var r *Runtime
	c, err := Dial(t.Context(), answering(t, says), func(method string, params json.RawMessage) { r.told(method, params) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	r = &Runtime{client: c, dir: "/w", id: "x", watched: true, status: "idle", woken: make(chan struct{}, 1), open: map[string]bool{}}
	return r
}

func TestAMessageDoesNotWaitForATitle(t *testing.T) {
	asked, ended := make(chan bool, 1), make(chan error, 1)
	r := beside(t, func(ws *websocket.Conn, id int, method string) {
		if method == "thread/read" {
			asked <- true // and gets no answer
		} else if id > 0 {
			ws.Write(yes(id))
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	go func() {
		_, err := r.Title(ctx, "x")
		ended <- err
	}()
	<-asked
	if err := r.Deliver(t.Context(), "x", launcher.Message{ID: "m", Text: "one"}); err != nil {
		t.Error(err)
	}
	if len(ended) != 0 {
		t.Error("the message has waited for the title")
	}
	cancel()
	if err := <-ended; !errors.Is(err, launcher.ErrNotNow) {
		t.Errorf("got %v", err)
	}
}

// Without an answer a title is asked for once. More would fill the socket of a server
// that takes nothing in, and the write that gets stuck then ends the connection.
func TestATitleNeverEndsTheSession(t *testing.T) {
	asked, goOn := make(chan bool, 5000), make(chan struct{})
	r := beside(t, func(ws *websocket.Conn, id int, method string) {
		if method == "thread/read" {
			asked <- true
			<-goOn
		}
		if id > 0 {
			ws.Write(yes(id))
		}
	})
	for range 2000 {
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		if _, err := r.Title(ctx, "x"); !errors.Is(err, launcher.ErrNotNow) {
			t.Fatalf("got %v", err)
		}
		cancel()
	}
	close(goOn)
	select {
	case <-r.Down():
		t.Fatal("the title has ended the connection")
	default:
	}
	eventually(t, "the title is asked for again when the server goes on", func() bool { _, err := r.Title(t.Context(), "x"); return err == nil })
	if len(asked) != 2 {
		t.Errorf("a server that hangs was asked %d times", len(asked)-1)
	}
}

func TestAnOldCodexIsNotStarted(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("STAND_IN_VERSION", "0.150.0")
	r := NewRuntime(os.Args[0], t.TempDir(), Args{}, nil, os.Environ(), func(line string) { t.Error("it says " + line) })
	defer r.Close()
	err := r.Open(t.Context(), launcher.Place{Tools: os.Args[0], Settings: []string{"AGENT_BUS_SESSION_FILE=" + filepath.Join(t.TempDir(), "bus-env.json")}})
	if err == nil || !strings.Contains(err.Error(), "AB_LAUNCHER=old") || len(events(t, "server")) != 0 {
		t.Errorf("got %v, and %q", err, events(t, "server"))
	}
}

// Nobody has to think that such a conversation is not open yet.
func TestASilentCodexHasNoTitle(t *testing.T) {
	r := &Runtime{id: "x", watched: true, client: &Client{}}
	r.client.silent.Store(true)
	if _, err := r.titled("x"); !errors.Is(err, launcher.ErrSilent) || !errors.Is(err, launcher.ErrNotNow) {
		t.Errorf("got %v", err)
	}
}
