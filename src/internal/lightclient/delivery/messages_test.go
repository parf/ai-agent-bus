package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/lightclient/backend"
	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/version"
)

// examples are messages with what today's face made of each; see
// testdata/examples.ts.
type examples struct {
	Name    string
	Session map[string]string
	At      time.Time
	Shown   []struct {
		Messages []json.RawMessage
		Pushed   []string
		Handed   []string // as Codex, OpenCode and agy get them
		Kept     []string
		Routes   []protocol.Envelope
	}
	Asks []struct {
		Message, Record json.RawMessage
		Runtime         *string // what the session says instead
		Answer          protocol.Envelope
	}
	Dropped struct {
		Message json.RawMessage
		Notice  json.RawMessage
		Sends   int
	}
}

func load(t *testing.T) (e examples) {
	t.Helper()
	data, err := os.ReadFile("testdata/examples.json")
	if err == nil {
		err = json.Unmarshal(data, &e)
	}
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// session is a Session of which nothing is real but its state.
type session struct {
	mu     sync.Mutex
	block  link.Block
	attach link.Attach
	client backend.Client
	broken error // what every Save answers
	held   bool
	told   []string // notifications
	log    []string
	clock  time.Time
	after  []func(context.Context) // what follows the answers not written yet
}

// again is a plain ab_consume whose answer is written.
func (s *session) again(d *Delivery) (string, bool) {
	text, ok := d.Again(context.Background())
	s.written()
	return text, ok
}

func (s *session) written() {
	after := s.after
	s.after = nil
	for _, do := range after {
		do(context.Background())
	}
}

func (s *session) Attach() link.Attach           { return s.attach }
func (s *session) Client() backend.Client        { return s.client }
func (s *session) InboxHeld() bool               { return s.held }
func (s *session) Reader(f func(backend.Client)) { f(s.client) }
func (s *session) Entries() []link.Change        { s.mu.Lock(); defer s.mu.Unlock(); return s.block.Entries() }
func (s *session) State(key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.block.Get(key)
}
func (s *session) Save(c link.Change) error { return s.apply(c) }
func (s *session) apply(c ...link.Change) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken != nil {
		return s.broken
	}
	return s.block.Apply(c...)
}
func (s *session) Notify(m []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.told = append(s.told, string(m))
	return nil
}
func (s *session) Logf(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = append(s.log, fmt.Sprintf(format, args...))
}

const faceToken = "0f1e2d3c4b5a-token-of-face"

// open is a session of today's examples on the bus at addr, and its face.
func open(t *testing.T, e examples, addr string) (*session, *Delivery, backend.Face) {
	t.Helper()
	a := link.Attach{Name: e.Name, Token: link.NewSecret(faceToken), Addr: addr, Runtime: e.Session["AGENT_BUS_RUNTIME"],
		Dir: e.Session["AGENT_BUS_CWD"], Description: e.Session["AGENT_BUS_DESCR"]}
	c, err := Open(a)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	c.(*Client).lookup = time.Minute // a busy machine is no reason to answer otherwise
	s := &session{attach: a, client: c, clock: e.At}
	d := New(s)
	d.now = func() time.Time { return s.clock }
	d.after = func(_ context.Context, do func(context.Context)) bool {
		s.after = append(s.after, do) // Again has d to itself meanwhile
		return true
	}
	server, err := mcp.New(mcp.Options{Name: e.Name})
	if err != nil {
		t.Fatal(err)
	}
	return s, d, d.Face(server)
}

func same(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s\n got %s\nwant %s", what, got, want)
	}
}

