package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

// S5 across two daemons on loopback TLS: a call to a mounted name reaches
// the remote agent as the mount's user and its answer comes back to the
// local caller alone (Plans/R1.0-Release/federation.md#one-way-first, A7).

// coreJournal hands core's journal lines to a test journal.
type coreJournal struct {
	ports.Silent
	j *journal
}

func (c coreJournal) Report(sev ports.Severity, line string) { c.j.report(sev, line) }

// pair is a remote daemon with its agent #mail@r, which answers every
// message, and this bus mounting it as g with ann granted #g:mail@r.
type pair struct {
	remote, local *core.Bus
	mounts        *Upstream
	j, cj         *journal
	token         string
	mu            sync.Mutex
	heard         []protocol.Envelope // what #mail@r was sent
	// remoteURL and remoteTokens reach the remote daemon as any client
	// would; localTokens and localState are this bus's.
	remoteURL    string
	remoteAPI    http.Handler
	remoteTokens *auth.Tokens
	localTokens  *auth.Tokens
	localState   *memory.State
}

func (p *pair) got() []protocol.Envelope {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]protocol.Envelope{}, p.heard...)
}

func mountedPair(t *testing.T) *pair {
	t.Helper()
	return mountedPairWith(t, nil)
}

// mountedPairWith is mountedPair with the remote daemon's handler wrapped,
// when wrap is set, so a test sees or answers what reaches the remote.
func mountedPairWith(t *testing.T, wrap func(http.Handler) http.Handler) *pair {
	t.Helper()
	p := &pair{j: &journal{}, cj: &journal{}}
	remote, remoteTokens, _ := daemonStore(t, "owner@r")
	p.remoteTokens = remoteTokens
	p.remote = remote
	must[protocol.User](t)(remote.SetUser("owner@r", protocol.User{Name: "mnt@r", Status: protocol.StatusActive}, true))
	must[protocol.Record](t)(remote.Register(protocol.Record{Name: "#mail@r", Kind: protocol.KindAgent, Owner: "owner@r", Allow: []string{"mnt@r"}}))
	must[protocol.Record](t)(remote.Register(protocol.Record{Name: "jobs@r", Kind: protocol.KindQueue, Owner: "owner@r", Allow: []string{"mnt@r"}}))
	must[protocol.Record](t)(remote.Register(protocol.Record{Name: "#worker@r", Kind: protocol.KindAgent, Owner: "owner@r", Allow: []string{"mnt@r"}}))
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	go func() {
		for {
			e, err := remote.Consume(ctx, "#mail@r", "", "", false, false)
			if err != nil {
				return
			}
			p.mu.Lock()
			p.heard = append(p.heard, e)
			p.mu.Unlock()
			_, _ = remote.Send(protocol.Envelope{From: "#mail@r", To: e.From, Topic: e.Topic, Tag: e.Tag, Re: e.ID, Body: "pong:" + e.Body})
		}
	}()
	// A worker takes jobs@r and answers whoever queued the job.
	go func() {
		for {
			e, err := remote.Consume(ctx, "jobs@r", "", "", false, false)
			if err != nil {
				return
			}
			_, _ = remote.Send(protocol.Envelope{From: "#worker@r", To: e.From, Topic: e.Topic, Tag: e.Tag, Re: e.ID, Body: "worked:" + e.Body})
		}
	}()
	daemon := api.New(remote, remoteTokens, "owner@r")
	t.Cleanup(daemon.Close)
	handler := daemon.Handler()
	p.remoteAPI = handler
	if wrap != nil {
		handler = wrap(handler)
	}
	srv := httptest.NewUnstartedServer(handler)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	p.token = must[string](t)(remoteTokens.Issue("mnt@r"))
	p.remoteURL = srv.URL

	local, localTokens, localState := daemonStore(t, "boss")
	p.local, p.localTokens, p.localState = local, localTokens, localState
	local.Journal(coreJournal{j: p.cj})
	must[protocol.User](t)(local.SetUser("boss", protocol.User{Name: "ann", Status: protocol.StatusActive}, true))
	must[protocol.Record](t)(local.Register(protocol.Record{Name: "mount/g", Owner: "boss", Kind: protocol.KindService, Addr: srv.URL, Proto: "agent-bus"}))
	cfg, _ := json.Marshal(map[string]string{"pin": tlsdir.FingerprintDER(srv.Certificate().Raw)})
	must[protocol.Record](t)(local.Configure("mount/g", "boss", cfg))
	must[protocol.Record](t)(local.SetSecret("mount/g", "boss", "MOUNT_TOKEN="+p.token))
	o := fast(p.j, nil)
	o.Listed, o.Answered, o.Poll = local.MountListed, local.MountAnswered, 200*time.Millisecond
	p.mounts = New(o)
	t.Cleanup(p.mounts.Close)
	local.Upstream(p.mounts)
	eventually(t, "#g:mail@r listed", func() bool {
		for _, r := range local.List("boss", "") {
			if r.Name == "#g:mail@r" {
				return true
			}
		}
		return false
	})
	allow := []string{"ann"}
	must[protocol.Record](t)(local.Manage("boss", core.Management{Name: "#g:mail@r", Allow: &allow}))
	return p
}

