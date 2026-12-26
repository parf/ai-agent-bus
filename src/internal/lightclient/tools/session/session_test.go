package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/backend"
	"github.com/parf/ai-agent-bus/internal/lightclient/delivery"
	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// fake is a session of which only the state is real. It notes, in order, what
// was done to it and what its bus and its launcher were asked.
type fake struct {
	attach  link.Attach
	client  backend.Client
	held    bool
	renamed bool
	pause   error

	mu    sync.Mutex
	block link.Block
	did   []string
	after func(context.Context)

	d      *delivery.Delivery
	server *mcp.Server
}

func (s *fake) note(what string) { s.mu.Lock(); defer s.mu.Unlock(); s.did = append(s.did, what) }
func (s *fake) done() string     { s.mu.Lock(); defer s.mu.Unlock(); return strings.Join(s.did, ", ") }

func (s *fake) Attach() link.Attach           { return s.attach }
func (s *fake) Client() backend.Client        { return s.client }
func (s *fake) InboxHeld() bool               { return s.held }
func (s *fake) Reader(f func(backend.Client)) { f(s.client) }
func (s *fake) Entries() []link.Change        { s.mu.Lock(); defer s.mu.Unlock(); return s.block.Entries() }
func (s *fake) State(key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.block.Get(key)
}
func (s *fake) Save(c link.Change) error         { s.mu.Lock(); defer s.mu.Unlock(); return s.block.Apply(c) }
func (s *fake) Notify([]byte) error              { return nil }
func (s *fake) Logf(format string, args ...any)  { s.note("log: " + fmt.Sprintf(format, args...)) }
func (s *fake) PauseInbox(context.Context) error { s.note("pause"); return s.pause }
func (s *fake) Renamed() bool                    { return s.renamed }
func (s *fake) Reattach()                        { s.note("reattach") }

// serve plays a daemon and a launcher at one address.
func serve(t *testing.T, handle http.HandlerFunc) string {
	d := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/identity" {
			io.WriteString(w, `{"protocol":1,"protocol_min":1}`)
			return
		}
		handle(w, r)
	}))
	t.Cleanup(d.Close)
	return d.URL
}

func open(t *testing.T, name, addr string, change func(*link.Attach)) *fake {
	t.Helper()
	a := link.Attach{Name: name, Addr: addr, Token: link.NewSecret("token of " + name), Runtime: "claude",
		ControlAddr: addr, Control: link.NewSecret("control of " + name), ResetProof: link.NewSecret("proof of " + name), SwitchesAccount: true}
	if change != nil {
		change(&a)
	}
	c, err := delivery.Open(a)
	check(t, err)
	t.Cleanup(c.Close)
	s := &fake{attach: a, client: c}
	s.d = delivery.New(s)
	x := &tools{s, s.d, func(ctx context.Context, do func(context.Context)) bool { s.note("after"); s.after = do; return true }}
	s.server, err = mcp.New(mcp.Options{Name: name, Tools: x.all(), Refuse: s.d.Refusal})
	check(t, err)
	return s
}

// push is a message that Claude has been written.
func (s *fake) push(t *testing.T, envelope []byte) {
	t.Helper()
	_, gains := s.d.Face(s.server).Render(envelope, false)
	s.mu.Lock()
	defer s.mu.Unlock()
	check(t, s.block.Apply(gains...))
}

// ask gives a tool's whole result, or nil when the call gets no answer.
func (s *fake) ask(t *testing.T, ctx context.Context, name string, args any) any {
	t.Helper()
	line, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	check(t, err)
	out := s.server.Respond(ctx, line)
	if out == nil {
		return nil
	}
	var v struct{ Result any }
	check(t, json.Unmarshal(out, &v))
	return v.Result
}

// text is a tool's answer, an error marked by a leading "!".
func (s *fake) text(t *testing.T, name string, args any) string {
	t.Helper()
	m, _ := s.ask(t, t.Context(), name, args).(map[string]any)
	if m == nil {
		return "no answer"
	}
	said := m["content"].([]any)[0].(map[string]any)["text"].(string)
	if m["isError"] == true {
		said = "!" + said
	}
	return said
}

type reply struct {
	Status, Wait int
	Body         string
}

// replies is one reply, or several to be given one after the other.
type replies []reply

func (r *replies) UnmarshalJSON(b []byte) error {
	if b[0] == '[' {
		return json.Unmarshal(b, (*[]reply)(r))
	}
	*r = make(replies, 1)
	return json.Unmarshal(b, &(*r)[0])
}

