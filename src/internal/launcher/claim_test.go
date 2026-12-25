package launcher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
	"github.com/parf/ai-agent-bus/internal/version"
)

const person = "admin@h"

// office is one person's state folder and a real daemon, behind a door that
// fails the calls it is told to.
type office struct {
	programs string // where an agent-bus is, for a start that needs a real one
	*httptest.Server
	t     *testing.T
	dir   string
	token string

	mu     sync.Mutex
	path   string // the call to fail, "" for none
	pass   int    // after so many of them
	how    string
	failed int
	stall  chan struct{} // closed when a call hangs
	goOn   chan struct{} // closed when the next is named
}

func newOffice(t *testing.T) *office {
	t.Helper()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	o := &office{t: t, dir: t.TempDir()}
	bus := core.New()
	if err := bus.Persistence(memory.NewState()); err != nil {
		t.Fatal(err)
	}
	srv := api.New(bus, tokens, person)
	t.Cleanup(srv.Close)
	if o.token, err = tokens.Issue(person); err != nil {
		t.Fatal(err)
	}
	inner := srv.Handler()
	o.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { o.door(inner, w, r) }))
	o.Config.ConnContext = api.ConnContext
	o.Config.ErrorLog = log.New(io.Discard, "", 0)
	o.Start()
	t.Cleanup(func() { o.CloseClientConnections(); o.Server.Close() })
	return o
}

// The ways in which a call fails.
const (
	refusedHow = "refused"
	beforeHow  = "no answer, not done"
	afterHow   = "no answer, but done"
	gatewayHow = "a gateway's answer, but done"
	waitHow    = "a gateway's 429, but done"
	stallHow   = "hangs before it is done"
	lateHow    = "is done, and answers late"
	heldHow    = "waits at the door until the next call that fails is named"
)

func (o *office) fail(path string, pass int, how string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.goOn != nil {
		close(o.goOn)
	}
	o.path, o.pass, o.how, o.failed, o.stall, o.goOn = path, pass, how, 0, make(chan struct{}), make(chan struct{})
}

func (o *office) failures() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.failed
}

func (o *office) door(inner http.Handler, w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	hit := r.URL.Path == o.path
	if hit && o.pass > 0 {
		o.pass--
		hit = false
	}
	how, stall, goOn := o.how, o.stall, o.goOn
	if hit {
		o.failed++
	}
	first := hit && o.failed == 1
	o.mu.Unlock()
	switch {
	case !hit:
		inner.ServeHTTP(w, r)
	case how == refusedHow:
		http.Error(w, `{"error":"not today"}`, http.StatusForbidden)
	case how == beforeHow:
		panic(http.ErrAbortHandler)
	case how == afterHow:
		inner.ServeHTTP(httptest.NewRecorder(), r)
		panic(http.ErrAbortHandler)
	case how == gatewayHow || how == waitHow:
		inner.ServeHTTP(httptest.NewRecorder(), r)
		http.Error(w, "a gateway", map[string]int{gatewayHow: http.StatusBadGateway, waitHow: http.StatusTooManyRequests}[how])
	case how == stallHow:
		io.Copy(io.Discard, r.Body) // or the server does not notice that the caller left
		if first {
			close(stall)
		}
		<-r.Context().Done()
	case how == heldHow:
		if first {
			close(stall)
		}
		<-goOn
		inner.ServeHTTP(w, r)
	case how == lateHow:
		answer := httptest.NewRecorder()
		inner.ServeHTTP(answer, r)
		if first {
			close(stall)
		}
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(answer.Code)
		w.Write(answer.Body.Bytes())
	}
}

func (o *office) client(token string) *busclient.Client {
	o.t.Helper()
	c, err := busclient.New(busclient.Options{Addr: o.URL, Token: token})
	if err != nil {
		o.t.Fatal(err)
	}
	o.t.Cleanup(c.Close)
	return c
}

// begin is one launcher, up to its claim. more changes it before it starts.
type begun struct {
	*Claim
	said []string
}

func (o *office) begin(session, explicit string, more ...func(*Claim)) *begun {
	o.t.Helper()
	bindings, err := OpenBindings(o.dir, "claude")
	if err != nil {
		o.t.Fatal(err)
	}
	locks, err := OpenLocks(bindings)
	if err != nil {
		o.t.Fatal(err)
	}
	saved, err := bindings.Saved(session)
	if err != nil {
		o.t.Fatal(err)
	}
	b := &begun{}
	b.Claim = &Claim{
		Owner: o.client(o.token),
		Dial: func(_, token string) (*busclient.Client, error) {
			return busclient.New(busclient.Options{Addr: o.URL, Token: token})
		},
		Locks:    locks,
		Bindings: bindings,
		Runs:     filepath.Join(o.dir, "runs"),
		Warn:     func(line string) { b.said = append(b.said, line) },
		Ready:    func(context.Context) error { return nil },
		Runtime:  "claude",
		Cwd:      "/home/work",
		Addr:     o.URL,
		Explicit: explicit,
		Session:  Session{ID: session},
		Saved:    saved,
	}
	for _, change := range more {
		change(b.Claim)
	}
	return b
}

// run is a whole start: it takes its name or gives up, and ends.
func (b *begun) run(ctx context.Context) (string, error) {
	n, err := b.Take(ctx)
	if err != nil {
		err = b.Abandon(err)
	} else {
		n.Bus.Close()
	}
	return n.Name, errors.Join(err, b.Locks.Close())
}

func (o *office) records() map[string]protocol.Record {
	o.t.Helper()
	all, err := o.client(o.token).Records(o.t.Context(), protocol.KindAgent, "")
	if err != nil {
		o.t.Fatal(err)
	}
	out := map[string]protocol.Record{}
	for _, r := range all {
		out[r.Name] = r
	}
	return out
}

func (o *office) bound(session string) string {
	o.t.Helper()
	b := Bindings{o.dir, "claude"}
	saved, err := b.Saved(session)
	if err != nil {
		o.t.Fatal(err)
	}
	if saved == nil {
		return ""
	}
	return saved.Name
}

func (o *office) noLocks() {
	o.t.Helper()
	if left, _ := filepath.Glob(filepath.Join(o.dir, "*.lock")); len(left) > 0 {
		o.t.Errorf("locks stay: %v", left)
	}
}

