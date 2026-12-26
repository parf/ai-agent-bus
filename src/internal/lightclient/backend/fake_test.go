package backend

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

const helper = "serve-test-backend"

// TestMain lets this test program start itself as a real, separate backend.
func TestMain(m *testing.M) {
	if len(os.Args) >= 3 && os.Args[1] == helper {
		o := options(link.Place{Dir: os.Args[2]})
		if len(os.Args) == 4 {
			o.Idle, _ = time.ParseDuration(os.Args[3])
		}
		o.Log = os.Stderr
		if err := New(o).Run(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func options(p link.Place) Options {
	return Options{Place: p, Open: openFake, Face: func(s *Session) Face { return &fakeFace{s: s} },
		Idle: 300 * time.Millisecond, ReadAfter: time.Millisecond, HeldRetry: 30 * time.Millisecond, HeldGrace: 500 * time.Millisecond, StopWait: 3 * time.Second}
}

// fakeBus is a daemon as far as a backend can tell: it knows tokens and hands
// each inbox message over once. It is served over HTTP so that a backend in
// another process can use it.
type fakeBus struct {
	addr string
	mu   sync.Mutex
	name map[string]string   // token -> name
	box  map[string][]string // name -> queued envelopes
	asks map[string]int      // token -> who asked
	took []string            // names whose inbox was read, one per read
	open map[string]int      // name -> inbox reads waiting now
	news chan struct{}       // closed when a message is queued
	say  string              // who's error body, when set
	held map[string]bool     // names somebody else reads
	slow time.Duration       // before it says so
	next []int               // statuses for the next reads, before anything else
	hold chan struct{}       // the next who waits for it
}

func newBus(t *testing.T, names ...string) *fakeBus {
	b := &fakeBus{addr: filepath.Join(scratch(t), "bus.sock"), name: map[string]string{}, box: map[string][]string{}, asks: map[string]int{}, open: map[string]int{}, news: make(chan struct{})}
	for _, n := range names {
		b.name[token(n)] = n
	}
	l, err := net.Listen("unix", b.addr)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: b}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return b
}

func token(name string) string { return "secret-of-" + strings.Trim(name, "#") }

func (b *fakeBus) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tok := r.Header.Get("Token")
	b.mu.Lock()
	name := b.name[tok]
	if r.URL.Path == "/who" {
		b.asks[tok]++
		say, hold := b.say, b.hold
		b.hold = nil
		b.mu.Unlock()
		if hold != nil {
			<-hold
		}
		if say != "" {
			http.Error(w, say, 500)
		} else if name == "" {
			http.Error(w, "no", 401)
		} else {
			io.WriteString(w, name)
		}
		return
	}
	if r.URL.Path == "/ended" {
		for b.open[name] > 0 && r.Context().Err() == nil {
			b.mu.Unlock()
			time.Sleep(time.Millisecond)
			b.mu.Lock()
		}
		b.mu.Unlock()
		return
	}
	if len(b.next) > 0 {
		code := b.next[0]
		b.next = b.next[1:]
		b.mu.Unlock()
		http.Error(w, "as told", code)
		return
	}
	if b.held[name] {
		slow := b.slow
		b.mu.Unlock()
		time.Sleep(slow)
		http.Error(w, "held", 409)
		return
	}
	b.took = append(b.took, name)
	b.open[name]++
	defer func() { b.mu.Lock(); b.open[name]--; b.mu.Unlock() }()
	for r.Context().Err() == nil {
		if q := b.box[name]; len(q) > 0 {
			b.box[name] = q[1:]
			b.mu.Unlock()
			io.WriteString(w, q[0])
			return
		}
		news := b.news
		b.mu.Unlock()
		select {
		case <-news:
		case <-r.Context().Done():
			return
		}
		b.mu.Lock()
	}
	b.mu.Unlock()
}

func (b *fakeBus) send(to string, ids ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range ids {
		b.box[to] = append(b.box[to], fmt.Sprintf(`{"id":%q,"message_id":%[1]q,"from":"#sender@h","to":%[2]q}`, id, to))
	}
	close(b.news)
	b.news = make(chan struct{})
}

func (b *fakeBus) queued(name string) int { b.mu.Lock(); defer b.mu.Unlock(); return len(b.box[name]) }
func (b *fakeBus) waiting() (n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, one := range b.open {
		n += one
	}
	return n
}
func (b *fakeBus) reads() int { b.mu.Lock(); defer b.mu.Unlock(); return len(b.took) }

type fakeClient struct {
	fault string // where it panics
	http  *http.Client
	token link.Secret
}

func openFake(a link.Attach) (Client, error) {
	if a.Description == "panic in open" {
		panic("open with " + a.Token.Reveal())
	}
	return &fakeClient{a.Description, &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", a.Addr)
	}}}, a.Token}, nil
}