type asked struct {
	Auth   string            `json:"auth"`
	Method string            `json:"method"`
	Path   string            `json:"path"`
	Query  map[string]string `json:"query"`
	Body   any               `json:"body"`
}

var (
	timeLeft = regexp.MustCompile(`^\d+(\.\d+)?ms$`)
	pushedAt = regexp.MustCompile(`(already pushed at )[^,]+`)
	callTag  = regexp.MustCompile(`call-[0-9A-Z]{26}`)
)

func (a *asked) tidy() {
	m, _ := a.Body.(map[string]any)
	if a.Path == "/send" { // an envelope's empty fields say nothing
		for k, v := range m {
			if v == "" || v == "0001-01-01T00:00:00Z" {
				delete(m, k)
			}
		}
	}
	if m["proof"] == "proof of #face@test" {
		m["proof"] = "proof"
	}
	if a.Auth == "Bearer control of #face@test" {
		a.Auth = "Bearer control"
	}
}

// The examples are how today's face answered, recorded by
// src/mcp/light-catalogue.ts. One session has them all, in their order.
func TestEveryExampleIsAnsweredAsTodaysFaceAnswersIt(t *testing.T) {
	var examples []struct {
		Name    string
		Args    json.RawMessage
		Replies map[string]replies
		Pushed  []json.RawMessage
		Asked   []asked
		Answer  any
	}
	data, err := os.ReadFile("testdata/examples.json")
	check(t, err)
	check(t, json.Unmarshal(data, &examples))
	var mu sync.Mutex
	var got []asked
	at := 0
	s := open(t, "#face@test", serve(t, func(w http.ResponseWriter, r *http.Request) {
		a := asked{Method: r.Method, Path: r.URL.Path, Auth: r.Header.Get("Authorization")}
		for k, v := range r.URL.Query() {
			if k == "wait" && timeLeft.MatchString(v[0]) {
				continue
			}
			if a.Query == nil {
				a.Query = map[string]string{}
			}
			a.Query[k] = callTag.ReplaceAllString(v[0], "TAG")
		}
		body, _ := io.ReadAll(r.Body)
		if len(body) > 0 {
			_ = json.Unmarshal(callTag.ReplaceAll(body, []byte("TAG")), &a.Body)
		}
		a.tidy()
		mu.Lock()
		got = append(got, a)
		given := examples[at].Replies[r.URL.Path]
		if len(given) == 0 {
			t.Errorf("%d %s: %s was not expected", at, examples[at].Name, r.URL)
			given = replies{{}}
		} else if len(given) > 1 {
			examples[at].Replies[r.URL.Path] = given[1:]
		}
		mu.Unlock()
		time.Sleep(time.Duration(given[0].Wait) * time.Millisecond)
		w.WriteHeader(max(given[0].Status, 200))
		io.WriteString(w, given[0].Body)
	}), nil)
	tried := map[string]bool{}
	for i, e := range examples {
		mu.Lock()
		at, got = i, nil
		mu.Unlock()
		tried[e.Name], s.after = true, nil
		for _, m := range e.Pushed {
			s.push(t, m)
		}
		out, err := json.Marshal(s.ask(t, t.Context(), e.Name, e.Args))
		check(t, err)
		var result any
		check(t, json.Unmarshal(pushedAt.ReplaceAll(callTag.ReplaceAll(out, []byte("TAG")), []byte("${1}TIME")), &result))
		if s.after != nil {
			s.after(t.Context())
		}
		if !reflect.DeepEqual(result, e.Answer) {
			t.Errorf("%d %s %s\n got %v\nwant %v", i, e.Name, e.Args, result, e.Answer)
		}
		for j := range e.Asked {
			e.Asked[j].tidy()
		}
		mu.Lock()
		if len(got) != len(e.Asked) || len(got) > 0 && !reflect.DeepEqual(got, e.Asked) {
			t.Errorf("%d %s %s asked\n     %v\nwant %v", i, e.Name, e.Args, got, e.Asked)
		}
		mu.Unlock()
	}
	for _, x := range (&tools{}).all() {
		if !tried[x.Name] {
			t.Errorf("%s has no example", x.Name)
		}
	}
}

const sentTo = `{"message_id":"5e4d","from":"#a@h","to":"o@h","body":"","at":"2026-12-22T00:00:00Z"}`