const (
	auto = "#claude/home-work"
	mine = "#claude/mine"
)

// Whatever call fails and however, the next start gets the same name, except
// when nobody can say whether the bus made a new record.
func TestAFailedStartLeavesTheNameToTheNext(t *testing.T) {
	t.Parallel()
	steps := []struct {
		path string
		pass int
	}{{"/ls", 0}, {"/ls", 1}, {"/ls", 2}, {"/register", 0}, {"/token", 0}, {"/status", 0}}
	for _, kind := range []string{"automatic", "explicit", "saved"} {
		for _, step := range steps {
			if kind != "automatic" && step.path == "/ls" && step.pass == 2 {
				continue // such a start asks twice
			}
			for _, how := range []string{refusedHow, beforeHow, afterHow, gatewayHow, waitHow} {
				t.Run(fmt.Sprintf("%s: %s %d %s", kind, step.path, step.pass, how), func(t *testing.T) {
					t.Parallel()
					o := newOffice(t)
					explicit, want, had := "", auto, false
					switch kind {
					case "explicit":
						explicit, want = mine, mine
					case "saved":
						if name, err := o.begin("s", "").run(t.Context()); err != nil || name != auto {
							t.Fatal(name, err)
						}
						had = true
					}
					o.fail(step.path, step.pass, how)
					b := o.begin("s", explicit)
					name, err := b.run(t.Context())
					if err == nil || name != "" || o.failures() == 0 {
						t.Fatalf("started as %q, %v; %d calls failed", name, err, o.failures())
					}
					// The listing that fails for good, fails for giving back too.
					o.fail("", 0, "")
					o.noLocks()
					done := how != refusedHow && how != beforeHow
					served := step.path == "/token" || step.path == "/status" || step.path == "/register" && done
					lost := kind == "automatic" && step.path == "/register" && done
					record := had || served && (kind != "automatic" || lost)
					if _, there := o.records()[want]; there != record {
						t.Errorf("the record is there: %v, want %v", there, record)
					}
					bound := had || kind == "explicit" && (step.path == "/token" || step.path == "/status")
					if got := o.bound("s"); (got == want) != bound || !bound && got != "" {
						t.Errorf("bound to %q, want %v", got, bound)
					}
					var words []string
					if lost {
						words = []string{auto + " stays registered: the bus did not say whether this start made it"}
						want = "#claude/home-work.2"
					}
					if !slices.Equal(b.said, words) {
						t.Errorf("said %q, want %q", b.said, words)
					}
					if name, err := o.begin("s2", explicit).run(t.Context()); kind != "saved" && (err != nil || name != want) {
						t.Errorf("the next start is %q, %v; want %q", name, err, want)
					}
					if kind == "saved" {
						if name, err := o.begin("s", "").run(t.Context()); err != nil || name != want {
							t.Errorf("the next start is %q, %v; want %q", name, err, want)
						}
					}
				})
			}
		}
	}
}

// Nothing is asked of the bus before Claude's plugin is there.
func TestAStartWithoutThePluginLeavesNothing(t *testing.T) {
	o := newOffice(t)
	o.fail("/ls", 0, refusedHow)
	missing := errors.New("claude plugin install failed: no network")
	b := o.begin("s", "", func(c *Claim) { c.Ready = func(context.Context) error { return missing } })
	if _, err := b.run(t.Context()); !errors.Is(err, missing) || o.failures() != 0 || len(b.said) != 0 {
		t.Errorf("%v, %d calls, %q", err, o.failures(), b.said)
	}
	o.fail("", 0, "")
	o.noLocks()
	if len(o.records()) != 0 || o.bound("s") != "" {
		t.Error(o.records(), o.bound("s"))
	}
}

// A session whose title changed gets a new name and gives up the old one. When
// the start fails, the new name is the session's all the same.
func TestARenamedSessionKeepsItsNewNameThroughAFailure(t *testing.T) {
	titled := func(c *Claim) { c.Session.Title = "Other" }
	const other = "#claude/other"
	for _, path := range []string{"/token", "/status", "/unregister"} {
		for _, how := range []string{refusedHow, beforeHow, afterHow} {
			t.Run(path+" "+how, func(t *testing.T) {
				o := newOffice(t)
				if _, err := o.begin("s", "").run(t.Context()); err != nil {
					t.Fatal(err)
				}
				o.fail(path, 0, how)
				b := o.begin("s", "", titled)
				name, err := b.run(t.Context())
				if path == "/unregister" {
					if err != nil || name != other || len(b.said) != 1 || !strings.HasPrefix(b.said[0], "new address #claude/other; old address #claude/home-work retained: ") {
						t.Errorf("%q, %v, %q", name, err, b.said)
					}
				} else if err == nil || len(b.said) != 0 {
					t.Errorf("%q, %v, %q", name, err, b.said)
				}
				o.fail("", 0, "")
				records := o.records()
				if _, there := records[auto]; there != (path == "/unregister" && how != afterHow) {
					t.Errorf("the old record is there: %v", there)
				}
				if _, there := records[other]; !there || o.bound("s") != other {
					t.Errorf("the new record is there: %v, bound to %q", there, o.bound("s"))
				}
				if name, err := o.begin("s", "", titled).run(t.Context()); err != nil || name != other {
					t.Errorf("the next start is %q, %v", name, err)
				}
			})
		}
	}
}

// Until its binding has the new name, a renamed session goes on with the old one,
// and the new record goes back or is spoken of.
func TestARenamedSessionThatIsNotBoundYet(t *testing.T) {
	titled := func(c *Claim) { c.Session.Title = "Other" }
	const other = "#claude/other"
	for _, how := range []string{afterHow, gatewayHow, lateHow, "the binding cannot be saved"} {
		t.Run(how, func(t *testing.T) {
			o := newOffice(t)
			if _, err := o.begin("s", "").run(t.Context()); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			b := o.begin("s", "", titled)
			var words []string
			switch how {
			case lateHow: // interrupted while the bus answers
				o.fail("/register", 0, how)
				go func() { <-o.stall; cancel() }()
			case afterHow, gatewayHow:
				o.fail("/register", 0, how)
				words = []string{other + " stays registered: the bus did not say whether this start made it"}
			default:
				b.Bindings.dir = filepath.Join(o.dir, "missing")
			}
			_, err := b.run(ctx)
			o.fail("", 0, "")
			if err == nil || !slices.Equal(b.said, words) {
				t.Errorf("%v, said %q, want %q", err, b.said, words)
			}
			records := o.records()
			_, was := records[auto]
			if _, is := records[other]; !was || is != (words != nil) || o.bound("s") != auto {
				t.Errorf("the old record: %v, the new: %v, bound to %q", was, is, o.bound("s"))
			}
			o.noLocks()
		})
	}
}