// tagOf is the tag a held mount marks its forwards with.
func (u *Upstream) tagOf(prefix string) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if l := u.links[prefix]; l != nil {
		return l.tag
	}
	return ""
}

// annCalls is ann's call as `agent-bus call` sends it.
func annCalls(wait string) protocol.Envelope {
	return protocol.Envelope{
		From: "ann", To: "#g:mail@r", Body: "ping", Topic: "t", Tag: "ann-tag", Wait: wait,
		ReplyTo: &protocol.ReplyTo{Name: "ann", Topic: "t", Tag: "ann-tag"},
	}
}

func answerOf(t *testing.T, b *core.Bus, inbox, topic, tag string, within time.Duration) (protocol.Envelope, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	e, err := b.Consume(ctx, inbox, topic, tag, topic != "" || tag != "", false)
	return e, err == nil
}

// The call reaches #mail@r from the mount's user alone, under the mount's
// tag, with the remote deadline before the local one; its answer comes back
// to ann as the answer to ann's own message. Nothing of the local caller
// reaches the remote, and no journal line holds the token or the tag.
func TestACallThroughAMountGetsTheRemoteAnswer(t *testing.T) {
	p := mountedPair(t)
	sent, err := p.local.Send(annCalls("5s"))
	if err != nil {
		t.Fatal(err)
	}
	a, ok := answerOf(t, p.local, "ann", "t", "ann-tag", 3*time.Second)
	if !ok || a.From != "#g:mail@r" || a.To != "ann" || a.Re != sent.ID || a.Body != "pong:ping" {
		t.Fatalf("ann got %+v (%v), want pong:ping from #g:mail@r answering %s", a, ok, sent.ID)
	}
	heard := p.got()
	if len(heard) != 1 {
		t.Fatalf("#mail@r heard %d messages", len(heard))
	}
	h := heard[0]
	tag := p.mounts.tagOf("g")
	if h.From != "mnt@r" || h.Tag != tag || h.Topic != "t" || h.Body != "ping" {
		t.Errorf("#mail@r heard %+v; want ping on t from mnt@r under the mount's tag", h)
	}
	if !h.Deadline.Before(sent.Deadline.Add(-forwardMarginSeen)) {
		t.Errorf("the remote deadline %s is not before the local %s less the margin", h.Deadline, sent.Deadline)
	}
	raw, _ := json.Marshal(h)
	for _, local := range []string{"ann", sent.ID, "ann-tag", "#g:", "boss"} {
		if strings.Contains(string(raw), local) {
			t.Errorf("the remote heard %q: %s", local, raw)
		}
	}
	p.j.noToken(t, p.token, tag)
	p.cj.noToken(t, p.token, tag)
}

// forwardMarginSeen is less than core's one-second margin, by what two
// clocks read a moment apart may differ.
const forwardMarginSeen = 900 * time.Millisecond

