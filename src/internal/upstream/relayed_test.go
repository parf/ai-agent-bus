package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
)

// fieldRemote is a remote that says a release and takes "relayed" or refuses
// it, as releases before 1.1.27 do. Its state may change between messages.
type fieldRemote struct {
	*remote
	mu       sync.Mutex
	says     func(http.ResponseWriter, *http.Request) // its answer to /identity
	old      bool                                     // refuses the field
	sends    func(http.ResponseWriter, []byte) bool   // answers a send in its place when true
	bodies   []sent
	readings int
	answers  chan string // the ids that messages in the mount's inbox answer
}

func says(version string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"protocol":1,"protocol_min":1,"version":"` + version + `"}`))
	}
}

func newFieldRemote(t *testing.T, version string, old bool) *fieldRemote {
	t.Helper()
	f := &fieldRemote{remote: newRemote(t, "tok"), says: says(version), old: old, answers: make(chan string, 1)}
	f.answer.Store(func(w http.ResponseWriter, req *http.Request) bool {
		f.mu.Lock()
		answers, sends, refuses := f.says, f.sends, f.old
		f.mu.Unlock()
		switch req.URL.Path {
		case identityPath:
			if req.Header.Get(HeaderToken) != "" {
				t.Error("the question for the release carried the token")
			}
			f.mu.Lock()
			f.readings++
			f.mu.Unlock()
			answers(w, req)
			return true
		case sendPath:
			raw, _ := io.ReadAll(req.Body)
			var s sent
			if err := json.Unmarshal(raw, &s); err != nil {
				t.Error(err)
			}
			f.mu.Lock()
			f.bodies = append(f.bodies, s)
			f.mu.Unlock()
			if sends != nil && sends(w, raw) {
				return true
			}
			if refuses && bytes.Contains(raw, []byte(`"relayed"`)) {
				refuse(http.StatusBadRequest, `{"error":"bad json: unknown field \"relayed\"","kind":"malformed"}`)(w)
				return true
			}
			w.Write([]byte(`{"message_id":"ab"}`))
			return true
		case consumePath:
			select {
			case id := <-f.answers:
				w.Write([]byte(`{"tag":"` + req.URL.Query().Get("tag") + `","re":"` + id + `","body":"pong"}`))
			case <-time.After(20 * time.Millisecond):
				w.WriteHeader(http.StatusNoContent)
			}
			return true
		}
		return false
	})
	return f
}

func (u *Upstream) linkOf(prefix string) *link {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.links[prefix]
}

func (f *fieldRemote) be(version string, old bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.says, f.old = says(version), old
}

// took hands over what was seen since the last time: the sends as marked or
// plain, and how often the release was asked for.
func (f *fieldRemote) took() (string, []sent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	marks := []string{}
	for _, s := range f.bodies {
		marks = append(marks, map[bool]string{true: "marked", false: "plain"}[s.Relayed])
	}
	bodies := f.bodies
	line := fmt.Sprintf("%s, %d readings", strings.Join(marks, " "), f.readings)
	f.bodies, f.readings = nil, 0
	return line, bodies
}

// What the journal says of a remote and "relayed".
const (
	olderLine = "mount g: the remote is older than 1.1.27, so its messages go without the relayed field; update the remote"
	hidesLine = "mount g: the remote refused a message and its version cannot be read; if it is older than 1.1.27, update it"
	againLine = "mount g: the remote takes the relayed field again"
)

// remote is what the journal says of the remote, in its order.
func (j *journal) remote() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	var lines []string
	for _, line := range j.lines {
		if strings.Contains(line, "the remote ") {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// mounted is u holding f as g, online, with no probe due while a test runs.
func (f *fieldRemote) mounted(t *testing.T, j *journal, limit time.Duration, more ...func(*Options)) (*Upstream, func(ports.Outbound) error) {
	t.Helper()
	o := fast(j, nil)
	o.Every, o.Timeout = time.Hour, limit
	for _, set := range more {
		set(&o)
	}
	u := New(o)
	t.Cleanup(u.Close)
	m := ports.Mount{Prefix: "g", Addr: f.URL, Pin: f.pin(), Token: "tok", Gen: 1}
	u.Hold([]ports.Mount{m})
	eventually(t, "online", func() bool { return u.State("g") == ports.MountOnline })
	return u, func(out ports.Outbound) error {
		out.To = "#mail@r"
		ctx, cancel := context.WithCancel(context.Background())
		if out.Wait > 0 {
			ctx, cancel = context.WithTimeout(ctx, out.Wait)
		}
		defer cancel()
		return u.Forward(ctx, m, out, func(string) error { return nil })
	}
}

// Every message goes marked, in one request, whatever its caller stated: an
// ask and a call too. An answer that comes back has no mark.
func TestEveryForwardIsMarkedRelayed(t *testing.T) {
	p := mountedPair(t)
	for i, stated := range []bool{false, true} {
		e := annCalls("5s")
		e.Relayed = stated
		if i == 1 {
			e.Body, e.Ask = "", "help"
		}
		if _, err := p.local.Send(e); err != nil {
			t.Fatal(err)
		}
		if a, ok := answerOf(t, p.local, "ann", "t", "ann-tag", 3*time.Second); !ok || a.Relayed {
			t.Errorf("ann got %+v (%v), want an answer without the mark", a, ok)
		}
		if heard := p.got(); len(heard) != i+1 || !heard[i].Relayed {
			t.Errorf("#mail@r heard %+v, want it marked when ann stated %v", heard, stated)
		}
	}
	f, j := newFieldRemote(t, "1.1.27", false), &journal{}
	_, send := f.mounted(t, j, time.Second)
	for name, out := range map[string]ports.Outbound{"a message": {Body: "x"}, "an ask": {Ask: "help"}, "a call": {Body: "x", Reply: "r1", Wait: time.Second}} {
		if err := send(out); err != nil {
			t.Fatal(name, err)
		}
		if got, _ := f.took(); got != "marked, 0 readings" {
			t.Errorf("%s: %s", name, got)
		}
	}
	if said := j.remote(); said != "" {
		t.Errorf("the journal: %s", said)
	}
}

// A remote older than the field gets each message once, without it, and
// nothing of that is kept: the first message after its update goes marked.
func TestAnOlderRemoteGetsTheMessageOnceWithoutRelayed(t *testing.T) {
	f, j := newFieldRemote(t, "1.1.26", true), &journal{}
	_, send := f.mounted(t, j, time.Second)
	each := func(when, want string) {
		t.Helper()
		if err := send(ports.Outbound{Body: "x"}); err != nil {
			t.Fatal(when, err)
		}
		if got, _ := f.took(); got != want {
			t.Errorf("%s: %s, want %s", when, got, want)
		}
	}
	each("older", "marked plain, 1 readings")
	each("still older", "marked plain, 1 readings")
	f.be("1.1.27", false)
	each("updated", "marked, 0 readings")
	f.be("1.1.26", true)
	each("older again", "marked plain, 1 readings")
}

// A call to an older remote reaches it once and gets its one answer, and the
// remote is told the time that is left. The remote is a real daemon that
// refuses the field at first.
func TestACallToAnOlderRemoteIsAnsweredOnce(t *testing.T) {
	t.Parallel()
	var refused, taken atomic.Int64
	var waits [2]atomic.Value
	p := mountedPairWith(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			switch req.URL.Path {
			case statusPath: // asked for the mount's own name, before the first try
				time.Sleep(50 * time.Millisecond)
			case identityPath:
				time.Sleep(50 * time.Millisecond)
				says("1.1.26")(w, req)
				return
			case sendPath:
				raw, _ := io.ReadAll(req.Body)
				var s sent
				_ = json.Unmarshal(raw, &s)
				if s.Relayed {
					refused.Add(1)
					waits[0].Store(s.Wait)
					refuse(http.StatusBadRequest, `{"error":"bad json","kind":"malformed"}`)(w)
					return
				}
				taken.Add(1)
				waits[1].Store(s.Wait)
				req.Body = io.NopCloser(bytes.NewReader(raw))
			}
			next.ServeHTTP(w, req)
		})
	})
	message, err := p.local.Send(annCalls("5s"))
	if err != nil {
		t.Fatal(err)
	}
	a, ok := answerOf(t, p.local, "ann", "t", "ann-tag", 3*time.Second)
	if !ok || a.Body != "pong:ping" || a.Re != message.ID {
		t.Errorf("ann got %+v (%v), want pong:ping answering %s", a, ok, message.ID)
	}
	if b, twice := answerOf(t, p.local, "ann", "t", "ann-tag", 200*time.Millisecond); twice {
		t.Errorf("a second answer: %+v", b)
	}
	if n := len(p.got()); n != 1 || refused.Load() != 1 || taken.Load() != 1 {
		t.Errorf("#mail@r heard %d messages; %d refused, %d taken", n, refused.Load(), taken.Load())
	}
	first, _ := time.ParseDuration(waits[0].Load().(string))
	second, _ := time.ParseDuration(waits[1].Load().(string))
	if first-second < 100*time.Millisecond || first-second > time.Second {
		t.Errorf("the remote was told to wait %s and then %s; by then 100 ms or a little more were over", first, second)
	}
}

// A message that a remote new enough for the field refuses is wrong for
// another reason: the refusal goes back, and the journal has nothing to say.
func TestARefusalOfANewEnoughRemoteGoesBack(t *testing.T) {
	f, j := newFieldRemote(t, "1.1.27", false), &journal{}
	f.sends = func(w http.ResponseWriter, _ []byte) bool {
		refuse(http.StatusBadRequest, `{"error":"no","kind":"malformed"}`)(w)
		return true
	}
	_, send := f.mounted(t, j, time.Second)
	err := send(ports.Outbound{Body: "x"})
	if got, _ := f.took(); got != "marked, 1 readings" || !errors.Is(err, ports.ErrRefused) {
		t.Errorf("%s: %v", got, err)
	}
	if said := j.remote(); said != "" {
		t.Errorf("the journal: %s", said)
	}
}

// A remote that refuses a message and whose release can't be read gets
// nothing more: the refusal goes back, and the journal says what to do. The
// mount stays online, whatever became of the question. One that is never
// answered ends while the message still has time.
func TestARemoteThatHidesItsReleaseRefusesTheMessage(t *testing.T) {
	t.Parallel()
	for name, answers := range map[string]func(http.ResponseWriter, *http.Request){
		"401": func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusUnauthorized) },
		"404": func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) },
		"an error's words": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			says("1.1.26")(w, r)
		},
		"no JSON":         func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("<html>")) },
		"no release":      func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("{}")) },
		"a broken answer": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"no answer":       func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, j := newFieldRemote(t, "", true), &journal{}
			f.says = answers
			u, send := f.mounted(t, j, time.Second)
			err := send(ports.Outbound{Body: "x"})
			if got, _ := f.took(); got != "marked, 1 readings" || !errors.Is(err, ports.ErrRefused) {
				t.Errorf("%s: %v", got, err)
			}
			if said := j.remote(); said != hidesLine {
				t.Errorf("the journal: %s", said)
			}
			if u.State("g") != ports.MountOnline || j.has("offline") {
				t.Errorf("the mount is %v: %q", u.State("g"), j.lines)
			}
		})
	}
}

// A mount that goes offline or is let go has nothing to say of its remote: it
// is not asked, or the question ends with it, and the refusal goes back
// without a line.
func TestAMountThatIsGoneSaysNothingOfItsRemote(t *testing.T) {
	for name, c := range map[string]struct {
		early bool // it goes offline before the question, else it is let go during it
		seen  string
	}{"offline": {true, "marked, 0 readings"}, "let go": {false, "marked, 1 readings"}} {
		t.Run(name, func(t *testing.T) {
			f, j := newFieldRemote(t, "1.1.26", true), &journal{}
			u, send := f.mounted(t, j, time.Second)
			l := u.linkOf("g")
			f.mu.Lock()
			f.sends = func(http.ResponseWriter, []byte) bool {
				if c.early {
					l.online.Store(false)
				}
				return false
			}
			f.says = func(http.ResponseWriter, *http.Request) {
				l.cancel()
				for l.online.Load() { // until its probe has ended
					time.Sleep(time.Millisecond)
				}
				l.online.Store(true) // as in the moment before that
				panic(http.ErrAbortHandler)
			}
			f.mu.Unlock()
			err := send(ports.Outbound{Body: "x"})
			if got, _ := f.took(); got != c.seen || !errors.Is(err, ports.ErrRefused) {
				t.Errorf("%s: %v", got, err)
			}
			if said := j.remote(); said != "" {
				t.Errorf("the journal: %s", said)
			}
		})
	}
}

// Only the one refusal is looked into. After any other outcome the message
// is not sent again, and the release is not asked for.
func TestNoOtherOutcomeIsSentAgain(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter){
		"another status":         refuse(http.StatusRequestTimeout, `{"error":"x","kind":"malformed"}`),
		"another refusal":        refuse(http.StatusForbidden, `{"error":"x","kind":"acl"}`),
		"a 5xx, the same words":  refuse(http.StatusBadGateway, `{"error":"x","kind":"malformed"}`),
		"an intermediary's 400":  func(w http.ResponseWriter) { http.Error(w, "bad request", http.StatusBadRequest) },
		"an answer that is lost": func(http.ResponseWriter) { panic(http.ErrAbortHandler) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFieldRemote(t, "1.1.26", true)
			f.sends = func(w http.ResponseWriter, _ []byte) bool { answer(w); return true }
			_, send := f.mounted(t, &journal{}, time.Second)
			err := send(ports.Outbound{Body: "x"})
			if got, _ := f.took(); got != "marked, 0 readings" || err == nil {
				t.Errorf("%s: %v", got, err)
			}
		})
	}
}

// unheard is a context whose time runs out and that has not noticed, as one
// does on a busy host.
type unheard struct {
	context.Context
	end time.Time
}

func (c unheard) Deadline() (time.Time, bool) { return c.end, true }

// Both tries and the question between them have the time that one send has.
// When it ends after the refusal, that goes back: nothing was taken. The
// journal says no more of the remote than was learned.
func TestBothTriesHaveTheTimeOfOne(t *testing.T) {
	t.Parallel()
	const limit = 3 * time.Second // every step has a quarter of it to spare on a busy host
	slow := func(marked, plain time.Duration) func(http.ResponseWriter, []byte) bool {
		return func(_ http.ResponseWriter, raw []byte) bool {
			time.Sleep(map[bool]time.Duration{true: marked, false: plain}[bytes.Contains(raw, []byte(`"relayed"`))])
			return false
		}
	}
	any := func(time.Time) (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) }
	hurried := func(begun time.Time) (context.Context, context.CancelFunc) {
		return context.WithDeadline(context.Background(), begun.Add(limit/4))
	}
	late := func(begun time.Time) (context.Context, context.CancelFunc) {
		return unheard{context.Background(), begun.Add(limit / 10)}, func() {}
	}
	for name, c := range map[string]struct {
		asked, turn time.Duration // what the question takes, and the second try's wait for its turn
		sends       func(http.ResponseWriter, []byte) bool
		caller      func(begun time.Time) (context.Context, context.CancelFunc)
		leaves      bool          // the caller, while the second try waits for its turn
		ends        time.Duration // when Forward does
		seen, words string
		class       error
		journal     string
	}{
		"over in the second try":   {limit / 4, 0, slow(limit/4, limit), any, false, limit, "marked plain, 1 readings", "timeout", ports.ErrOutcomeUnknown, olderLine},
		"over during the question": {limit * 2, 0, slow(limit*3/4, 0), any, false, limit, "marked, 1 readings", "malformed", ports.ErrRefused, ""},
		"over before its turn":     {0, limit * 5 / 4, slow(0, 0), any, false, limit * 5 / 4, "marked, 1 readings", "malformed", ports.ErrRefused, olderLine},
		"the caller's own time":    {limit, 0, slow(0, 0), hurried, false, limit / 4, "marked, 1 readings", "malformed", ports.ErrRefused, ""},
		"over without a word":      {limit / 4, 0, slow(0, 0), late, false, limit / 4, "marked, 1 readings", "malformed", ports.ErrRefused, olderLine},
		"the caller leaves":        {0, limit / 4, slow(0, 0), any, true, limit / 4, "marked, 1 readings", "malformed", ports.ErrRefused, olderLine},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, j := newFieldRemote(t, "1.1.26", true), &journal{}
			f.sends = c.sends
			f.says = func(w http.ResponseWriter, r *http.Request) { time.Sleep(c.asked); says("1.1.26")(w, r) }
			// An answer is handed on while the second try waits.
			var l *link
			var leave context.CancelFunc
			answering := func(sev ports.Severity, line string) {
				j.report(sev, line)
				if c.turn > 0 && line == olderLine {
					l.flight.Lock()
					time.AfterFunc(c.turn, l.flight.Unlock)
				}
				if c.leaves && line == olderLine {
					leave()
				}
			}
			u, _ := f.mounted(t, j, limit, func(o *Options) { o.Report = answering })
			l = u.linkOf("g")
			begun := time.Now()
			ctx, cancel := c.caller(begun)
			defer cancel()
			leave = cancel
			err := u.Forward(ctx, l.m, ports.Outbound{To: "#mail@r", Body: "x"}, func(string) error { return nil })
			// Were the question under its own limit alone, it would end a quarter of the shared one later.
			if spent := time.Since(begun); spent < c.ends*9/10 || spent > c.ends+limit/5 {
				t.Errorf("it took %s, want %s", spent, c.ends)
			}
			time.Sleep(limit / 10) // whatever is still on its way arrives
			if got, _ := f.took(); got != c.seen || !errors.Is(err, c.class) || !strings.Contains(fmt.Sprint(err), c.words) {
				t.Errorf("%s: %v", got, err)
			}
			if said := j.remote(); said != c.journal {
				t.Errorf("the journal: %q, want %q", said, c.journal)
			}
		})
	}
}

// A message that waited for its turn has the whole time of one try left.
func TestWaitingForItsTurnCostsAMessageNoTime(t *testing.T) {
	t.Parallel()
	const limit = time.Second
	f := newFieldRemote(t, "1.1.27", false)
	f.sends = func(http.ResponseWriter, []byte) bool { time.Sleep(limit / 2); return false }
	u, send := f.mounted(t, &journal{}, limit)
	l := u.linkOf("g")
	l.flight.Lock()
	time.AfterFunc(limit*3/4, l.flight.Unlock)
	if err := send(ports.Outbound{Body: "x"}); err != nil {
		t.Error(err)
	}
}

// The journal says at each change what becomes of the messages, and once,
// however many there are.
func TestTheJournalSaysOnceWhatBecomesOfRelayed(t *testing.T) {
	f, j := newFieldRemote(t, "1.1.26", true), &journal{}
	_, send := f.mounted(t, j, 5*time.Second)
	many := func(refused bool) {
		t.Helper()
		var all sync.WaitGroup
		for range 20 {
			all.Add(1)
			go func() {
				defer all.Done()
				if err := send(ports.Outbound{Body: "x"}); errors.Is(err, ports.ErrRefused) != refused {
					t.Error(err)
				}
			}()
		}
		all.Wait()
	}
	lines := func(when string, want ...string) {
		t.Helper()
		if said := j.remote(); said != strings.Join(want, "\n") {
			t.Errorf("%s:\n%s", when, said)
		}
	}
	many(false)
	many(false)
	lines("older", olderLine)
	f.be("", true)
	many(true)
	lines("it hides its release", olderLine, hidesLine)
	f.be("1.1.27", false)
	many(false)
	many(false)
	lines("updated", olderLine, hidesLine, againLine)
}

// While a remote is asked for its release, the answer to an earlier call
// still comes through.
func TestAskingForTheReleaseHoldsNoAnswerUp(t *testing.T) {
	f := newFieldRemote(t, "1.1.26", true)
	asked, release := make(chan bool, 1), make(chan bool)
	f.says = func(w http.ResponseWriter, r *http.Request) { asked <- true; <-release; says("1.1.26")(w, r) }
	handed := make(chan string, 1)
	_, send := f.mounted(t, &journal{}, 5*time.Second, func(o *Options) { o.Answered = func(_ ports.Mount, a ports.Answer) { handed <- a.Body } })
	done := make(chan error, 1)
	go func() { done <- send(ports.Outbound{Body: "x"}) }()
	<-asked
	f.answers <- "id-1"
	select {
	case <-handed:
	case <-time.After(2 * time.Second):
		t.Error("the answer waited for the question to end")
	}
	close(release)
	if err := <-done; err != nil {
		t.Error(err)
	}
}

// The answer to a message that was sent again is handed on only after that
// second try is recorded.
func TestAnAnswerNeverOvertakesTheSecondTry(t *testing.T) {
	t.Parallel()
	f := newFieldRemote(t, "1.1.26", true)
	f.sends = func(_ http.ResponseWriter, raw []byte) bool {
		if !bytes.Contains(raw, []byte(`"relayed"`)) {
			f.answers <- "ab"
			time.Sleep(200 * time.Millisecond) // the answer is read first
		}
		return false
	}
	order := make(chan string, 2)
	u, _ := f.mounted(t, &journal{}, time.Second, func(o *Options) {
		o.Answered = func(_ ports.Mount, a ports.Answer) { order <- "answered " + a.Re }
	})
	err := u.Forward(context.Background(), u.linkOf("g").m, ports.Outbound{To: "#mail@r", Body: "x"}, func(id string) error {
		order <- "accepted " + id
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if first, second := <-order, <-order; first != "accepted ab" || second != "answered ab" {
		t.Errorf("%s, then %s", first, second)
	}
}

// A release is three plain numbers, compared as numbers.
func TestReleasesAreComparedAsNumbers(t *testing.T) {
	for version, want := range map[string]string{
		"1.1.26": "older", "1.0.99": "older", "0.9.100": "older",
		"1.1.27": "new", "1.1.100": "new", "1.10.0": "new", "2.0.0": "new",
		"": "", "1.1": "", "1.1.26.1": "", "v1.1.26": "", "1.1.26-dev": "", "1.1.+26": "", "1.1.-1": "", " 1.1.26": "", "1.1.99999999999": "",
	} {
		got := ""
		if v, ok := numbers(version); ok {
			got = map[bool]string{true: "older", false: "new"}[older(v)]
		}
		if got != want {
			t.Errorf("%q: %q, want %q", version, got, want)
		}
	}
}