// A new record that somebody has made something of stays, and the start says so.
func TestARecordThatSomebodyUsedStays(t *testing.T) {
	post := func(path string, body map[string]any) func(*testing.T, *busclient.Client) {
		return func(t *testing.T, c *busclient.Client) {
			body["name"] = auto
			if _, err := c.Post(t.Context(), path, nil, body); err != nil {
				t.Fatal(err)
			}
		}
	}
	changed := "somebody has changed or used it"
	for what, use := range map[string]struct {
		do  func(*testing.T, *busclient.Client)
		why string
	}{
		"access list":    {post("/manage", map[string]any{"allow": []string{}}), changed},
		"description":    {post("/manage", map[string]any{"descr": "mine now"}), changed},
		"tags":           {post("/manage", map[string]any{"tags": []string{"x"}}), changed},
		"configuration":  {post("/configure", map[string]any{"config": map[string]int{"a": 1}}), changed},
		"status":         {post("/manage", map[string]any{"status": "down"}), changed},
		"secret":         {post("/secret", map[string]any{"secret": "A=1"}), changed},
		"registered":     {post("/register", map[string]any{"kind": "agent", "descr": "claude /home/work"}), changed},
		"a message":      {func(t *testing.T, c *busclient.Client) { send(t, c) }, changed},
		"a stored value": {func(t *testing.T, c *busclient.Client) { store(t, c) }, "it has stored values"},
		"a grant to it": {func(t *testing.T, c *busclient.Client) {
			if _, err := c.Register(t.Context(), protocol.Record{Name: "#tool", Kind: protocol.KindAgent, Allow: []string{auto}}, true); err != nil {
				t.Fatal(err)
			}
		}, "#tool names it"},
		"a grant to it with a role": {func(t *testing.T, c *busclient.Client) {
			if _, err := c.Register(t.Context(), protocol.Record{Name: "#tool", Kind: protocol.KindAgent, Allow: []string{auto + "(read)"}}, true); err != nil {
				t.Fatal(err)
			}
		}, "#tool names it"},
		"nothing": {func(*testing.T, *busclient.Client) {}, ""},
		"its removal": {func(t *testing.T, c *busclient.Client) {
			if err := c.Unregister(t.Context(), auto); err != nil {
				t.Fatal(err)
			}
		}, ""},
	} {
		t.Run(what, func(t *testing.T) {
			o := newOffice(t)
			b := o.begin("s", "")
			n, err := b.Take(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			n.Bus.Close()
			time.Sleep(2 * time.Millisecond) // the record's times count
			use.do(t, b.Owner)
			if err := b.Abandon(errors.New("no Claude")); err == nil || err.Error() != "no Claude" {
				t.Error(err)
			}
			_, there := o.records()[auto]
			var words []string
			bound := ""
			if use.why != "" {
				words, bound = []string{auto + " stays registered: " + use.why}, auto
			}
			if there != (use.why != "") || o.bound("s") != bound || !slices.Equal(b.said, words) {
				t.Errorf("there: %v, bound to %q, said %q", there, o.bound("s"), b.said)
			}
		})
	}
}

func send(t *testing.T, c *busclient.Client) {
	if _, err := c.Send(t.Context(), protocol.Envelope{To: auto, Body: "hello"}); err != nil {
		t.Fatal(err)
	}
}

func store(t *testing.T, c *busclient.Client) {
	if _, err := c.KVSet(t.Context(), map[string]any{"record": auto, "name": "k", "value": "v"}); err != nil {
		t.Fatal(err)
	}
}

// The way back can fail as well; then the name stays with its session.
func TestANameThatCannotBeGivenBackStaysBound(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/ls", "/kv/list", "/unregister"} {
		for _, how := range []string{refusedHow, beforeHow, stallHow} {
			t.Run(path+" "+how, func(t *testing.T) {
				t.Parallel()
				o := newOffice(t)
				b := o.begin("s", "")
				if _, err := b.Take(t.Context()); err != nil {
					t.Fatal(err)
				}
				o.fail(path, 0, how)
				from := time.Now()
				b.Abandon(errors.New("no Claude"))
				if took := time.Since(from); took > giveBackWait+time.Second {
					t.Errorf("took %v", took)
				}
				o.fail("", 0, "")
				if _, there := o.records()[auto]; !there || o.bound("s") != auto || len(b.said) != 1 || !strings.HasPrefix(b.said[0], auto+" stays registered: ") {
					t.Errorf("there: %v, bound to %q, said %q", there, o.bound("s"), b.said)
				}
			})
		}
	}
}

// The record is gone although the bus never said so: another start may have the
// name by now, so the session lets go of it.
func TestANameThatWasGivenBackWithoutAnAnswer(t *testing.T) {
	for _, how := range []string{afterHow, gatewayHow} {
		for _, renamed := range []bool{false, true} {
			o := newOffice(t)
			was, want := "", auto
			b := o.begin("s", "")
			if renamed {
				if _, err := b.run(t.Context()); err != nil {
					t.Fatal(err)
				}
				was, want = auto, "#claude/other"
				b = o.begin("s", "", func(c *Claim) { c.Session.Title = "Other"; c.Bindings.dir = filepath.Join(o.dir, "missing") })
			}
			o.fail("/unregister", 0, how)
			n, err := b.Take(t.Context())
			if (err != nil) != renamed || !renamed && n.Name != want {
				t.Fatal(n, err)
			}
			b.Abandon(errors.New("no Claude"))
			o.fail("", 0, "")
			if _, there := o.records()[want]; there || o.bound("s") != was || len(b.said) != 0 {
				t.Errorf("%s, renamed %v: there: %v, bound to %q, said %q", how, renamed, there, o.bound("s"), b.said)
			}
		}
	}
}