// Both directions of the tag: a message to the mount's user with no tag, or
// with another, stays on the remote for whoever reads it; one under the
// mount's tag that answers nothing is taken, dropped and journalled, and
// never reaches a local inbox.
func TestOnlyTheMountsTaggedMessagesAreTaken(t *testing.T) {
	p := mountedPair(t)
	if _, err := p.local.Send(annCalls("5s")); err != nil {
		t.Fatal(err)
	}
	if _, ok := answerOf(t, p.local, "ann", "t", "ann-tag", 3*time.Second); !ok {
		t.Fatal("the call was not answered")
	}
	// A second call stays open, as #worker@r never reads its own inbox, so
	// a message that answers nothing has a call it could be taken for.
	eventually(t, "#g:worker@r listed", func() bool {
		for _, r := range p.local.List("boss", "") {
			if r.Name == "#g:worker@r" {
				return true
			}
		}
		return false
	})
	ann := []string{"ann"}
	must[protocol.Record](t)(p.local.Manage("boss", core.Management{Name: "#g:worker@r", Allow: &ann}))
	open := annCalls("5s")
	open.To = "#g:worker@r"
	if _, err := p.local.Send(open); err != nil {
		t.Fatal(err)
	}
	tag := p.mounts.tagOf("g")
	for _, e := range []protocol.Envelope{
		{From: "#mail@r", To: "mnt@r", Body: "for-the-human"},
		{From: "#mail@r", To: "mnt@r", Tag: "another-mount", Body: "for-another"},
		{From: "#mail@r", To: "mnt@r", Tag: tag, Re: "no-such-id", Body: "remote-words"},
	} {
		must[protocol.Envelope](t)(p.remote.Send(e))
	}
	eventually(t, "the tagged message dropped", func() bool { return p.cj.has("dropped a message") })
	if p.cj.has("remote-words") {
		t.Error("the journal repeats the remote's words")
	}
	if e, ok := answerOf(t, p.local, "ann", "t", "ann-tag", 300*time.Millisecond); ok {
		t.Errorf("ann was handed %+v", e)
	}
	if e, ok := answerOf(t, p.local, "ann", "", "", 300*time.Millisecond); ok {
		t.Errorf("ann was handed %+v", e)
	}
	left := map[string]bool{}
	for i := 0; i < 3; i++ {
		e, ok := answerOf(t, p.remote, "mnt@r", "", "", 300*time.Millisecond)
		if !ok {
			break
		}
		left[e.Body] = true
	}
	if !left["for-the-human"] || !left["for-another"] || len(left) != 2 {
		t.Errorf("the mount's user's inbox kept %v, want the untagged and the foreign-tagged message alone", left)
	}
}

// A mount's tag is 128 random bits, new for each mount held: a mount
// created anew does not read what the old one's answers were marked with.
func TestEachMountGenerationHasItsOwnTag(t *testing.T) {
	r := newRemote(t, "tok")
	u := New(fast(&journal{}, nil))
	defer u.Close()
	m := ports.Mount{Prefix: "g", Addr: r.URL, Pin: r.pin(), Token: "tok", Gen: 1}
	u.Hold([]ports.Mount{m})
	first := u.tagOf("g")
	m.Gen = 2
	u.Hold([]ports.Mount{m})
	second := u.tagOf("g")
	m.Inc = 1
	u.Hold([]ports.Mount{m})
	third := u.tagOf("g")
	if len(first) != 32 || len(second) != 32 || len(third) != 32 || first == second || second == third {
		t.Errorf("tags %q, %q and %q: want a new 128-bit value for each generation and incarnation", first, second, third)
	}
}

// A remote that is down fails a forward at once: a mount whose probe is not
// answered is offline, and no forward is attempted for it, though the
// remote is there to take one.
func TestADownRemoteFailsAtOnce(t *testing.T) {
	r := newRemote(t, "right-token")
	var sends atomic.Int64
	r.answer.Store(func(w http.ResponseWriter, req *http.Request) bool {
		if req.URL.Path == sendPath {
			sends.Add(1)
		}
		return false
	})
	u := New(fast(&journal{}, nil))
	defer u.Close()
	m := ports.Mount{Prefix: "g", Addr: r.URL, Pin: r.pin(), Token: "wrong-token", Gen: 1}
	u.Hold([]ports.Mount{m})
	eventually(t, "a probe refused", func() bool { return r.requests.Load() >= 2 })
	err := u.Forward(context.Background(), m, ports.Outbound{To: "#mail@r", Body: "x"}, func(string) error { t.Error("accepted while down"); return nil })
	if !errors.Is(err, failOffline) || !errors.Is(err, ports.ErrNotSent) {
		t.Errorf("a forward through a mount that is down: %v", err)
	}
	if n := sends.Load(); n != 0 {
		t.Errorf("%d forwards reached a remote that is down", n)
	}
	if err := u.Forward(context.Background(), ports.Mount{Prefix: "x"}, ports.Outbound{}, nil); !errors.Is(err, failNotHeld) || !errors.Is(err, ports.ErrNotSent) {
		t.Errorf("a forward through a mount not held: %v", err)
	}
}