func (c *fakeClient) get(ctx context.Context, path string) ([]byte, error) {
	r, _ := http.NewRequestWithContext(ctx, "GET", "http://bus"+path, nil)
	r.Header.Set("Token", c.token.Reveal())
	resp, err := c.http.Do(r)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	switch {
	case err != nil:
		return nil, err
	case resp.StatusCode == 401:
		return nil, ErrCredential
	case resp.StatusCode == 409:
		return nil, ErrHeld
	case resp.StatusCode != 200:
		return nil, errors.New(string(body))
	}
	return body, nil
}
func (c *fakeClient) Who(ctx context.Context) (string, error) {
	if c.fault == "panic in who" {
		panic("who with " + c.token.Reveal())
	}
	b, err := c.get(ctx, "/who")
	return string(b), err
}
func (c *fakeClient) Take(ctx context.Context, _ string) (Taken, error) {
	b, err := c.get(ctx, "/take")
	if err != nil {
		if ctx.Err() != nil { // like the real one, it is back only when the bus has ended the read
			ended, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			_, _ = c.get(ended, "/ended")
		}
		return Taken{}, err
	}
	return Taken{Envelope: b, Heard: true}, nil
}
func (c *fakeClient) Confirm(context.Context, string) error { return nil }
func (c *fakeClient) Follow(Client)                         {}
func (c *fakeClient) Close() {
	if c.fault == "panic in close" {
		panic("close with " + c.token.Reveal())
	}
	c.http.CloseIdleConnections()
}

type fakeFace struct {
	s     *Session
	after func(string)
}

type call struct {
	ID     *int   `json:"id"`
	Method string `json:"method"`
	Text   string `json:"text"`
}

// process is what a backend can see of whoever started it.
type process struct {
	PID   int
	Env   []string
	Dir   string
	Files []string
	Core  string
	Dump  bool
}

func (f *fakeFace) Respond(ctx context.Context, m []byte) []byte {
	var c call
	_ = json.Unmarshal(m, &c)
	if c.ID == nil {
		if c.Method == "block" {
			<-ctx.Done()
			if c.Text == "a moment more" {
				time.Sleep(goneWait / 2)
			}
		}
		return nil
	}
	var out any = f.s.Attach().Name
	switch c.Method {
	case "panic":
		panic("fault with " + f.s.Attach().Token.Reveal())
	case "slow":
		select {
		case <-time.After(200 * time.Millisecond):
		case <-ctx.Done():
		}
	case "wait": // for as long as text says, or its end
		d, _ := time.ParseDuration(c.Text)
		select {
		case <-time.After(d):
		case <-ctx.Done():
		}
	case "later": // save, a moment after a rename
		select {
		case <-time.After(1500 * time.Millisecond):
		case <-ctx.Done():
		}
		k, v, _ := strings.Cut(c.Text, "=")
		out = fmt.Sprint(f.s.Save(link.Change{Key: k, Value: []byte(v)}))
	case "linger": // a call that takes a moment to notice its end
		<-ctx.Done()
		time.Sleep(500 * time.Millisecond)
	case "held":
		out = f.s.InboxHeld()
	case "after": // text says how
		done := func(string) {}
		if f.after != nil {
			done = f.after
		}
		if AfterAnswer(ctx, func(context.Context) { done(c.Text) }) {
			out = "asked"
		}
		if c.Text == "too large" {
			out = strings.Repeat("b", link.MaxMessage)
		}
	case "pause": // for as long as text says
		d, _ := time.ParseDuration(c.Text)
		ctx, cancel := context.WithTimeout(ctx, d)
		defer cancel()
		out = fmt.Sprint(f.s.PauseInbox(ctx))
	case "reattach":
		f.s.Reattach()
		time.Sleep(50 * time.Millisecond) // its answer comes after Stopping and Quiet
	case "deaf": // a call that never notices its end
		time.Sleep(4 * time.Second)
	case "stuck":
		<-ctx.Done()
	case "big":
		out = strings.Repeat("b", 1<<20)
	case "save":
		k, v, _ := strings.Cut(c.Text, "=")
		out = fmt.Sprint(f.s.Save(link.Change{Key: k, Value: []byte(v)}))
	case "state":
		v, ok := f.s.State(c.Text)
		out = fmt.Sprintf("%s %v", v, ok)
	case "process":
		p := process{PID: os.Getpid(), Env: os.Environ()}
		p.Dir, _ = os.Getwd()
		if runtime.GOOS == "linux" {
			entries, _ := os.ReadDir("/proc/self/fd")
			for _, e := range entries {
				to, _ := os.Readlink("/proc/self/fd/" + e.Name())
				p.Files = append(p.Files, to)
			}
			sort.Strings(p.Files)
			limits, _ := os.ReadFile("/proc/self/limits")
			for _, l := range strings.Split(string(limits), "\n") {
				if strings.HasPrefix(l, "Max core file size") {
					p.Core = strings.Join(strings.Fields(l)[4:6], " ")
				}
			}
			p.Dump = dumpable()
		}
		out = p
	}
	b, _ := json.Marshal(map[string]any{"id": *c.ID, "result": out})
	return b
}