// A renamed session leaves its old name alone when another start has it by now,
// one that does not read yet.
func TestAnEarlierNameThatSomebodyElseHasStays(t *testing.T) {
	o := newOffice(t)
	titled := func(c *Claim) { c.Session.Title = "Other" }
	if _, err := o.begin("s", "").run(t.Context()); err != nil {
		t.Fatal(err)
	}
	other := o.begin("s2", auto)
	if _, err := other.Take(t.Context()); err != nil {
		t.Fatal(err)
	}
	b := o.begin("s", "", titled)
	if name, err := b.run(t.Context()); err != nil || name != "#claude/other" || !slices.Equal(b.said, []string{"new address #claude/other; old address " + auto + " retained: another session has it"}) {
		t.Errorf("%q, %v, said %q", name, err, b.said)
	}
	if _, there := o.records()[auto]; !there || !other.Locks.Holds(nameLock(auto)) {
		t.Error("the other session lost its name")
	}
	// Otherwise its lock is free again while the renamed session runs.
	o = newOffice(t)
	if _, err := o.begin("s", "").run(t.Context()); err != nil {
		t.Fatal(err)
	}
	b = o.begin("s", "", titled)
	if _, err := b.Take(t.Context()); err != nil || b.Locks.Holds(nameLock(auto)) {
		t.Error("it keeps the lock on its earlier name", err)
	}
}

// Ctrl-C and a kill end the context. Wherever it happens, the new name is given
// back within two seconds, and an answer that is on its way is waited for.
func TestAStartThatIsInterruptedGivesItsNameBack(t *testing.T) {
	t.Parallel()
	for _, step := range []struct{ path, how string }{{"/ls", stallHow}, {"/register", stallHow}, {"/register", lateHow}, {"/token", stallHow}, {"/token", lateHow}, {"/status", stallHow}} {
		t.Run(step.path+" "+step.how, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t)
			o.fail(step.path, 0, step.how)
			b := o.begin("s", "")
			ctx, cancel := context.WithCancel(t.Context())
			var ended time.Time
			go func() {
				<-o.stall
				if step.path != "/register" && step.path != "/ls" {
					o.fail("", 0, "")
				}
				ended = time.Now()
				cancel()
			}()
			_, err := b.run(ctx)
			if took := time.Since(ended); err == nil || took > giveBackWait+time.Second {
				t.Errorf("%v after %v", err, took)
			}
			o.fail("", 0, "")
			o.noLocks()
			if len(o.records()) != 0 || o.bound("s") != "" {
				t.Errorf("%v, bound to %q, said %q", o.records(), o.bound("s"), b.said)
			}
		})
	}
}

// Starts at the same time each have a name of their own, and one that fails
// gives back only its own.
func TestStartsAtTheSameTimeKeepApart(t *testing.T) {
	o := newOffice(t)
	const starts = 6
	names := make([]string, starts)
	var all sync.WaitGroup
	for i := range starts {
		b := o.begin(fmt.Sprint("s", i), "")
		all.Go(func() {
			n, err := b.Take(t.Context())
			if err != nil {
				t.Error(err)
				return
			}
			names[i] = n.Name
			if i%2 == 1 {
				b.Abandon(errors.New("no Claude"))
			}
		})
	}
	all.Wait()
	records := o.records()
	labels := map[string]bool{}
	for i, name := range names {
		if _, there := records[name]; there != (i%2 == 0) {
			t.Errorf("start %d, %s: there: %v", i, name, there)
		}
		labels[name] = true
	}
	if len(labels) != starts || len(records) != starts/2 {
		t.Errorf("names %q, records %d", names, len(records))
	}
}

// What a start asks the bus for: new, there already, and Ask AI's.
func TestWhatIsRegistered(t *testing.T) {
	describe := func(text string) func(*Claim) { return func(c *Claim) { c.Options.Description = &text } }
	tag := func(tags ...string) func(*Claim) {
		return func(c *Claim) { c.Options.Tags, c.Options.TagsSet = tags, true }
	}
	askAI := func(c *Claim) { c.AskAI = true }
	o := newOffice(t)
	owner := o.client(o.token)
	for _, step := range []struct {
		does  string
		name  string
		more  []func(*Claim)
		descr string
		tags  string
		allow string
	}{
		{"a new one", mine, nil, "claude /home/work", "ai-cli claude personal", "@owner"},
		{"described and tagged", mine, []func(*Claim){describe("Builds"), tag("b", "a")}, "Builds", "a ai-cli b claude personal", "@owner"},
		{"kept", mine, nil, "Builds", "a ai-cli b claude personal", "@owner"},
		{"tags replaced", mine, []func(*Claim){tag("c")}, "Builds", "ai-cli c claude personal", "@owner"},
		{"tags cleared", mine, []func(*Claim){tag()}, "Builds", "ai-cli claude personal", "@owner"},
		{"granted by hand", mine, []func(*Claim){func(*Claim) { grant(t, owner, "#x", "tom") }}, "Builds", "ai-cli claude", "#x @owner tom"},
		{"tagged, and still not personal", mine, []func(*Claim){tag("d")}, "Builds", "ai-cli claude d", "#x @owner tom"},
		{"kept again", mine, []func(*Claim){tag()}, "Builds", "ai-cli claude", "#x @owner tom"},
		{"now Ask AI's", mine, []func(*Claim){askAI}, "Builds", "ai-cli claude", ""},
		{"a new Ask AI", "#bus/ask-ai-tom", []func(*Claim){askAI}, "claude /home/work", "ai-cli claude personal", ""},
	} {
		if name, err := o.begin("s"+step.name, step.name, step.more...).run(t.Context()); err != nil || name != step.name {
			t.Fatal(step.does, name, err)
		}
		r := o.records()[step.name]
		slices.Sort(r.Allow)
		if r.Descr != step.descr || strings.Join(r.Tags, " ") != step.tags || strings.Join(r.Allow, " ") != step.allow || r.Owner != person {
			t.Errorf("%s: %q, %q, %q, %q", step.does, r.Descr, r.Tags, r.Allow, r.Owner)
		}
	}
}