func TestMessagesAreShownAsTodaysFaceShowsThem(t *testing.T) {
	e := load(t)
	shown := 0
	for _, group := range e.Shown {
		s, d, f := open(t, e, "http://127.0.0.1:1")
		for i, envelope := range group.Messages {
			line, gains := f.Render(envelope, false)
			same(t, "pushed", string(line), group.Pushed[i])
			if err := s.apply(gains...); err != nil {
				t.Fatal(err)
			}
			shown++
		}
		for _, want := range group.Kept {
			got, _ := s.again(d)
			same(t, "given again", got, want)
		}
		if more, ok := s.again(d); ok {
			t.Errorf("one more was kept: %s", more)
		}
		for i, envelope := range group.Messages {
			var m protocol.Envelope
			if err := json.Unmarshal(envelope, &m); err != nil {
				t.Fatal(err)
			}
			r, ok := d.Route(m.ID)
			if want := group.Routes[i]; !ok || r.From != want.To || r.Topic != want.Topic || r.Tag != want.Tag {
				t.Errorf("%s is answered to %+v, want %+v", m.ID, r, want)
			}
		}
	}
	if shown < 75 {
		t.Errorf("only %d examples", shown)
	}
}

// Codex, OpenCode and agy get the text of today's launchers: whom it is from and
// where an answer belongs come first, so that nobody takes it for the person's.
func TestALauncherHandsTheTextOfToday(t *testing.T) {
	e := load(t)
	shown := 0
	for _, runtime := range []string{"codex", "opencode", "agy"} {
		for _, group := range e.Shown {
			s, d, f := open(t, e, "http://127.0.0.1:1")
			s.attach.Runtime = runtime
			for i, envelope := range group.Messages {
				var m protocol.Envelope
				if err := json.Unmarshal(envelope, &m); err != nil {
					t.Fatal(err)
				}
				line, gains := f.Render(envelope, false)
				var got map[string]string
				if err := json.Unmarshal(line, &got); err != nil || len(got) != 3 || strings.ContainsAny(got["message_id"]+got["from"], "\n\x1b") {
					t.Errorf("%s, %v", line, err)
				}
				same(t, "id", got["message_id"], ascii(m.ID))
				same(t, "from", got["from"], Label(m.From))
				same(t, "text", got["text"], group.Handed[i])
				if !strings.HasPrefix(got["text"], "from "+Label(m.From)) || m.Receipt == "" && !strings.Contains(got["text"], "\nReply to ") {
					t.Errorf("does not say whom it is from, or where an answer belongs: %q", got["text"])
				}
				if err := s.apply(gains...); err != nil {
					t.Fatal(err)
				}
				if r, ok := d.Route(m.ID); !ok || r.From != group.Routes[i].To {
					t.Errorf("%s is answered to %+v", m.ID, r)
				}
				shown++
			}
			if more, ok := s.again(d); ok {
				t.Errorf("kept, though the launcher has said that it arrived: %s", more)
			}
		}
	}
	if shown < 225 {
		t.Errorf("only %d examples", shown)
	}
}

func TestTheExamplesAreWhatTodaysFaceMakes(t *testing.T) {
	t.Parallel()
	want, err := os.ReadFile("testdata/examples.json")
	if err != nil {
		t.Fatal(err)
	}
	var said bytes.Buffer
	// Without its packages bun would fetch them, and leave them here.
	cmd := exec.CommandContext(t.Context(), "bun", "--no-install", "testdata/examples.ts")
	cmd.Stderr = &said
	got, err := cmd.Output()
	if err != nil {
		t.Fatalf("bun testdata/examples.ts, with the packages installed in src/mcp: %v\n%s", err, said.String())
	}
	if !bytes.Equal(got, want) {
		t.Error("today's face makes something else of them; if that is meant, in src/: bun internal/lightclient/delivery/testdata/examples.ts --write")
	}
}

// oneBus is a daemon with one record that notes what it is sent, and answers
// that with send.
func oneBus(t *testing.T, record json.RawMessage, send http.HandlerFunc) (addr string, sent func() []protocol.Envelope) {
	var mu sync.Mutex
	var got []protocol.Envelope
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/identity":
			fmt.Fprint(w, `{"protocol":1,"protocol_min":1}`)
		case "/lookup":
			if len(record) == 0 || string(record) == "null" {
				http.Error(w, "no", 404)
				return
			}
			w.Write(record)
		case "/send":
			var e protocol.Envelope
			if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
				t.Error(err)
			}
			mu.Lock()
			got = append(got, e)
			mu.Unlock()
			send(w, r)
		default:
			t.Errorf("asked for %s", r.URL)
			http.Error(w, "no", 404)
		}
	}))
	t.Cleanup(b.Close)
	return b.URL, func() []protocol.Envelope { mu.Lock(); defer mu.Unlock(); return got }
}