func (f *fakeFace) Notice(text string) []byte {
	b, _ := json.Marshal(map[string]string{"notice": text})
	return b
}

func (f *fakeFace) Render(envelope []byte, again bool) ([]byte, []link.Change) {
	var e struct{ ID string }
	_ = json.Unmarshal(envelope, &e)
	if e.ID == "poison" {
		panic("cannot show " + string(envelope))
	}
	if e.ID == "huge" {
		return make([]byte, link.MaxMessage+1), nil
	}
	return []byte(`{"method":"notifications/claude/channel","params":` + string(envelope) + `}`),
		[]link.Change{{Key: "route/" + e.ID, Value: []byte("reply to " + e.ID)}}
}

// cut is where a connector loses its connection in a delivery.
type cut int

const (
	never cut = iota
	beforeWrite
	afterWrite
	stalled // no cut: the message has come and is never written
	holding // no cut: the message is written and never confirmed
)

// session is a connector with a runtime behind it: what the runtime was
// written, and the state kept for the next backend.
type session struct {
	t      *testing.T
	a      link.Attach
	block  link.Block
	cut    cut // in a delivery
	late   cut // in an answer to confirm
	closed chan struct{}
	unsent uint64 // the answer not confirmed, when late is holding

	c    *net.UnixConn
	conn *link.Conn
	id   int

	mu       sync.Mutex
	shown    []string // inbox messages the runtime was written
	answers  map[int]json.RawMessage
	refused  *link.Refused
	bye      bool
	byes     int
	notices  []string
	stopping bool
}

func (s *session) attach(p link.Place, command ...string) *session {
	s.t.Helper()
	c, err := p.Dial(command...)
	if err != nil {
		s.t.Fatal(err)
	}
	return s.over(c)
}

// over attaches on c and restores the state. A refusal is left in s.refused.
func (s *session) over(c *net.UnixConn) *session {
	s.c, s.conn, s.closed = c, link.New(c, link.Connector), make(chan struct{})
	s.mu.Lock()
	s.answers, s.refused, s.bye, s.stopping = map[int]json.RawMessage{}, nil, false, false
	s.mu.Unlock()
	if s.a.Level == 0 {
		s.a.Level = link.Level
	}
	_ = s.conn.Attach(s.a)
	p, err := s.conn.Next()
	if err == nil && p.Type == link.TypeAttached {
		for _, ch := range s.block.Entries() {
			_ = s.conn.State(ch)
		}
		_ = s.conn.Signal(link.TypeRestored)
		go s.listen()
		return s
	}
	if err == nil && p.Type == link.TypeRefused {
		r, _ := link.Decode[link.Refused](p)
		s.refused = &r
	}
	c.Close()
	close(s.closed)
	return s
}

