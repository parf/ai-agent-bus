package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

// heldBody lets a test act between a request's authentication, which reads
// only headers, and the handler's first read of the body.
type heldBody struct {
	body    io.Reader
	reached chan struct{}
	release chan struct{}
	once    bool
}

func (b *heldBody) Read(p []byte) (int, error) {
	if !b.once {
		b.once = true
		close(b.reached)
		<-b.release
	}
	return b.body.Read(p)
}

func (b *heldBody) Close() error { return nil }

// tokenAfter sends POST /token with cred, runs between once the headers were
// accepted and before the body is read, and returns the answer.
func tokenAfter(h http.Handler, cred, body string, between func()) *httptest.ResponseRecorder {
	return postAfter(h, "/token", cred, body, between)
}

// postAfter is tokenAfter for any path.
func postAfter(h http.Handler, path, cred, body string, between func()) *httptest.ResponseRecorder {
	held := &heldBody{body: strings.NewReader(body), reached: make(chan struct{}), release: make(chan struct{})}
	r := httptest.NewRequest("POST", path, nil)
	r.Body = held
	r.ContentLength = int64(len(body))
	r.Header.Set(HeaderToken, cred)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { h.ServeHTTP(w, r); close(done) }()
	select {
	case <-held.reached:
		between()
		close(held.release)
	case <-done:
	}
	<-done
	return w
}

func rotateTwice(t *testing.T, s *Server, name string) {
	t.Helper()
	for i := 0; i < 2; i++ {
		if _, err := s.tokens.Rotate(name); err != nil {
			t.Fatal(err)
		}
	}
}

// A token request authenticated before two rotations and carried out after
// them gets nothing: not with the old token, not with a web sign-in, for its
// own name or another's, reading or rotating.
func TestATokenRequestOnACredentialRetiredMeanwhileGetsNothing(t *testing.T) {
	b := core.New()
	s, tok := serverFor(t, b, "admin@h")
	known(t, b, "alice@h")
	old := tok("alice@h")
	reg := httptest.NewRequest("POST", "/register", strings.NewReader(`{"kind":"agent","name":"#svc@h"}`))
	reg.Header.Set(HeaderToken, old)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, reg)
	if w.Code != 200 {
		t.Fatalf("register: %d %s", w.Code, w.Body.String())
	}
	for _, body := range []string{`{"name":"alice@h"}`, `{"name":"alice@h","rotate":true}`, `{"name":"#svc@h"}`, `{"name":"#svc@h","rotate":true}`} {
		for _, via := range []string{"token", "session"} {
			cred := tok("alice@h")
			if via == "session" {
				var err error
				if cred, err = s.tokens.StartSession("alice@h", ""); err != nil {
					t.Fatal(err)
				}
			}
			w := tokenAfter(s.Handler(), cred, body, func() { rotateTwice(t, s, "alice@h") })
			if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), `"token"`) {
				t.Errorf("%s with a %s retired meanwhile: %d %s", body, via, w.Code, w.Body.String())
			}
		}
	}
}