// An answer is handed on only after the acceptance of its question: a
// remote that answers before its send's reply is read still has the answer
// correlated.
func TestAnAnswerNeverOvertakesItsQuestion(t *testing.T) {
	r := newRemote(t, "tok")
	queued := make(chan string, 1)
	r.answer.Store(func(w http.ResponseWriter, req *http.Request) bool {
		switch req.URL.Path {
		case sendPath:
			queued <- "id-1"
			time.Sleep(200 * time.Millisecond) // the answer is read first
			w.Write([]byte(`{"message_id":"id-1"}`))
			return true
		case consumePath:
			select {
			case id := <-queued:
				w.Write([]byte(`{"tag":"` + req.URL.Query().Get("tag") + `","re":"` + id + `","body":"pong"}`))
			case <-time.After(50 * time.Millisecond):
				w.WriteHeader(http.StatusNoContent)
			}
			return true
		}
		return false
	})
	var mu sync.Mutex
	var order []string
	o := fast(&journal{}, nil)
	o.Answered = func(_ ports.Mount, a ports.Answer) {
		mu.Lock()
		order = append(order, "answered "+a.Re)
		mu.Unlock()
	}
	u := New(o)
	defer u.Close()
	m := ports.Mount{Prefix: "g", Addr: r.URL, Pin: r.pin(), Token: "tok", Gen: 1}
	u.Hold([]ports.Mount{m})
	eventually(t, "online", func() bool { return u.State("g") == ports.MountOnline })
	err := u.Forward(context.Background(), m, ports.Outbound{To: "#mail@r", Body: "x", Wait: time.Second}, func(id string) error {
		mu.Lock()
		order = append(order, "accepted "+id)
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the answer handed on", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(order) == 2
	})
	if order[0] != "accepted id-1" || order[1] != "answered id-1" {
		t.Errorf("order %v: the answer overtook its question", order)
	}
}

// A remote's refusal is its status and its kind alone, in this daemon's
// words: nothing it wrote reaches the caller or the journal.
func TestARemoteRefusalIsItsStatusAlone(t *testing.T) {
	r := newRemote(t, "tok")
	r.answer.Store(func(w http.ResponseWriter, req *http.Request) bool {
		if req.URL.Path == sendPath {
			refuse(http.StatusForbidden, `{"error":"remote-words","kind":"acl"}`)(w)
			return true
		}
		return false
	})
	j := &journal{}
	u := New(fast(j, nil))
	defer u.Close()
	m := ports.Mount{Prefix: "g", Addr: r.URL, Pin: r.pin(), Token: "tok", Gen: 1}
	u.Hold([]ports.Mount{m})
	eventually(t, "online", func() bool { return u.State("g") == ports.MountOnline })
	err := u.Forward(context.Background(), m, ports.Outbound{To: "#mail@r"}, func(string) error { t.Error("accepted a refusal"); return nil })
	var f failure
	if !errors.As(err, &f) || f != "the remote answered http 403, acl" || !errors.Is(err, ports.ErrRefused) || strings.Contains(err.Error(), "remote-words") {
		t.Errorf("a refused forward: %v", err)
	}
	if j.has("remote-words") {
		t.Error("the journal repeats the remote's words")
	}
}

// refuse answers as a remote refusal would, with body as its JSON.
func refuse(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		w.Write([]byte(body))
	}
}

