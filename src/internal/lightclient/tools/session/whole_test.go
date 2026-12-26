package session

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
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
	"github.com/parf/ai-agent-bus/internal/lightclient/connector"
	"github.com/parf/ai-agent-bus/internal/lightclient/delivery"
	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

// This test goes the whole way: the real daemon, backend and connector, each
// of the last two in a process of its own. Only the launcher is played.

const asConnector, asBackend = "be-the-connector", "be-the-backend"

func TestMain(m *testing.M) {
	fail := func(err error) {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) != 3 { // not one of ours, which are given a place: never this account's own
		os.Exit(m.Run())
	}
	place := link.Place{Dir: os.Args[2]}
	switch os.Args[1] {
	case asConnector:
		exe, err := os.Executable()
		if err != nil {
			fail(err)
		}
		fail(connector.Run(connector.Config{Command: []string{exe, asBackend, place.Dir}, Place: place}))
	case asBackend:
		fail(backend.New(backend.Options{Place: place, Open: delivery.Open, Log: os.Stderr, Face: func(s *backend.Session) backend.Face {
			d := delivery.New(s)
			server, err := mcp.New(mcp.Options{Name: d.Name(), Tools: Tools(s, d), Refuse: d.Refusal, Log: s.Logf})
			if err != nil {
				panic(err)
			}
			return d.Face(server)
		}}).Run(context.Background()))
	}
	os.Exit(m.Run())
}

type whole struct {
	t      *testing.T
	addr   string
	tokens map[string]string
	file   string // the session's

	in io.Writer
	n  int

	mu    sync.Mutex
	lines []string // to the runtime
}

func (w *whole) said(what string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, l := range w.lines {
		if strings.Contains(l, what) {
			return l
		}
	}
	return ""
}

func (w *whole) until(what string) string {
	w.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if l := w.said(what); l != "" {
			return l
		}
	}
	w.t.Fatalf("the runtime never got %s", what)
	return ""
}

func (w *whole) call(tool string, args any) string {
	w.t.Helper()
	w.n++
	a, _ := json.Marshal(args)
	fmt.Fprintf(w.in, `{"jsonrpc":"2.0","id":"call %d","method":"tools/call","params":{"name":%q,"arguments":%s}}`+"\n", w.n, tool, a)
	return w.until(fmt.Sprintf(`"call %d"`, w.n))
}

// lists waits for a name in ab_ls, which leaves out a session between two reads.
func (w *whole) lists(name string) {
	w.t.Helper()
	said := ""
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if said = w.call("ab_ls", nil); strings.Contains(said, name) {
			return
		}
	}
	w.t.Errorf("ab_ls never has %s: %s", name, said)
}

func (w *whole) client(name string) *busclient.Client {
	c, err := busclient.New(busclient.Options{Addr: w.addr, Token: w.tokens[name]})
	check(w.t, err)
	w.t.Cleanup(c.Close)
	return c
}

// inbox is how many read a name's inbox, and how much waits there.
func (w *whole) inbox(name string) (readers, queued int) {
	raw, err := w.client(name).Lookup(w.t.Context(), name)
	var r protocol.Record
	if err != nil || json.Unmarshal(raw, &r) != nil || r.Readers == nil {
		w.t.Errorf("%s: %s %v", name, raw, err)
		return -1, -1
	}
	return *r.Readers, r.Queued
}

// session writes the file a launcher keeps, whole.
func (w *whole) session(name, control string) {
	data, _ := json.Marshal(map[string]string{"AGENT_BUS_NAME": name, "AGENT_BUS_TOKEN": w.tokens[name], "AGENT_BUS_ADDR": w.addr, "AGENT_BUS_RUNTIME": "claude",
		"AGENT_BUS_CONTROL_ADDR": control, "AGENT_BUS_CONTROL_TOKEN": "control", "AGENT_BUS_RESET_PROOF": "proof", "AGENT_BUS_RESET_ACCOUNT": "1"})
	check(w.t, os.WriteFile(w.file+".new", data, 0600))
	check(w.t, os.Rename(w.file+".new", w.file))
}

func newWhole(t *testing.T) *whole {
	tokens, err := auth.Load(memory.NewTokens())
	check(t, err)
	bus := core.New()
	srv := api.New(bus, tokens, "admin@h")
	t.Cleanup(srv.Close)
	h := httptest.NewUnstartedServer(srv.Handler())
	h.Config.ConnContext = api.ConnContext
	h.Config.ErrorLog = log.New(io.Discard, "", 0)
	h.Start()
	t.Cleanup(h.Close)
	w := &whole{t: t, addr: h.URL, tokens: map[string]string{}}
	for _, name := range []string{"#old@h", "#new@h", "#peer@h"} {
		_, err := bus.Register(protocol.Record{Kind: protocol.KindAgent, Name: name, Owner: "admin@h", Allow: []string{"*"}})
		check(t, err)
		w.tokens[name], err = tokens.Issue(name)
		check(t, err)
	}
	return w
}