func TestEverySessionActsAsItselfOnly(t *testing.T) {
	const sessions = 6
	var mu sync.Mutex
	seen := map[string]int{}
	addr := serve(t, func(w http.ResponseWriter, r *http.Request) {
		who := r.Header.Get("X-Agent-Bus-Token")
		if control := r.Header.Get("Authorization"); control != "" {
			who = control
			var body struct{ Name, Proof string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			if r.URL.Path == "/reset" && (body.Proof != "proof of "+body.Name || control != "Bearer control of "+body.Name) {
				t.Errorf("a reset of %s with %q and %q", body.Name, body.Proof, control)
			}
		}
		mu.Lock()
		seen[who]++
		mu.Unlock()
		if r.URL.Path == "/send" {
			io.WriteString(w, sentTo)
			return
		}
		io.WriteString(w, "[]")
	})
	var wg sync.WaitGroup
	for i := range sessions {
		s := open(t, fmt.Sprintf("#s%d@h", i), addr, nil)
		for _, call := range []string{"ab_ls", "ab_send", "ab_tab_title", "ab_reset"} {
			wg.Go(func() { s.ask(t, t.Context(), call, map[string]any{"to": "o", "text": "x"}) })
		}
	}
	wg.Wait()
	for i := range sessions {
		if bus, own := seen[fmt.Sprintf("token of #s%d@h", i)], seen[fmt.Sprintf("Bearer control of #s%d@h", i)]; bus != 2 || own != 2 {
			t.Errorf("session %d asked the bus %d times and its launcher %d times as itself, of 2 and 2: %v", i, bus, own, seen)
		}
	}
}

func TestAResetIsCommittedOnlyOnceItsAnswerIsOut(t *testing.T) {
	status := 200
	var s *fake
	addr := serve(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "commit") {
			s.note("commit " + string(body))
			w.WriteHeader(204)
			return
		}
		s.note("arm")
		w.WriteHeader(status)
		io.WriteString(w, "the-id\n")
	})
	s = open(t, "#a@h", addr, nil)
	if said := s.text(t, "ab_reset", nil); !strings.HasPrefix(said, "reset accepted") || s.done() != "arm, after" {
		t.Fatalf("%s after: %s", said, s.done())
	}
	s.after(t.Context())
	if s.done() != `arm, after, commit {"commit":"the-id"}` {
		t.Errorf("then: %s", s.done())
	}

	status = 409
	s = open(t, "#a@h", addr, nil)
	if said := s.text(t, "ab_reset", nil); said != "!not reset: the-id\n" || s.done() != "arm" {
		t.Errorf("refused: %s after: %s", said, s.done())
	}

	// A context that is no request's is never answered, so nothing follows it.
	status = 200
	s = open(t, "#a@h", addr, nil)
	server, err := mcp.New(mcp.Options{Name: "#a@h", Tools: Tools(s, s.d)})
	check(t, err)
	s.server = server
	if said := s.text(t, "ab_reset", nil); !strings.HasSuffix(said, "Nothing was reset.") || !strings.HasPrefix(said, "!") || s.done() != "arm" {
		t.Errorf("with no request: %s after: %s", said, s.done())
	}
}

func TestACancelledResetIsNotCommitted(t *testing.T) {
	for range 20 { // the cancel comes with the launcher's answer, on either side of it
		ctx, cancel := context.WithCancel(t.Context())
		s := open(t, "#a@h", serve(t, func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, "the-id")
			w.(http.Flusher).Flush()
			cancel()
		}), nil)
		x := &tools{s, s.d, func(ctx context.Context, _ func(context.Context)) bool {
			if ctx.Err() != nil {
				s.note("after")
			}
			return true
		}}
		r, err := x.reset(ctx, mcp.Args{})
		if s.done() != "" || err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("a cancelled reset went on: %v %v, %s", r, err, s.done())
		}
	}
}

func TestAnAnswerProvesTheChannelBeforeItIsSent(t *testing.T) {
	for _, tool := range []string{"ab_reply", "ab_receipt"} {
		var s *fake
		proven := func() bool { _, ok := s.State("channel/proven"); return ok }
		at := false
		s = open(t, "#a@h", serve(t, func(w http.ResponseWriter, r *http.Request) {
			at = proven()
			http.Error(w, `{"error":"no","kind":"acl"}`, 403)
		}), nil)
		s.push(t, []byte(`{"message_id":"m1","from":"#b@h","to":"#a@h","body":"x","at":"2026-12-22T00:00:00Z"}`))
		if proven() {
			t.Fatal("proven by nothing")
		}
		if said := s.text(t, tool, map[string]string{"message_id": "m1", "text": "x", "kind": "ack"}); said != "!bus said 403 (acl): no" {
			t.Errorf("%s: %s", tool, said)
		}
		if !at {
			t.Errorf("%s was sent before the channel was proven", tool)
		}
	}
}