func (s *session) listen() {
	defer close(s.closed)
	defer s.c.Close()
	var pending []link.Change
	var answering string
	var confirm uint64
	for {
		p, err := s.conn.Next()
		if err != nil {
			return
		}
		switch p.Type {
		case link.TypeState:
			ch, err := s.conn.Change(p)
			if err != nil {
				return
			}
			if p.Delivery != 0 {
				pending = append(pending, ch)
			} else if err := s.block.Apply(ch); err != nil {
				s.t.Errorf("%s: a change the connector cannot keep: %v", s.a.Name, err)
			}
		case link.TypeAnswer:
			a, err := link.Decode[link.Answer](p)
			if err != nil {
				s.t.Error(err)
			}
			answering, confirm = string(a.ID), a.Seq
		case link.TypeMessage:
			seq := p.Delivery
			m, err := s.conn.Collect(p, link.MaxMessage)
			if err != nil {
				return
			}
			if seq != 0 {
				if s.cut == beforeWrite {
					return
				}
				if s.cut == stalled {
					pending = nil
					continue
				}
				var n struct{ Params struct{ ID, To string } }
				_ = json.Unmarshal(m, &n)
				if n.Params.To != s.a.Name {
					s.t.Errorf("%s was shown a message for %s", s.a.Name, n.Params.To)
				}
				if err := s.block.Apply(pending...); err != nil {
					s.t.Errorf("%s: a delivery's state: %v", s.a.Name, err)
				}
				pending = nil
				s.mu.Lock()
				s.shown = append(s.shown, n.Params.ID)
				s.mu.Unlock()
				if s.cut == afterWrite {
					return
				}
				if s.cut != holding {
					_ = s.conn.Confirm(seq)
				}
				continue
			}
			var a struct {
				Notice string
				ID     int
				Result json.RawMessage
				Error  json.RawMessage
			}
			_ = json.Unmarshal(m, &a)
			if a.Notice != "" {
				s.mu.Lock()
				s.notices = append(s.notices, a.Notice)
				s.mu.Unlock()
				continue
			}
			if answering != fmt.Sprint(a.ID) {
				s.t.Errorf("answer %d was announced as %q", a.ID, answering)
			}
			answering = ""
			if confirm != 0 && s.late == beforeWrite {
				return
			}
			s.mu.Lock()
			if s.answers[a.ID] = a.Result; a.Error != nil {
				s.answers[a.ID] = a.Error
			}
			if confirm != 0 && s.late == holding {
				s.unsent = confirm
			}
			s.mu.Unlock()
			if confirm != 0 && s.late == never {
				_ = s.conn.Confirm(confirm)
			}
		case link.TypeRefused:
			r, _ := link.Decode[link.Refused](p)
			s.mu.Lock()
			s.refused = &r
			s.mu.Unlock()
			return
		case link.TypeStopping:
			s.mu.Lock()
			s.stopping = true
			s.mu.Unlock()
			_ = s.conn.Signal(link.TypeQuiet)
		case link.TypeBye:
			s.mu.Lock()
			s.bye = true
			s.byes++
			s.mu.Unlock()
		}
	}
}

func (s *session) initialized() *session {
	_ = s.conn.Message([]byte(`{"method":"notifications/initialized"}`))
	return s
}

func (s *session) request(method, text string) int {
	s.id++
	m, _ := json.Marshal(call{&s.id, method, text})
	_ = s.conn.Message(m)
	return s.id
}

func (s *session) answer(id int) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.answers[id]
	return string(a), ok
}

// cancel says that the runtime wants no answer to a request any more.
func (s *session) cancel(id int) {
	_ = s.conn.Message(fmt.Appendf(nil, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":%d}}`, id))
}

// ask sends one request and waits for its answer.
func (s *session) ask(method, text string) string {
	s.t.Helper()
	id := s.request(method, text)
	eventually(s.t, method+" answered", func() bool { _, ok := s.answer(id); return ok })
	a, _ := s.answer(id)
	return a
}

func (s *session) seen() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.shown, " ")
}

func (s *session) wait(what string, done chan struct{}) {
	s.t.Helper()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		s.t.Fatalf("%s: %s did not happen", s.a.Name, what)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not in time: %s", what)
		}
	}
}

// scratch is a private directory with a path short enough for a socket.
func scratch(t *testing.T) string {
	d, err := os.MkdirTemp("", "lc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func connector(t *testing.T, bus *fakeBus, name string) *session {
	return &session{t: t, a: link.Attach{Name: name, Attachment: rand.Text(), Token: link.NewSecret(token(name)), Addr: bus.addr, Dir: "/", Runtime: "claude"}}
}

type syncLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *syncLog) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// running is a backend in this process.
type running struct {
	*Backend
	place link.Place
	stop  context.CancelFunc
	left  chan struct{}
	log   *syncLog
}

func serve(t *testing.T, change func(*Options)) *running {
	t.Helper()
	return serveAs(t, change, link.PeerUID)
}

func serveAs(t *testing.T, change func(*Options), peer func(*net.UnixConn) (int, error)) *running {
	t.Helper()
	r := &running{place: link.Place{Dir: filepath.Join(scratch(t), "client")}, left: make(chan struct{}), log: &syncLog{}}
	o := options(r.place)
	o.Idle, o.Log = time.Minute, r.log
	if change != nil {
		change(&o)
	}
	if err := os.MkdirAll(r.place.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: r.place.Socket(), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	r.Backend = New(o)
	r.peer = peer
	ctx, cancel := context.WithCancel(context.Background())
	r.stop = cancel
	go func() {
		defer close(r.left)
		if err := r.Serve(ctx, l); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() { cancel(); <-r.left })
	return r
}