// run starts the connector, as Claude does.
func (w *whole) run(root string) {
	exe, err := os.Executable()
	check(w.t, err)
	place := link.Place{Dir: filepath.Join(root, "client")}
	cmd := exec.Command(exe, asConnector, place.Dir)
	cmd.Env = []string{"HOME=" + root, "AGENT_BUS_SESSION_FILE=" + w.file}
	in, err := cmd.StdinPipe()
	check(w.t, err)
	out, err := cmd.StdoutPipe()
	check(w.t, err)
	cmd.Stderr = os.Stderr
	check(w.t, cmd.Start())
	w.in = in
	read := make(chan struct{})
	go func() {
		defer close(read)
		for r := bufio.NewReader(out); ; {
			l, err := r.ReadString('\n')
			if err != nil {
				return
			}
			w.mu.Lock()
			w.lines = append(w.lines, l)
			w.mu.Unlock()
		}
	}()
	w.t.Cleanup(func() {
		in.Close()
		<-read
		_ = cmd.Wait()
		text, _ := os.ReadFile(place.Log())
		if w.t.Failed() {
			w.t.Logf("the backend's log:\n%s", text)
		}
		var pid int // the backend outlives its sessions
		if _, after, ok := strings.Cut(string(text), ", pid "); ok {
			_, _ = fmt.Sscan(after, &pid)
		}
		if pid <= 1 || syscall.Kill(pid, syscall.SIGTERM) != nil {
			w.t.Errorf("no backend to stop: pid %d", pid)
		}
		for range 400 { // its directory goes next
			if syscall.Kill(pid, 0) != nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		w.t.Errorf("the backend, pid %d, did not leave", pid)
	})
	fmt.Fprintln(in, `{"jsonrpc":"2.0","id":"hello","method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{}}}`)
	w.until(`"hello"`)
	fmt.Fprintln(in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
}

// The answer comes later than an attachment is given to end, and the session works under
// its new name meanwhile.
func TestACallAnsweredLongAfterARename(t *testing.T) {
	t.Parallel()
	w := newWhole(t)
	root, err := os.MkdirTemp("", "lcw-") // a socket's path must be short
	check(t, err)
	t.Cleanup(func() { os.RemoveAll(root) })
	runs := filepath.Join(root, "runs", "one")
	check(t, os.MkdirAll(runs, 0700))
	w.file = filepath.Join(runs, "bus-env.json")
	var addr string
	launcher := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.session("#new@h", addr)
		io.WriteString(rw, "registered as #new@h")
	}))
	t.Cleanup(launcher.Close)
	addr = launcher.URL
	w.session("#old@h", addr)
	w.run(root)
	peer := w.client("#peer@h")
	fmt.Fprintln(w.in, `{"jsonrpc":"2.0","id":"open","method":"tools/call","params":{"name":"ab_call","arguments":{"to":"#peer@h","text":"question","wait":"60s"}}}`)
	asked, err := peer.Consume(t.Context(), busclient.Read{Wait: 5 * time.Second})
	if err != nil || asked == nil || asked.From != "#old@h" {
		t.Fatalf("the peer was asked %+v, %v", asked, err)
	}
	if said := w.call("ab_rename", map[string]string{"name": "n"}); !strings.Contains(said, "registered as #new@h") {
		t.Fatalf("renamed: %s", said)
	}
	renamed := time.Now()
	_, err = peer.Send(t.Context(), protocol.Envelope{To: "#new@h", Topic: "t", Body: "to the new name"})
	check(t, err)
	w.until("> to the new name")
	w.lists("#new@h")
	time.Sleep(time.Until(renamed.Add(6500 * time.Millisecond)))
	if said := w.said(`"open"`); said != "" {
		t.Fatalf("the open call ended before its answer: %s", said)
	}
	_, err = peer.Send(t.Context(), protocol.Envelope{To: asked.ReplyTo.Name, Topic: asked.ReplyTo.Topic, Tag: asked.ReplyTo.Tag, Body: "the answer"})
	check(t, err)
	if said := w.until(`"open"`); !strings.Contains(said, "the answer") {
		t.Errorf("the open call got %s", said)
	}
}