func TestARenameReadsNothingMeanwhileAndIsProvedAgain(t *testing.T) {
	for name, c := range map[string]struct {
		status     int
		pause      error
		said, done string
	}{
		"renamed":   {200, nil, "the launcher's words", "pause, rename as control of #a@h, reattach"},
		"refused":   {400, nil, "!the launcher's words", "pause, rename as control of #a@h, reattach"},
		"not still": {200, errors.New("too slow"), "!the inbox did not come to rest: too slow. No address was changed.", "pause, reattach"},
	} {
		t.Run(name, func(t *testing.T) {
			var s *fake
			s = open(t, "#a@h", serve(t, func(w http.ResponseWriter, r *http.Request) {
				s.note("rename as " + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
				w.WriteHeader(c.status)
				io.WriteString(w, "the launcher's words")
			}), nil)
			s.pause = c.pause
			if said := s.text(t, "ab_rename", map[string]string{"name": "n"}); said != c.said || s.done() != c.done {
				t.Errorf("%s\ndid %s", said, s.done())
			}
		})
	}
}

func TestAHeldInboxIsSaidByEveryTool(t *testing.T) {
	s := open(t, "#a@h", serve(t, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("%s was asked", r.URL) }), nil)
	s.held = true
	for _, x := range (&tools{}).all() {
		if said := s.text(t, x.Name, map[string]string{"to": "o", "text": "x", "message_id": "m", "kind": "ack", "topic": "t"}); !strings.HasPrefix(said, "!Error: #a@h is already read by another session") {
			t.Errorf("%s: %s", x.Name, said)
		}
	}
	if s.done() != "" {
		t.Errorf("did %s", s.done())
	}
}

func TestWithoutALauncherNothingIsAskedOfOne(t *testing.T) {
	other := serve(t, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("%s was asked", r.URL) })
	bare := func(a *link.Attach) { a.ControlAddr, a.Control = "", link.NewSecret("") }
	for tool, want := range map[string]string{
		"ab_rename":    "!Restart the ab-* launcher to enable coordinated renaming; this older launcher cannot move its inbox reader. No address was changed.",
		"ab_reset":     "!ab_reset needs an ab-* launcher; this session has none. Nothing was reset.",
		"ab_tab_title": "!the tab label needs an ab-* launcher; this session has none",
	} {
		s := open(t, "#a@h", other, bare)
		if said := s.text(t, tool, nil); said != want || s.done() != "" {
			t.Errorf("%s: %s; did %s", tool, said, s.done())
		}
	}
	s := open(t, "#a@h", other, func(a *link.Attach) { a.SwitchesAccount = false })
	if said := s.text(t, "ab_reset", map[string]int{"account": 2}); !strings.HasPrefix(said, "!this launcher cannot move a session to another account") {
		t.Errorf("account: %s", said)
	}
	s = open(t, "#a@h", other, func(a *link.Attach) { a.ResetProof = link.NewSecret("") })
	if said := s.text(t, "ab_reset", nil); !strings.HasPrefix(said, "!this session was started by an older launcher") || !strings.HasSuffix(said, "Nothing was reset.") {
		t.Errorf("without a reset proof: %s", said)
	}
}

func TestTheControlCredentialStaysOnThisMachine(t *testing.T) {
	elsewhere := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("a redirect was followed with %q", r.Header.Get("Authorization"))
	})
	here := serve(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, elsewhere+"/label", 307) })
	for _, addr := range []string{here, "http://192.0.2.1:1", "http://localhost.example:1", "https://127.0.0.1:1", "http://localhost:1"} {
		start := time.Now()
		s := open(t, "#a@h", here, func(a *link.Attach) { a.ControlAddr = addr })
		if said := s.text(t, "ab_tab_title", nil); !strings.HasPrefix(said, "!") || time.Since(start) > 2*time.Second {
			t.Errorf("%s: %s", addr, said)
		}
	}
}