// The ordinary rotation of one's own token still answers the new one, over
// the network and on the local socket with no token at all.
func TestOwnRotationStillAnswersTheNewToken(t *testing.T) {
	b := core.New()
	s, tok := serverFor(t, b, "admin@h")
	known(t, b, "alice@h")
	first := tok("alice@h")
	alice, _ := protocol.ParseName("alice@h")
	for name, h := range map[string]http.Handler{"network": s.Handler(), "socket": s.HandlerFor(alice)} {
		cred := ""
		if name == "network" {
			cred = first
		}
		w := tokenAfter(h, cred, `{"name":"alice@h","rotate":true}`, func() {})
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"token"`) {
			t.Fatalf("%s: own rotation: %d %s", name, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), first) {
			t.Errorf("%s: the rotation answered the old token", name)
		}
		first = tok("alice@h")
	}
}

// The daemon checks a sign-in's credential again as the session starts: a
// token or session retired between authentication and the start opens
// nothing, on the network and on the socket for an agent's token, and the
// answer is the usual refusal. A plain socket sign-in carries no credential to
// check and still works, whatever stray header it sends.
func TestSignInChecksItsCredentialAgainAsTheSessionStarts(t *testing.T) {
	b := core.New()
	s, tok := serverFor(t, b, "admin@h")
	known(t, b, "alice@h")
	reg := httptest.NewRequest("POST", "/register", strings.NewReader(`{"kind":"agent","name":"#svc@h"}`))
	reg.Header.Set(HeaderToken, tok("alice@h"))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, reg)
	if w.Code != 200 {
		t.Fatalf("register: %d %s", w.Code, w.Body.String())
	}
	alice, _ := protocol.ParseName("alice@h")
	signIn := func(h http.Handler, cred string, between func()) *httptest.ResponseRecorder {
		t.Helper()
		sessionHook = between
		defer func() { sessionHook = nil }()
		r := httptest.NewRequest("POST", "/session", nil)
		r.Header.Set(HeaderToken, cred)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, c := range []struct {
		what string
		h    http.Handler
		cred string
		name string
	}{
		{"network token", s.Handler(), tok("alice@h"), "alice@h"},
		{"socket agent token", s.HandlerFor(alice), tok("#svc@h"), "#svc@h"},
	} {
		w := signIn(c.h, c.cred, func() { rotateTwice(t, s, c.name) })
		if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), `"session"`) {
			t.Errorf("%s retired before the session started: %d %s", c.what, w.Code, w.Body.String())
		}
	}
	stray := tok("alice@h")
	rotateTwice(t, s, "alice@h")
	if w := signIn(s.HandlerFor(alice), stray, func() {}); w.Code != 200 || !strings.Contains(w.Body.String(), `"session"`) {
		t.Errorf("a plain socket sign-in was refused: %d %s", w.Code, w.Body.String())
	}
}

// A registration that would answer a new agent's token, authenticated before
// two rotations of the caller's token and carried out after them, is refused
// before anything is created: no token, and no record.
func TestARegistrationOnACredentialRetiredMeanwhileCreatesNothing(t *testing.T) {
	b := core.New()
	s, tok := serverFor(t, b, "admin@h")
	known(t, b, "alice@h")
	reg := httptest.NewRequest("POST", "/register", strings.NewReader(`{"kind":"agent","name":"#svc@h"}`))
	reg.Header.Set(HeaderToken, tok("alice@h"))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, reg)
	if w.Code != 200 {
		t.Fatalf("register: %d %s", w.Code, w.Body.String())
	}
	// The control: the same call with a live token answers the new agent's token.
	if w := postAfter(s.Handler(), "/register", tok("#svc@h"), `{"kind":"agent","name":"#made@h"}`, func() {}); w.Code != 200 || !strings.Contains(w.Body.String(), `"token"`) {
		t.Fatalf("an agent's registration for its User answers no token: %d %s", w.Code, w.Body.String())
	}
	w = postAfter(s.Handler(), "/register", tok("#svc@h"), `{"kind":"agent","name":"#new@h"}`, func() { rotateTwice(t, s, "#svc@h") })
	if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), `"token"`) {
		t.Errorf("a registration on a token retired meanwhile: %d %s", w.Code, w.Body.String())
	}
	if _, has := b.Lookup(b.DaemonOwner(), "#made@h"); !has {
		t.Fatal("the lookup does not see a registered agent; the check below proves nothing")
	}
	if _, has := b.Lookup(b.DaemonOwner(), "#new@h"); has {
		t.Error("the refused registration left its record behind")
	}
	if _, held := s.tokens.Pairs()["#new@h"]; held {
		t.Error("the refused registration left a token behind")
	}
}

// withAgent is a bus with alice and her agent #svc@h.
func withAgent(t *testing.T) (*core.Bus, *Server, func(string) string) {
	t.Helper()
	b := core.New()
	s, tok := serverFor(t, b, "admin@h")
	known(t, b, "alice@h")
	reg := httptest.NewRequest("POST", "/register", strings.NewReader(`{"kind":"agent","name":"#svc@h"}`))
	reg.Header.Set(HeaderToken, tok("alice@h"))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, reg)
	if w.Code != 200 {
		t.Fatalf("register: %d %s", w.Code, w.Body.String())
	}
	return b, s, tok
}

func descrOf(t *testing.T, b *core.Bus) string {
	t.Helper()
	rec, has := b.Lookup(b.DaemonOwner(), "#svc@h")
	if !has {
		t.Fatal("#svc@h is not there")
	}
	return rec.Descr
}

// A change whose body arrives after two rotations of the caller's token is
// refused before it does anything; one under way during a single rotation
// goes on, because the previous token still works.
func TestAStalledChangeOnACredentialRetiredMeanwhileChangesNothing(t *testing.T) {
	b, s, tok := withAgent(t)
	w := postAfter(s.Handler(), "/manage", tok("admin@h"), `{"name":"#svc@h","descr":"stalled"}`, func() { rotateTwice(t, s, "admin@h") })
	if w.Code != http.StatusUnauthorized {
		t.Errorf("a change on a token retired meanwhile: %d %s", w.Code, w.Body.String())
	}
	if got := descrOf(t, b); got == "stalled" {
		t.Error("the refused change was made")
	}
	w = postAfter(s.Handler(), "/manage", tok("admin@h"), `{"name":"#svc@h","descr":"once"}`, func() {
		if _, err := s.tokens.Rotate("admin@h"); err != nil {
			t.Fatal(err)
		}
	})
	if w.Code != 200 || descrOf(t, b) != "once" {
		t.Errorf("a change under way during one rotation: %d %s", w.Code, w.Body.String())
	}
}

// A request no token made is not checked again: the socket's own, and a key
// login, whatever stray header it carries.
func TestRequestsNoTokenMadeAreNotCheckedAgain(t *testing.T) {
	b, s, tok := withAgent(t)
	alice, _ := protocol.ParseName("alice@h")
	w := postAfter(s.HandlerFor(alice), "/manage", "", `{"name":"#svc@h","descr":"socket"}`, func() { rotateTwice(t, s, "alice@h") })
	if w.Code != 200 || descrOf(t, b) != "socket" {
		t.Errorf("a socket change while its User's token was rotated: %d %s", w.Code, w.Body.String())
	}
	b.Directories(map[string]ports.Directory{"vouched": &countedEnrolDirectory{}}, nil)
	stray := tok("alice@h")
	rotateTwice(t, s, "alice@h")
	w = postAfter(s.Handler(), "/enrol", stray, `{"name":"person@vouched"}`, func() {})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"nonce"`) {
		t.Errorf("a key login was refused: %d %s", w.Code, w.Body.String())
	}
}