// A forward says which failure it was. The remote's own refusal, a 4xx
// with a refusal body under a kind this daemon knows, refused it; any other
// 4xx, an intermediary's included, a 5xx, an answer that is not an
// acceptance, or a wait that ran out after the request went leave the
// outcome unknown.
func TestAForwardSaysWhetherItWasSent(t *testing.T) {
	for name, c := range map[string]struct {
		answer func(http.ResponseWriter)
		class  error
	}{
		"the remote's refusal":   {refuse(http.StatusForbidden, `{"error":"remote-words","kind":"acl"}`), ports.ErrRefused},
		"an intermediary's 4xx":  {func(w http.ResponseWriter) { http.Error(w, "<html>not found</html>", http.StatusNotFound) }, ports.ErrOutcomeUnknown},
		"a kind not known here":  {refuse(http.StatusForbidden, `{"error":"remote-words","kind":"elsewhere"}`), ports.ErrOutcomeUnknown},
		"more than a refusal":    {refuse(http.StatusForbidden, `{"error":"remote-words","kind":"acl","via":"proxy"}`), ports.ErrOutcomeUnknown},
		"a refusal with no text": {refuse(http.StatusForbidden, `{"kind":"acl"}`), ports.ErrOutcomeUnknown},
		"a stray closing brace":  {refuse(http.StatusForbidden, `{"error":"remote-words","kind":"acl"}}`), ports.ErrOutcomeUnknown},
		"a key written twice":    {refuse(http.StatusForbidden, `{"error":"remote-words","kind":"elsewhere","kind":"acl"}`), ports.ErrOutcomeUnknown},
		"a 5xx kind on a 4xx":    {refuse(http.StatusForbidden, `{"error":"remote-words","kind":"upstream"}`), ports.ErrOutcomeUnknown},
		"a text that is no text": {refuse(http.StatusForbidden, `{"error":7,"kind":"acl"}`), ports.ErrOutcomeUnknown},
		"a 5xx, a refusal body":  {refuse(http.StatusBadGateway, `{"error":"remote-words","kind":"upstream"}`), ports.ErrOutcomeUnknown},
		"no acceptance":          {func(w http.ResponseWriter) { w.Write([]byte(`{"message_id":""}`)) }, ports.ErrOutcomeUnknown},
		"a wait running out":     {func(w http.ResponseWriter) { time.Sleep(300 * time.Millisecond) }, ports.ErrOutcomeUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRemote(t, "tok")
			r.answer.Store(func(w http.ResponseWriter, req *http.Request) bool {
				if req.URL.Path == sendPath {
					c.answer(w)
					return true
				}
				return false
			})
			u := New(fast(&journal{}, nil))
			defer u.Close()
			m := ports.Mount{Prefix: "g", Addr: r.URL, Pin: r.pin(), Token: "tok", Gen: 1}
			u.Hold([]ports.Mount{m})
			eventually(t, "online", func() bool { return u.State("g") == ports.MountOnline })
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			err := u.Forward(ctx, m, ports.Outbound{To: "#mail@r"}, func(string) error { t.Error("accepted"); return nil })
			for _, class := range []error{ports.ErrNotSent, ports.ErrRefused, ports.ErrOutcomeUnknown} {
				if errors.Is(err, class) != (class == c.class) {
					t.Errorf("%v: want only %v", err, c.class)
				}
			}
		})
	}
}

// A message a read under the tag brings without the mount's tag is
// dropped and counted, never handed on; the next one with it is.
func TestAnAnswerWithoutTheTagIsDropped(t *testing.T) {
	r := newRemote(t, "tok")
	var reads atomic.Int64
	r.answer.Store(func(w http.ResponseWriter, req *http.Request) bool {
		if req.URL.Path != consumePath {
			return false
		}
		switch reads.Add(1) {
		case 1:
			w.Write([]byte(`{"tag":"another","re":"1","body":"remote-words"}`))
		case 2:
			w.Write([]byte(`{"re":"2","body":"remote-words"}`))
		case 3:
			w.Write([]byte(`{"tag":"` + req.URL.Query().Get("tag") + `","re":"3"}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
		return true
	})
	j := &journal{}
	o := fast(j, nil)
	var mu sync.Mutex
	var got []string
	o.Answered = func(_ ports.Mount, a ports.Answer) {
		mu.Lock()
		got = append(got, a.Re)
		mu.Unlock()
	}
	u := New(o)
	defer u.Close()
	u.Hold([]ports.Mount{{Prefix: "g", Addr: r.URL, Pin: r.pin(), Token: "tok", Gen: 1}})
	eventually(t, "the tagged answer handed on", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) > 0
	})
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0] != "3" {
		t.Errorf("handed on %v, want only the tagged one", got)
	}
	if !j.has("mount g dropped 1 messages its answers' read brought without the mount's tag") || j.has("remote-words") {
		t.Errorf("the journal: %v", j.lines)
	}
}

// Across two daemons: a granted User's call to a mounted queue is taken
// by a remote worker, and the worker's answer comes back to the User.
func TestAUserCallingAMountedQueueGetsTheWorkersAnswer(t *testing.T) {
	p := mountedPair(t)
	eventually(t, "g:jobs@r listed", func() bool {
		for _, r := range p.local.List("boss", "") {
			if r.Name == "g:jobs@r" {
				return true
			}
		}
		return false
	})
	ann := []string{"ann"}
	must[protocol.Record](t)(p.local.Manage("boss", core.Management{Name: "g:jobs@r", Allow: &ann}))
	e := annCalls("5s")
	e.To = "g:jobs@r"
	sent, err := p.local.Send(e)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := answerOf(t, p.local, "ann", "t", "ann-tag", 3*time.Second)
	if !ok || a.From != "g:jobs@r" || a.Re != sent.ID || a.Body != "worked:ping" {
		t.Errorf("ann got %+v (%v), want the worker's answer", a, ok)
	}
}