// grant is the Owner's own edit: others may use it, and it is personal no more.
func grant(t *testing.T, owner *busclient.Client, to ...string) {
	t.Helper()
	if _, err := owner.Post(t.Context(), "/manage", nil, map[string]any{"name": mine, "allow": to, "tags": []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
}

// Launchers on two hosts share no locks. The bus says who was first, and the
// other takes the next name, with nothing left of its first try.
func TestTheBusDecidesBetweenTwoHosts(t *testing.T) {
	o := newOffice(t)
	bindings, err := OpenBindings(t.TempDir(), "claude")
	if err != nil {
		t.Fatal(err)
	}
	locks, err := OpenLocks(bindings)
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := o.begin("s", "", func(c *Claim) { c.Bindings, c.Locks, c.Cwd = bindings, locks, "/home/work" })
	o.fail("/register", 0, heldHow)
	b := o.begin("s", "")
	type result struct {
		n   Named
		err error
	}
	done := make(chan result, 1)
	go func() {
		n, err := b.Take(t.Context())
		done <- result{n, err}
	}()
	<-o.stall
	o.mu.Lock()
	o.path = "" // the other host's calls go through, this one still waits
	o.mu.Unlock()
	if name, err := elsewhere.run(t.Context()); err != nil || name != auto {
		t.Fatal(name, err)
	}
	o.fail("", 0, "")
	got := <-done
	if got.err != nil || got.n.Name != auto+".2" || got.n.Base != auto || o.bound("s") != auto+".2" {
		t.Errorf("%v from %q, %v; bound to %q", got.n, got.n.Base, got.err, o.bound("s"))
	}
	if b.Locks.Holds(nameLock(auto)) || !b.Locks.Holds(nameLock(auto+".2")) || !b.Locks.Holds("label:"+got.n.Label) {
		t.Error("it holds the wrong locks")
	}
	if err := b.Locks.Close(); err != nil {
		t.Error(err)
	}
	o.noLocks()
}

// The title a session shows is its own: no other record is described by it.
func TestASessionsLabel(t *testing.T) {
	titled := func(title string) func(*Claim) { return func(c *Claim) { c.Session.Title = title } }
	take := func(o *office, session, explicit string, more ...func(*Claim)) string {
		t.Helper()
		b := o.begin(session, explicit, more...)
		n, err := b.Take(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return n.Label
	}
	o := newOffice(t)
	describe := "One"
	if got := take(o, "s", mine, func(c *Claim) { c.Options.Description = &describe }); got != "claude(/home/work)" {
		t.Errorf("without a title: %q", got)
	}
	// "One" is another record's description, "One #2" the one before's lock.
	for i, want := range []string{"One #2", "One #3"} {
		if got := take(o, fmt.Sprint("t", i), fmt.Sprint("#claude/t", i), titled("One")); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// A session whose title changed goes on with its record's tags and may have its
// description as a label. When its old record has gone by itself, nobody is told.
func TestARenamedSessionBringsItsTags(t *testing.T) {
	titled := func(c *Claim) { c.Session.Title = "Other" }
	for _, gone := range []bool{false, true} {
		o := newOffice(t)
		words := "Other"
		first := func(c *Claim) {
			c.Options.Tags, c.Options.TagsSet, c.Options.Description = []string{"night"}, true, &words
		}
		if _, err := o.begin("s", "", first).run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if gone {
			if err := o.client(o.token).Unregister(t.Context(), auto); err != nil {
				t.Fatal(err)
			}
		}
		b := o.begin("s", "", titled)
		n, err := b.Take(t.Context())
		if err != nil || n.Name != "#claude/other" || n.Label != "Other" || len(b.said) != 0 {
			t.Errorf("%v, label %q, %v, said %q", n, n.Label, err, b.said)
		}
		if tags := o.records()[n.Name].Tags; slices.Contains(tags, "night") == gone {
			t.Errorf("tags %q", tags)
		}
	}
}

// The directory in the launchers' own description follows the session; words of
// the person's stay.
func TestTheLaunchersOwnDescriptionIsRenewed(t *testing.T) {
	o := newOffice(t)
	for _, c := range []struct{ was, want string }{{"codex /old", "claude /home/work"}, {"claude at night", "claude at night"}} {
		if _, err := o.begin("s", mine, func(c2 *Claim) { c2.Options.Description = &c.was }).run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := o.begin("s", mine).run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := o.records()[mine].Descr; got != c.want {
			t.Errorf("%q became %q, want %q", c.was, got, c.want)
		}
	}
}

// "Ask AI" in a binding is a label, no name to go on with or to release.
func TestALabelIsNoNameToRelease(t *testing.T) {
	o := newOffice(t)
	if err := (Bindings{o.dir, "claude"}).Save("s", Binding{"Ask AI", "Ask AI"}); err != nil {
		t.Fatal(err)
	}
	b := o.begin("s", mine)
	if _, err := b.run(t.Context()); err != nil || len(b.said) != 0 || o.bound("s") != mine {
		t.Errorf("%v, said %q, bound to %q", err, b.said, o.bound("s"))
	}
}

// A take-over does not mind that somebody still reads the name.
func TestALiveNameIsTakenOver(t *testing.T) {
	o := newOffice(t)
	n, err := o.begin("s", mine).Take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	reading, stop := context.WithCancel(t.Context())
	defer stop()
	go n.Bus.Consume(reading, busclient.Read{Wait: time.Minute})
	for r := o.records()[mine]; r.Readers == nil || *r.Readers == 0; r = o.records()[mine] {
		time.Sleep(5 * time.Millisecond)
	}
	elsewhere, err := OpenBindings(t.TempDir(), "claude")
	if err != nil {
		t.Fatal(err)
	}
	locks, err := OpenLocks(elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	if name, err := o.begin("s2", mine, takesOver, func(c *Claim) { c.Locks = locks }).run(t.Context()); err != nil || name != mine {
		t.Errorf("%q, %v", name, err)
	}
}

func TestALiveNameIsRefused(t *testing.T) {
	o := newOffice(t)
	first := o.begin("s", mine)
	n, err := first.Take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.begin("s2", mine).run(t.Context()); err == nil || err.Error() != "session bus identity is already launched" {
		t.Error(err)
	}
	if err := first.Locks.Close(); err != nil {
		t.Fatal(err)
	}
	reading, stop := context.WithCancel(t.Context())
	defer stop()
	go n.Bus.Consume(reading, busclient.Read{Wait: time.Minute})
	for r := o.records()[mine]; r.Readers == nil || *r.Readers == 0; r = o.records()[mine] {
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := o.begin("s2", mine).run(t.Context()); err == nil || err.Error() != mine+" is already live" {
		t.Error(err)
	}
}

// An older bus answers as the person on the person's own socket; then the
// session goes to the shared one.
func TestTheSessionMovesToTheSharedSocket(t *testing.T) {
	for _, old := range []bool{true, false} {
		o := newOffice(t)
		b := o.begin("s", mine, func(c *Claim) { c.Addr = "/run/bus/user-tom.sock" })
		var asked []string
		b.Dial = func(addr, token string) (*busclient.Client, error) {
			asked = append(asked, addr)
			if old && strings.HasPrefix(filepath.Base(addr), "user-") {
				token = o.token
			}
			return busclient.New(busclient.Options{Addr: o.URL, Token: token})
		}
		n, err := b.Take(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"/run/bus/user-tom.sock"}
		if old {
			want = append(want, "/run/bus/bus.sock")
		}
		if !slices.Equal(asked, want) || n.Addr != want[len(want)-1] {
			t.Errorf("asked %q, stays at %q", asked, n.Addr)
		}
	}
	o := newOffice(t)
	b := o.begin("s", mine, func(c *Claim) { c.Addr = "/run/bus/bus.sock" })
	b.Dial = func(string, string) (*busclient.Client, error) { return o.client(o.token), nil }
	if _, err := b.Take(t.Context()); err == nil || err.Error() != "bus listener did not authenticate the session identity" {
		t.Error(err)
	}
}

// holder is a running launcher that has name, and answers a take-over with say.
func (o *office) holder(name string, say func(*Locks) string) *Locks {
	o.t.Helper()
	b := Bindings{o.dir, "claude"}
	locks, err := OpenLocks(b)
	if err != nil {
		o.t.Fatal(err)
	}
	if ok, err := locks.Lock(nameLock(name)); !ok || err != nil {
		o.t.Fatal(ok, err)
	}
	run := filepath.Join(o.dir, "runs", "claude-old")
	if err := os.MkdirAll(run, 0o700); err != nil {
		o.t.Fatal(err)
	}
	if err := MarkRun(run); err != nil {
		o.t.Fatal(err)
	}
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var asked map[string]string
		json.NewDecoder(r.Body).Decode(&asked)
		if r.Method != "POST" || r.URL.Path != "/take-over" || r.Header.Get("Authorization") != "Bearer key" || asked["name"] != name {
			io.WriteString(w, "a wrong question")
			return
		}
		io.WriteString(w, say(locks))
	}))
	o.t.Cleanup(control.Close)
	if err := WriteSession(filepath.Join(run, "bus-env.json"), map[string]string{"AGENT_BUS_NAME": name, "AGENT_BUS_CONTROL_ADDR": control.URL, "AGENT_BUS_CONTROL_TOKEN": "key"}); err != nil {
		o.t.Fatal(err)
	}
	return locks
}

func takesOver(c *Claim) { c.Options.TakeOver = true }

func TestANameIsTakenOver(t *testing.T) {
	give := func(l *Locks) string { l.Pass(nameLock(mine), offerLock(mine)); return "ok" }
	silent := " does not answer; continue it or end it; " + mine + " was not taken over"
	for _, c := range []struct {
		does string
		say  func(*Locks) string
		env  string // bus-env.json, when not the holder's own
		want string // the refusal after the launcher's pid
	}{
		{"it gives", give, "", ""},
		{"it gives, and the yes is lost", func(l *Locks) string { give(l); panic(http.ErrAbortHandler) }, "", ""},
		{"it gives, and says no", func(l *Locks) string { give(l); return "no" }, "", ""},
		{"it has just ended", func(l *Locks) string { l.Close(); return "ending" }, "", ""},
		{"it says yes and gives nothing", func(*Locks) string { return "ok" }, "", "ok; " + mine + " was not taken over"},
		{"it says nothing", func(*Locks) string { return "" }, "", silent},
		{"it is still starting", give, "{}", " is still starting; try again; " + mine + " was not taken over"},
		{"it is not there", give, `{"AGENT_BUS_CONTROL_ADDR":"http://127.0.0.1:1"}`, silent},
	} {
		t.Run(c.does, func(t *testing.T) {
			o := newOffice(t)
			old := o.holder(mine, c.say)
			if c.env != "" {
				write(t, filepath.Join(o.dir, "runs", "claude-old", "bus-env.json"), c.env)
			}
			b := o.begin("s", mine, takesOver)
			n, err := b.Take(t.Context())
			if c.want == "" {
				if err != nil || n.Name != mine || old.Holds(nameLock(mine)) || !b.Locks.Holds(nameLock(mine)) {
					t.Errorf("%v, %v; old %v, new %v", n, err, old.Holds(nameLock(mine)), b.Locks.Holds(nameLock(mine)))
				}
				return
			}
			if err = b.Abandon(err); err == nil || !strings.HasSuffix(err.Error(), c.want) || strings.Contains(err.Error(), "key") {
				t.Errorf("%v, want %q", err, c.want)
			}
			if !old.Holds(nameLock(mine)) || len(o.records()) != 0 {
				t.Errorf("the old one holds it: %v; %v", old.Holds(nameLock(mine)), o.records())
			}
			if err := errors.Join(b.Locks.Close(), old.Close()); err != nil {
				t.Error(err)
			}
			o.noLocks()
		})
	}
}

// settler answers a take-over's questions with what a disk's error, or a change
// of hands at that moment, can make of them.
type settler struct {
	*Locks
	holder func() (int, error)
	settle func(key, offer string) (bool, error)
}

func (s settler) Holder(key string) (int, error) {
	if s.holder != nil {
		return s.holder()
	}
	return s.Locks.Holder(key)
}

func (s settler) Settle(key, offer string) (bool, error) {
	if s.settle != nil {
		return s.settle(key, offer)
	}
	return s.Locks.Settle(key, offer)
}

func TestATakeOverBesideAnError(t *testing.T) {
	give := func(l *Locks) string { l.Pass(nameLock(mine), offerLock(mine)); return "ok" }
	quiet := func(line string) { t.Error(line) }
	broken := errors.New("a broken disk")

	// The first look fails, the second says that the lock is ours.
	o := newOffice(t)
	o.holder(mine, give)
	b := o.begin("s", mine)
	tries := 0
	s := settler{Locks: b.Locks, settle: func(key, offer string) (bool, error) {
		if tries++; tries == 1 {
			return false, broken
		}
		return b.Locks.Settle(key, offer)
	}}
	if taken, err := takeOver(t.Context(), s, b.Runs, mine, quiet); !taken || err != nil {
		t.Errorf("after a failing look: %v, %v", taken, err)
	}

	// Nobody can be seen in the lock, and it is passed on all the same.
	o = newOffice(t)
	old := o.holder(mine, give)
	b = o.begin("s", mine)
	s = settler{Locks: b.Locks, holder: func() (int, error) { give(old); return 0, nil }}
	if taken, err := takeOver(t.Context(), s, b.Runs, mine, quiet); !taken || err != nil {
		t.Errorf("without a holder: %v, %v", taken, err)
	}

	// Something in the lock cannot be cleared away: the start goes on.
	o = newOffice(t)
	o.holder(mine, func(l *Locks) string {
		give(l)
		if err := os.MkdirAll(filepath.Join(lockDir(o.dir, nameLock(mine)), "junk", "x"), 0o700); err != nil {
			t.Error(err)
		}
		return "ok"
	})
	b = o.begin("s", mine, takesOver)
	if n, err := b.Take(t.Context()); err != nil || n.Name != mine || len(b.said) != 1 || !strings.Contains(b.said[0], "junk") {
		t.Errorf("%v, %v, said %q", n, err, b.said)
	}
	if err := b.Abandon(errors.New("no Claude")); !strings.HasSuffix(err.Error(), "start again to use it") {
		t.Error(err)
	}
}

// From the moment the name is ours, every failure says that the running session
// has lost it, and nothing goes back.
func TestAFailureAfterATakeOverSaysSo(t *testing.T) {
	for _, step := range []struct {
		path string
		pass int
	}{{"/ls", 1}, {"/register", 0}, {"/token", 0}, {"/status", 0}} {
		t.Run(step.path, func(t *testing.T) {
			o := newOffice(t)
			o.holder(mine, func(l *Locks) string { l.Pass(nameLock(mine), offerLock(mine)); return "ok" })
			o.fail(step.path, step.pass, refusedHow)
			_, err := o.begin("s", mine, takesOver).run(t.Context())
			if words := "not today; " + mine + " was already taken from the running session; start again to use it"; err == nil || !strings.HasSuffix(err.Error(), words) {
				t.Errorf("%v, want %q", err, words)
			}
			o.fail("", 0, "")
			o.noLocks()
			if name, err := o.begin("s2", mine).run(t.Context()); err != nil || name != mine {
				t.Errorf("the next start is %q, %v", name, err)
			}
		})
	}
}

// A crashed launcher's session can still run: its files say that the name is
// gone. Those of a living launcher, and of other names, stay as they are.
func TestAnOrphanLearnsThatItsNameIsGone(t *testing.T) {
	o := newOffice(t)
	file := func(run, file, text string) string {
		path := filepath.Join(o.dir, "runs", run, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, path, text)
		return path
	}
	env := func(name string) string {
		return `{"AGENT_BUS_NAME":"` + name + `","AGENT_BUS_TOKEN":"key","OTHER":"<1>"}`
	}
	file("dead", "launcher", "999999999 12345\n")
	own := file("dead", "bus-env.json", env(mine))
	fork := file("dead", "fork-1.json", env(mine))
	stay := []string{
		file("dead", "fork-2.json", env("#claude/another")),
		file("dead", "notes.json", env(mine)),
		file("none", "bus-env.json", env(mine)),
		file("living", "bus-env.json", env(mine)),
	}
	if err := MarkRun(filepath.Join(o.dir, "runs", "living")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(o.dir, "runs", "a file"), "nobody's")
	b := o.begin("s", mine, takesOver)
	if _, err := b.run(t.Context()); err != nil || len(b.said) != 0 {
		t.Fatal(err, b.said)
	}
	for _, path := range []string{own, fork} {
		text, _ := os.ReadFile(path)
		var got map[string]string
		if err := json.Unmarshal(text, &got); err != nil || !reflect.DeepEqual(got, map[string]string{"AGENT_BUS_NAME": mine, "AGENT_BUS_TOKEN": "key", "OTHER": "<1>", "AGENT_BUS_LOST": "1"}) {
			t.Errorf("%s: %s, %v", path, text, err)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Error(path, info.Mode(), err)
		}
	}
	for _, path := range stay {
		if text, _ := os.ReadFile(path); bytes.Contains(text, []byte("AGENT_BUS_LOST")) {
			t.Errorf("%s: %s", path, text)
		}
	}
	// One that cannot be told is no reason to stop, but the person hears of it.
	write(t, own, `{"AGENT_BUS_TOKEN":"key`)
	b = o.begin("s", mine, takesOver)
	if _, err := b.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := "could not tell the old session that it lost " + mine + ": " + own + " cannot be read. agent-bus in its window's shell still acts as " + mine + "; close that window."
	if !slices.Equal(b.said, []string{want}) {
		t.Errorf("said %q, want %q", b.said, want)
	}
}

// A launcher killed in the middle leaves no lock that stops the next one, and a
// record only if it had come so far.
func TestAKilledStartDoesNotStopTheNext(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		path, explicit, next string
	}{{"/register", "", auto}, {"/token", "", "#claude/home-work.2"}, {"/status", "", "#claude/home-work.2"}, {"/register", mine, mine}, {"/token", mine, mine}} {
		t.Run(c.path+" "+c.explicit, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t)
			o.fail(c.path, 0, stallHow)
			peer := exec.CommandContext(t.Context(), os.Args[0])
			peer.Env = append(os.Environ(), "CLAIM_PEER="+o.URL, "CLAIM_TOKEN="+o.token, "CLAIM_NAME="+c.explicit, "CLAIM_DIR="+o.dir)
			peer.Stderr = os.Stderr
			if err := peer.Start(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-o.stall:
			case <-time.After(20 * time.Second):
				t.Error("it never came to " + c.path)
			}
			peer.Process.Signal(syscall.SIGKILL)
			peer.Wait()
			o.fail("", 0, "")
			if name, err := o.begin("s2", c.explicit).run(t.Context()); err != nil || name != c.next {
				t.Errorf("the next start is %q, %v; want %q", name, err, c.next)
			}
			if c.next != "#claude/home-work.2" { // else the next start had no reason to look at that lock
				o.noLocks()
			}
		})
	}
}

// claimPeer is a start in a process of its own.
func claimPeer(url string) {
	time.AfterFunc(time.Minute, func() { os.Exit(3) })
	dial := func(_, token string) (*busclient.Client, error) {
		return busclient.New(busclient.Options{Addr: url, Token: token})
	}
	dir := os.Getenv("CLAIM_DIR")
	b, err := OpenBindings(dir, "claude")
	l, err2 := OpenLocks(b)
	owner, err3 := dial("", os.Getenv("CLAIM_TOKEN"))
	if err := errors.Join(err, err2, err3); err != nil {
		panic(err)
	}
	c := &Claim{Owner: owner, Dial: dial, Locks: l, Bindings: b, Runs: filepath.Join(dir, "runs"), Warn: func(string) {}, Ready: func(context.Context) error { return nil },
		Runtime: "claude", Cwd: "/home/work", Addr: url, Explicit: os.Getenv("CLAIM_NAME"), Session: Session{ID: "s"}}
	_, err = c.Take(context.Background())
	panic(fmt.Sprint("the start went on: ", err))
}

func TestTheSessionsFile(t *testing.T) {
	o := newOffice(t)
	b := o.begin("s", mine, func(c *Claim) { c.Addr = "/run/bus/bus.sock" })
	n, err := b.Take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if n.Token == "" || strings.Contains(fmt.Sprintf("%v %+v %#v %s", n, n, n, n), n.Token) {
		t.Error("the token is missing, or in a text")
	}
	env := []string{"AGENT_BUS_BIGFILE_DIR=/big", "AGENT_BUS_TLS_FINGERPRINT=", "AGENT_BUS_ASK_AI_BRIDGE=/x", "AGENT_BUS_TOKEN=the person's"}
	want := map[string]string{
		"AGENT_BUS_SESSION_ID": "s", "AGENT_BUS_NAME": mine, "AGENT_BUS_TOKEN": n.Token, "AGENT_BUS_RUNTIME": "claude",
		"AGENT_BUS_DESCR": "claude /home/work", "AGENT_BUS_CWD": "/home/work", "AGENT_BUS_PUSH": "claude", "AGENT_BUS_ADDR": "/run/bus/bus.sock",
		"AGENT_BUS_TLS_FINGERPRINT": "", "AGENT_BUS_BIGFILE_DIR": "/big",
		"AGENT_BUS_SESSION_FILE": "/run/x/bus-env.json", "AGENT_BUS_MCP_ENTRY": "/face", "AGENT_BUS_LIGHT_RELEASE": version.String,
	}
	got := b.SessionEnv(n, env, "/run/x/bus-env.json", "/face")
	want["AGENT_BUS_RESET_PROOF"] = b.proof
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", keys(got))
	}
	if again := b.SessionEnv(n, env, "", ""); len(b.proof) < 26 || again["AGENT_BUS_RESET_PROOF"] != got["AGENT_BUS_RESET_PROOF"] {
		t.Errorf("a proof of %d letters", len(b.proof))
	}
	b.AskAI, b.Options.TakeOver = true, true
	delete(want, "AGENT_BUS_RESET_PROOF")
	want["AGENT_BUS_TAKEOVER"] = "1"
	if got := b.SessionEnv(n, env, "/run/x/bus-env.json", "/face"); !reflect.DeepEqual(got, want) {
		t.Errorf("Ask AI's: got %v", keys(got))
	}
}