func TestASessionAskIsAnsweredAsTodaysFaceAnswersIt(t *testing.T) {
	e := load(t)
	for _, a := range e.Asks {
		addr, sent := oneBus(t, a.Record, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"message_id":"0123456789abcdef"}`) })
		e := e
		if a.Runtime != nil {
			e.Session = maps.Clone(e.Session)
			e.Session["AGENT_BUS_RUNTIME"] = *a.Runtime
		}
		s, d, _ := open(t, e, addr)
		var ask protocol.Envelope
		if err := json.Unmarshal(a.Message, &ask); err != nil {
			t.Fatal(err)
		}
		if !d.AnswerAsk(t.Context(), ask) || len(sent()) != 1 || len(s.told) != 0 {
			t.Errorf("%s: sent %d, told %q", ask.Ask, len(sent()), s.told)
			continue
		}
		got, want := sent()[0], a.Answer
		if len(got.Body) > 4096 {
			got.Body = fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(got.Body)))
		}
		want.Body = strings.ReplaceAll(want.Body, "{{version}}", version.String)
		same(t, ask.Ask, got.Body, want.Body)
		if got.To != want.To || got.Topic != want.Topic || got.Tag != want.Tag || got.Re != want.Re {
			t.Errorf("%s: answered to %+v, want %+v", ask.Ask, got, want)
		}
	}
	if len(e.Asks) < 21 {
		t.Errorf("only %d examples", len(e.Asks))
	}
	_, d, _ := open(t, e, "http://127.0.0.1:1")
	for what, m := range map[string]protocol.Envelope{
		"to another name": {To: "#other@test", Ask: "help"}, "a receipt": {To: e.Name, Ask: "help", Receipt: "ack"}, "a message": {To: e.Name, Body: "help"}} {
		if d.AnswerAsk(t.Context(), m) {
			t.Errorf("%s was taken for a question to this session", what)
		}
	}
}

func TestALostAnswerIsNotGivenTwice(t *testing.T) {
	e := load(t)
	for what, lose := range map[string]http.HandlerFunc{
		"cut":     func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"a proxy": func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "<html>\nno answer\u202e", 502) },
		"refused": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"error":"not for you","kind":"acl"}`, 403)
		},
		"an echo": func(w http.ResponseWriter, r *http.Request) { http.Error(w, "for "+r.Header.Get(api.HeaderToken), 502) },
	} {
		addr, sent := oneBus(t, nil, lose)
		s, d, _ := open(t, e, addr)
		var ask protocol.Envelope
		if err := json.Unmarshal(e.Dropped.Message, &ask); err != nil {
			t.Fatal(err)
		}
		ask.Body = "words of the asker"
		if !d.AnswerAsk(t.Context(), ask) || len(sent()) != e.Dropped.Sends || len(s.told) != 1 {
			t.Fatalf("%s: sent %d times, told %q", what, len(sent()), s.told)
		}
		var got, want struct {
			Method string
			Params struct {
				Content string
				Meta    map[string]string
			}
		}
		if json.Unmarshal([]byte(s.told[0]), &got) != nil || json.Unmarshal(e.Dropped.Notice, &want.Params) != nil {
			t.Fatal(s.told)
		}
		text := got.Params.Content
		if got.Method != "notifications/claude/channel" || !strings.HasPrefix(text, want.Params.Content) || len(text) < len(want.Params.Content)+3 ||
			strings.ContainsAny(text, "\n\u202e") || fmt.Sprint(got.Params.Meta) != fmt.Sprint(want.Params.Meta) {
			t.Errorf("%s: told %q, want %q and why", what, text, want.Params.Content)
		}
		if said := fmt.Sprint(s.told, s.log); strings.Contains(said, faceToken) || strings.Contains(said, ask.Body) {
			t.Errorf("%s: the token or the message is in %s", what, said)
		}
	}
}