// The daemon may hand a message over just as its call is cancelled. It has left
// the inbox and the call gets no answer.
func TestAMessageForACancelledCallIsStillShown(t *testing.T) {
	const m = `{"message_id":"m1","from":"#b@h","to":"#a@h","topic":"t","body":"x","at":"2026-12-22T00:00:00Z"}`
	for tool, args := range map[string]map[string]string{"ab_call": {"to": "o", "text": "x"}, "ab_consume": {"topic": "t"}} {
		ctx, cancel := context.WithCancel(t.Context())
		s := open(t, "#a@h", serve(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/send" {
				io.WriteString(w, sentTo)
				return
			}
			if !r.URL.Query().Has("topic") {
				w.WriteHeader(204)
				return
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(m)))
			io.WriteString(w, m[:20])
			w.(http.Flusher).Flush()
			cancel()
			time.Sleep(50 * time.Millisecond)
			io.WriteString(w, m[20:])
		}), nil)
		s.ask(t, ctx, tool, args)
		next, stop := context.WithTimeout(t.Context(), 5*time.Second)
		if shown, err := s.client.Take(next, ""); string(shown.Envelope) != m {
			t.Errorf("%s: the session is shown %q, %v", tool, shown.Envelope, err)
		}
		stop()
	}
}

func TestACallThatCannotBeAnsweredIsNotSent(t *testing.T) {
	const no = "!Error: #o@h may not answer #a@h, so nothing was sent: the Allow of #a@h does not admit #o@h, or #o@h is not active. Use ab_send instead if you need no answer."
	const late = "no answer within 150ms: the bus accepted 5e4d for #o@h. The work may have been done; check before you send it again."
	for may, want := range map[string]string{`{"who":"#o@h","may_send":false}`: no, `{"who":"#o@h","may_send":true}`: late, `{}`: late} {
		sent := make(chan struct{}, 9)
		s := open(t, "#a@h", serve(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/send":
				sent <- struct{}{}
				io.WriteString(w, strings.Replace(sentTo, "o@h", "#o@h", 1))
			case "/lookup":
				io.WriteString(w, `{"name":"#o@h","kind":"agent"}`)
			case "/may-send":
				io.WriteString(w, may)
			case "/consume":
				time.Sleep(200 * time.Millisecond)
				w.WriteHeader(204)
			}
		}), nil)
		said := s.text(t, "ab_call", map[string]string{"to": "#o", "text": "x", "wait": "150ms"})
		if !strings.HasPrefix(said, want) || (len(sent) == 0) != (want == no) {
			t.Errorf("%s: sent %d: %s", may, len(sent), said)
		}
	}
}

func TestTheAnswerCheckIsPartOfTheWait(t *testing.T) {
	var sent, read atomic.Int32
	s := open(t, "#a@h", serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/send":
			sent.Add(1)
			io.WriteString(w, strings.Replace(sentTo, "o@h", "#o@h", 1))
		case "/lookup":
			<-r.Context().Done()
		case "/consume":
			wait, _ := time.ParseDuration(r.URL.Query().Get("wait"))
			if r.URL.Query().Has("tag") && read.Load() < sent.Load() {
				read.Add(1) // the call's first read: there was time left for it
			}
			select {
			case <-time.After(wait):
			case <-r.Context().Done():
			}
			w.WriteHeader(204)
		}
	}), nil)
	// The check takes 200 ms of a long wait, and half of a short one.
	for wait, most := range map[string]time.Duration{"600ms": 720 * time.Millisecond, "100ms": 170 * time.Millisecond} {
		start := time.Now()
		said := s.text(t, "ab_call", map[string]string{"to": "#o", "text": "x", "wait": wait})
		if took := time.Since(start); took > most || !strings.HasPrefix(said, "no answer within "+wait) {
			t.Errorf("%s took %v: %s", wait, took, said)
		}
	}
	if sent.Load() != 2 || read.Load() != 2 {
		t.Errorf("sent %d, read for %d", sent.Load(), read.Load())
	}
}

func TestAWaitIsReadAsTodaysFaceReadsIt(t *testing.T) {
	for text, want := range map[string]float64{"30s": 30000, " 1.5m ": 90000, "5ms": 5, "0s": 0} {
		if got, ok := millis(text); !ok || got != want {
			t.Errorf("%q is %v, %v", text, got, ok)
		}
	}
	bad := []string{"", "1", "1h", "-1s", "1 s", ".5s", "1.s", "1e3ms"}
	if i := slices.IndexFunc(bad, func(x string) bool { _, ok := millis(x); return ok }); i >= 0 {
		t.Errorf("%q was taken", bad[i])
	}
}