// withStore is withAgent on a bus that keeps KV values.
func withStore(t *testing.T) (*core.Bus, *Server, func(string) string) {
	t.Helper()
	b := core.New()
	if err := b.Persistence(memory.NewState()); err != nil {
		t.Fatal(err)
	}
	s, tok := serverFor(t, b, "admin@h")
	known(t, b, "alice@h")
	reg := httptest.NewRequest("POST", "/register", strings.NewReader(`{"kind":"agent","name":"#svc@h"}`))
	reg.Header.Set(HeaderToken, tok("alice@h"))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, reg)
	if w.Code != 200 {
		t.Fatalf("register: %d %s", w.Code, w.Body.String())
	}
	return b, s, tok
}

func kvValueOf(b *core.Bus, name string) string {
	v, err := b.KVGet("alice@h", "#svc@h", ports.KVString, name)
	if err != nil {
		return ""
	}
	return string(v.Bytes)
}

// A KV write by the record's owner whose body arrives after two rotations of
// her token is refused and writes nothing; one under way during a single
// rotation is made.
func TestAStalledKVWriteOnACredentialRetiredMeanwhileWritesNothing(t *testing.T) {
	b, s, tok := withStore(t)
	w := postAfter(s.Handler(), "/kv/set", tok("alice@h"), `{"record":"#svc@h","name":"k","value":"stalled"}`, func() { rotateTwice(t, s, "alice@h") })
	if w.Code != http.StatusUnauthorized || kvValueOf(b, "k") != "" {
		t.Errorf("a KV write on a token retired meanwhile: %d %s, stored %q", w.Code, w.Body.String(), kvValueOf(b, "k"))
	}
	w = postAfter(s.Handler(), "/kv/set", tok("alice@h"), `{"record":"#svc@h","name":"k","value":"once"}`, func() {
		if _, err := s.tokens.Rotate("alice@h"); err != nil {
			t.Fatal(err)
		}
	})
	if w.Code != 200 || kvValueOf(b, "k") != "once" {
		t.Errorf("a KV write under way during one rotation: %d %s", w.Code, w.Body.String())
	}
}

// On the socket, a request an owned agent's token made is checked again too:
// refused after two rotations of that token, made after one.
func TestAStalledSocketRequestOnAnAgentsRetiredTokenIsRefused(t *testing.T) {
	b, s, tok := withStore(t)
	alice, _ := protocol.ParseName("alice@h")
	w := postAfter(s.HandlerFor(alice), "/kv/set", tok("#svc@h"), `{"record":"#svc@h","name":"a","value":"stalled"}`, func() { rotateTwice(t, s, "#svc@h") })
	if w.Code != http.StatusUnauthorized || kvValueOf(b, "a") != "" {
		t.Errorf("a socket request on an agent token retired meanwhile: %d %s, stored %q", w.Code, w.Body.String(), kvValueOf(b, "a"))
	}
	w = postAfter(s.HandlerFor(alice), "/kv/set", tok("#svc@h"), `{"record":"#svc@h","name":"a","value":"once"}`, func() {
		if _, err := s.tokens.Rotate("#svc@h"); err != nil {
			t.Fatal(err)
		}
	})
	if w.Code != 200 || kvValueOf(b, "a") != "once" {
		t.Errorf("a socket request under way during one rotation: %d %s", w.Code, w.Body.String())
	}
}