// Half a surrogate pair never comes from the bus: Go's decoder replaces it.
func TestHalfACharacterIsShownAsTheReplacementCharacter(t *testing.T) {
	_, _, f := open(t, load(t), "http://127.0.0.1:1")
	line, _ := f.Render([]byte(`{"message_id":"m","from":"a","topic":"\ud800x","body":"b\udfffc","at":"now"}`), false)
	var n notification
	if err := json.Unmarshal(line, &n); err != nil {
		t.Fatal(err)
	}
	same(t, "content", n.Params.Content, "Message from agent-bus peer a:\n\nfrom a · id m · topic \"\\ufffdx\"\nReply to a · topic \"\\ufffdx\"\n\n> b\ufffdc")
	same(t, "topic", n.Params.Meta.Topic, `\ufffdx`)
}

// Whatever a sender writes, and wherever, each line is either marked as its own
// or has exactly the fields that we put there.
func TestNothingOfASenderPassesForOurs(t *testing.T) {
	_, _, f := open(t, load(t), "http://127.0.0.1:1")
	pieces := []string{"\n", "\r\n", "\r", "\u2028", "\u0085", "\v", " · ", "·", "> ", `"`, `\`, "\\u000a", "Reply to #x@h", "from #x@h", "id 0123456789abcdef", "deadline 2030-01-01T00:00:00.000Z",
		"receipt: ack", "agent-bus: ", "\u202e", "\x00", "\x1b[2K", "é", "😀", " ", "a", ", ", "roles owner", "\t"}
	r := rand.New(rand.NewPCG(1, 2))
	value := func(most int) (s string) {
		for range r.IntN(most) + 1 {
			s += pieces[r.IntN(len(pieces))]
		}
		return s
	}
	const word = `(?:[A-Za-z0-9._:@#/+=-]+|"(?:[ !#-\[\]-~]|\\u[0-9a-f]{4})*")`
	greeting := regexp.MustCompile(`^Message from agent-bus peer ` + word + `:$`)
	ack := regexp.MustCompile(`^receipt: ack — ` + word + ` received ` + word + `\. Not an answer; the answer is still to come\.$`)
	first := regexp.MustCompile(`^from ` + word + `( · roles ` + word + `(, ` + word + `)*)? · id ` + word + `( · topic ` + word + `)?( · tag ` + word + `)?$`)
	second := regexp.MustCompile(`^Reply to ` + word + `( · topic ` + word + `)?( · tag ` + word + `)?$`)
	for range 2000 {
		m := protocol.Envelope{ID: value(3), From: value(3), Topic: value(4), Tag: value(4), Body: value(12), Roles: []string{value(2)}}
		if r.IntN(2) == 0 {
			m.ReplyTo = &protocol.ReplyTo{Name: value(3), Topic: value(3), Tag: value(3)}
		}
		receipt := r.IntN(4) == 0
		if receipt {
			m.Receipt, m.Re = "ack", value(3)
		}
		line, _ := f.Render(encode(m), false)
		if bytes.ContainsAny(line, "\n\r") {
			t.Fatalf("more than one line: %q", line)
		}
		var n notification
		if err := json.Unmarshal(line, &n); err != nil {
			t.Fatal(err)
		}
		for _, v := range []string{n.Params.Meta.From, n.Params.Meta.Topic, n.Params.Meta.Tag, n.Params.Meta.Re} {
			if strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r > '~' }) {
				t.Fatalf("meta: %q", v)
			}
		}
		lines := strings.Split(n.Params.Content, "\n")
		ok := len(lines) > 4 && greeting.MatchString(lines[0]) && lines[1] == "" && first.MatchString(lines[2])
		if receipt {
			ok = ok && len(lines) == 5 && lines[3] == "" && ack.MatchString(lines[4])
		} else {
			ok = ok && len(lines) > 5 && second.MatchString(lines[3]) && lines[4] == ""
			for _, l := range lines[min(5, len(lines)):] {
				ok = ok && strings.HasPrefix(l, mark) && !strings.ContainsFunc(l, hidden)
			}
		}
		if !ok {
			t.Fatalf("%+v is shown as\n%s", m, n.Params.Content)
		}
		if text := strings.Split(Describe(m), "\n"); text[0] != lines[2] || text[1] != "" {
			t.Fatalf("a tool shows %q", text)
		}
	}
}