// It ends after the rename: the answer would come to a name that nobody here reads.
func TestAnUnansweredCallSaysWhereALateAnswerGoes(t *testing.T) {
	for _, renamed := range []bool{false, true} {
		s := &fake{attach: link.Attach{Name: "#a@h"}, renamed: renamed}
		text := (&tools{s: s}).lateAnswer("t", "g")
		if strings.Contains(text, "arrives on its own") == renamed || !strings.Contains(text, "topic t, tag g") || strings.Contains(text, "#a@h") != renamed {
			t.Errorf("renamed %v: %s", renamed, text)
		}
	}
}

func TestEveryCallEndsBeforeAnOldAttachmentDoes(t *testing.T) {
	for what, most := range map[string]time.Duration{"ab_call": callMost, "a big file": busclient.BigBudget(0, busclient.BigIdle)} {
		if most >= backend.OpenWait {
			t.Errorf("%s may take %s, and its attachment is cut after %s", what, most, backend.OpenWait)
		}
	}
}

func TestARenamedSessionReadsAndActsUnderItsNewNameAlone(t *testing.T) {
	w := newWhole(t)
	root, err := os.MkdirTemp("", "lcw-") // a socket's path must be short
	check(t, err)
	t.Cleanup(func() { os.RemoveAll(root) })
	runs := filepath.Join(root, "runs", "one")
	check(t, os.MkdirAll(runs, 0700))
	w.file = filepath.Join(runs, "bus-env.json")
	refuse := true
	var addr string
	committed := make(chan string, 1)
	launcher := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "Bearer control" {
			t.Errorf("%s with another credential", r.URL)
		}
		switch {
		case r.URL.Path == "/rename":
			if readers, _ := w.inbox("#old@h"); readers != 0 {
				t.Errorf("%d read the old name while it is given up", readers)
			}
			if refuse {
				http.Error(rw, "not now", 400)
				return
			}
			w.session("#new@h", addr)
			io.WriteString(rw, "registered as #new@h")
		case strings.Contains(string(body), "commit"):
			// The runtime has the answer by now, at most our reader is behind.
			for range 200 {
				if w.said("reset accepted") != "" {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			committed <- w.said("reset accepted")
		default:
			if !strings.Contains(string(body), `"account":3`) {
				t.Errorf("armed with %s", body)
			}
			io.WriteString(rw, "the-id")
		}
	}))
	t.Cleanup(launcher.Close)
	addr = launcher.URL
	w.session("#old@h", addr)
	w.run(root)
	peer := w.client("#peer@h")
	send := func(to, text string) string {
		t.Helper()
		sent, err := peer.Send(t.Context(), protocol.Envelope{To: to, Topic: "t", Body: text})
		check(t, err)
		return sent.ID
	}
	first := send("#old@h", "first")
	w.until("> first")
	if said := w.call("ab_consume", nil); !strings.Contains(said, "already pushed at") || !strings.Contains(said, first) {
		t.Fatalf("given again: %s", said)
	}

	if said := w.call("ab_rename", map[string]string{"name": "n"}); !strings.Contains(said, "not now") {
		t.Fatalf("refused: %s", said)
	}
	send("#old@h", "still here")
	w.until("> still here")
	// The next attachment knows of the first message only if it is still kept.
	if said := w.call("ab_consume", nil); !strings.Contains(said, "> still here") || strings.Contains(said, "more kept") {
		t.Errorf("given again: %s", said)
	}

	refuse = false
	if said := w.call("ab_rename", map[string]string{"name": "n"}); !strings.Contains(said, "registered as #new@h") {
		t.Fatalf("renamed: %s", said)
	}
	send("#old@h", "for nobody")
	send("#new@h", "second")
	w.until("> second")
	if readers, queued := w.inbox("#old@h"); readers != 0 || queued != 1 || w.said("for nobody") != "" {
		t.Errorf("the old name has %d readers and %d messages", readers, queued)
	}
	// What it was sent before is still answered, now under the new name.
	if said := w.call("ab_reply", map[string]string{"message_id": first, "text": "late answer"}); !strings.Contains(said, "replied to #peer@h") {
		t.Errorf("reply: %s", said)
	}
	m, err := peer.Consume(t.Context(), busclient.Read{Wait: 5 * time.Second})
	if err != nil || m == nil || m.From != "#new@h" || m.Topic != "t" || m.Body != "late answer" {
		t.Errorf("the peer got %+v, %v", m, err)
	}

	if said := w.call("ab_reset", map[string]int{"account": 3}); !strings.Contains(said, "on Claude account 3") {
		t.Errorf("reset: %s", said)
	}
	select {
	case said := <-committed:
		if said == "" {
			t.Error("the reset was committed before its answer reached the runtime")
		}
	case <-time.After(5 * time.Second):
		t.Error("the reset was never committed")
	}
}