// The address may have been found and not given: without one a start says so
// before it asks or changes anything.
func TestAStartWithoutAnAddress(t *testing.T) {
	o := newOffice(t)
	if _, err := o.begin("s", mine, func(c *Claim) { c.Addr = "" }).run(t.Context()); said(err) != "the launcher has no address for the session's bus" {
		t.Error(err)
	}
	if _, there := o.records()[mine]; there {
		t.Error("it is registered")
	}
}

func keys(m map[string]string) (out []string) {
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// A name that is registered is not even tried: its session may be starting.
func TestATakenNameIsPassedOver(t *testing.T) {
	o := newOffice(t)
	if _, err := o.begin("s", "").run(t.Context()); err != nil {
		t.Fatal(err)
	}
	o.fail("/register", 1, refusedHow) // the first one has to do
	if name, err := o.begin("s2", "").run(t.Context()); err != nil || name != auto+".2" {
		t.Errorf("%q, %v", name, err)
	}
}

// To an Agent that starts a session, the bus answers with the new token as
// well, which is no change of the record. But the record is the Agent's Owner's,
// and the bus lets nobody else remove it.
func TestAnAgentCannotGiveANameBack(t *testing.T) {
	o := newOffice(t)
	const starter = "#starter"
	owner := o.client(o.token)
	if _, err := owner.Register(t.Context(), protocol.Record{Name: starter, Kind: protocol.KindAgent}, true); err != nil {
		t.Fatal(err)
	}
	token, err := owner.Token(t.Context(), starter)
	if err != nil {
		t.Fatal(err)
	}
	b := o.begin("s", "", func(c *Claim) { c.Owner = o.client(token) })
	o.fail("/token", 0, refusedHow)
	if _, err := b.run(t.Context()); err == nil || !slices.Equal(b.said, []string{auto + " stays registered: that record belongs to someone else"}) {
		t.Errorf("%v, said %q", err, b.said)
	}
	if records := o.records(); len(records) != 2 || o.bound("s") != auto {
		t.Errorf("%v, bound to %q", records, o.bound("s"))
	}
}
