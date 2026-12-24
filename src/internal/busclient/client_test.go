package busclient

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

// daemon is the real one, with the agents named, each owned by the owner.
type daemon struct {
	*httptest.Server
	bus   *core.Bus
	token map[string]string
}

func newDaemon(t *testing.T, tlsOn bool, names ...string) *daemon {
	t.Helper()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	d := &daemon{bus: core.New(), token: map[string]string{}}
	srv := api.New(d.bus, tokens, "admin@h")
	t.Cleanup(srv.Close)
	for _, n := range append([]string{"admin@h"}, names...) {
		if n != "admin@h" {
			if _, err := d.bus.Register(protocol.Record{Kind: protocol.KindAgent, Name: n, Owner: "admin@h", Allow: []string{"*"}}); err != nil {
				t.Fatal(err)
			}
		}
		if d.token[n], err = tokens.Issue(n); err != nil {
			t.Fatal(err)
		}
	}
	d.Server = httptest.NewUnstartedServer(srv.Handler())
	d.Config.ConnContext = api.ConnContext
	d.Config.ErrorLog = log.New(io.Discard, "", 0)
	if tlsOn {
		d.EnableHTTP2 = true
		d.TLS = &tls.Config{Certificates: []tls.Certificate{certificate(t)}}
		d.StartTLS()
	} else {
		d.Start()
	}
	t.Cleanup(d.Close)
	return d
}

func certificate(t *testing.T) tls.Certificate {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func (d *daemon) pin() string {
	if d.TLS == nil {
		return ""
	}
	return tlsdir.FingerprintDER(d.TLS.Certificates[0].Certificate[0])
}

func (d *daemon) client(t *testing.T, name string) *Client {
	t.Helper()
	return client(t, Options{Addr: d.URL, Token: d.token[name], Pin: d.pin()})
}

func client(t *testing.T, o Options) *Client {
	t.Helper()
	c, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func who(t *testing.T, c *Client) string {
	t.Helper()
	name, err := c.Who(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return name
}

func TestAClientIsTheIdentityItWasGivenAndNoOther(t *testing.T) {
	d := newDaemon(t, false, "#a@h", "#b@h")
	t.Setenv("AGENT_BUS_TOKEN", d.token["#b@h"])
	t.Setenv("AGENT_BUS_NAME", "#b@h")
	t.Setenv("AGENT_BUS_ADDR", d.URL)
	t.Setenv("HTTP_PROXY", "http://192.0.2.1:1")
	a, b := d.client(t, "#a@h"), d.client(t, "#b@h")
	var all sync.WaitGroup
	for range 20 {
		for c, want := range map[*Client]string{a: "#a@h", b: "#b@h"} {
			all.Go(func() {
				if got, err := c.Who(t.Context()); err != nil || got != want {
					t.Errorf("%s is known as %q: %v", want, got, err)
				}
			})
		}
	}
	all.Wait()
	for what, o := range map[string]Options{"no token": {Addr: d.URL}, "no address": {Token: d.token["#a@h"]}, "nothing": {}} {
		if _, err := New(o); err == nil {
			t.Errorf("%s: something else was used", what)
		}
	}
	_, err := client(t, Options{Addr: d.URL, Token: "unknown"}).Who(t.Context())
	var refused *Refusal
	if !errors.As(err, &refused) || !refused.Credential() {
		t.Errorf("a token the daemon does not know: %v", err)
	}
}

func TestEachClientKeepsItsOwnPin(t *testing.T) {
	one, two := newDaemon(t, true, "#a@h"), newDaemon(t, true, "#a@h")
	t.Setenv(api.PinEnv, two.pin())
	if who(t, one.client(t, "#a@h")) != "#a@h" || who(t, two.client(t, "#a@h")) != "#a@h" {
		t.Error("a client does not reach its own daemon")
	}
	for what, o := range map[string]Options{
		"the first's pin at the second": {Addr: two.URL, Token: two.token["#a@h"], Pin: one.pin()},
		"the second's pin at the first": {Addr: one.URL, Token: one.token["#a@h"], Pin: two.pin()},
		"no pin at the second":          {Addr: two.URL, Token: two.token["#a@h"]},
	} {
		c := client(t, o)
		if _, err := c.Who(t.Context()); !Away(err) {
			t.Errorf("%s: %v", what, err)
		}
		if _, err := c.Consume(t.Context(), Read{Wait: time.Millisecond}); err == nil {
			t.Errorf("%s: an inbox was read", what)
		}
	}
}

func TestATokenIsInNoTextOfAClient(t *testing.T) {
	const token = "tok-51c2-0f7ab39d64e1c85b"
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/identity" {
			io.WriteString(w, `{"protocol":1,"protocol_min":1}`)
			return
		}
		if r.URL.Path == "/holders" {
			http.Redirect(w, r, "/elsewhere?"+r.Header.Get(api.HeaderToken), http.StatusFound)
			return
		}
		w.WriteHeader(403)
		fmt.Fprintf(w, `{"error":"not for %s","kind":"%[1]s"}`, r.Header.Get(api.HeaderToken))
	}))
	defer echo.Close()
	o := Options{Addr: echo.URL, Token: token}
	c := client(t, o)
	texts := []string{fmt.Sprintf("%v %+v %#v %s", o, o, &o, o), fmt.Sprintf("%v %+v %#v %q", c, c, c, c), fmt.Sprintf("%+v", struct{ C *Client }{c})}
	ctx := t.Context()
	fail := func(err error) {
		if err == nil {
			t.Error("a refusal was no error")
			return
		}
		texts = append(texts, fmt.Sprintf("%v %+v", err, err))
		var r *Refusal
		if errors.As(err, &r) {
			texts = append(texts, r.Body, r.Kind)
		}
	}
	_, err := c.Who(ctx)
	fail(err)
	_, err = c.Send(ctx, protocol.Envelope{})
	fail(err)
	_, err = c.Consume(ctx, Read{})
	fail(err)
	_, err = c.LockHolders(ctx, "#a")
	fail(err)
	_, err = c.GetBig(ctx, "#a", "n", io.Discard)
	fail(err)
	_, err = client(t, Options{Addr: "/nonexistent/" + token, Token: token}).Who(ctx)
	fail(err)
	for _, text := range texts {
		if strings.Contains(text, token) {
			t.Errorf("a token in %q", text)
		}
	}
}

// Every method there is, called against daemons that repeat the token in all they
// say: a new method is in this test without a word added here.
func TestNoMethodTellsTheTokenWhateverTheDaemonAnswers(t *testing.T) {
	const token = "tok-51c2-0f7ab39d64e1c85b"
	const fine = `{"protocol":1,"protocol_min":1}`
	for what, daemon := range map[string]func(w http.ResponseWriter, path string){
		"refuses its identity": func(w http.ResponseWriter, path string) {
			w.WriteHeader(403)
			fmt.Fprintf(w, `{"error":"not for %s","kind":"%[1]s"}`, token)
		},
		"refuses its identity in plain words": func(w http.ResponseWriter, path string) {
			w.WriteHeader(502)
			io.WriteString(w, token)
		},
		"refuses all but its identity": func(w http.ResponseWriter, path string) {
			if path != "/identity" {
				w.WriteHeader(409)
			}
			fmt.Fprintf(w, `{"error":"not for %s","kind":"no_readers","protocol":1,"protocol_min":1}`, token)
		},
		"answers with what cannot be read": func(w http.ResponseWriter, path string) {
			w.Header().Set("X-Bigfile-Sha256", token)
			if path == "/identity" {
				io.WriteString(w, fine)
			} else if path == "/ls" {
				fmt.Fprintf(w, `[{"since":"%s"}]`, token)
			} else {
				fmt.Fprintf(w, `{"sha256":"%s","at":"%[1]s","token":7}`, token)
			}
		},
		"sends an answer that breaks off": func(w http.ResponseWriter, path string) {
			w.Header().Set("Content-Length", "1000")
			if path == "/identity" {
				w.Header().Set("Content-Length", strconv.Itoa(len(fine)))
				io.WriteString(w, fine)
				return
			}
			io.WriteString(w, token)
		},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { daemon(w, r.URL.Path) }))
		defer server.Close()
		// The path of a socket may hold it too, and is in the error of a dial.
		for _, addr := range []string{server.URL, "/nonexistent/" + token} {
			called := 0
			for i := range reflect.TypeFor[*Client]().NumMethod() {
				m := reflect.TypeFor[*Client]().Method(i)
				if m.Name == "Close" || m.Name == "Format" {
					continue
				}
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				args := []reflect.Value{reflect.ValueOf(client(t, Options{Addr: addr, Token: token})), reflect.ValueOf(ctx)}
				for j := 2; j < m.Type.NumIn(); j++ {
					switch in := m.Type.In(j); {
					case in.Kind() == reflect.String && m.Name == "Do" && j == 2 || in.Kind() == reflect.String && m.Name == "Stream" && j == 2:
						args = append(args, reflect.ValueOf("GET"))
					case in.Kind() == reflect.String && (m.Name == "Do" || m.Name == "Stream" || m.Name == "Get" || m.Name == "Post"):
						args = append(args, reflect.ValueOf("/path"))
					case in.Kind() == reflect.String:
						args = append(args, reflect.ValueOf("#a"))
					case in == reflect.TypeFor[time.Duration]():
						args = append(args, reflect.ValueOf(time.Second))
					case in == reflect.TypeFor[io.Writer]():
						args = append(args, reflect.ValueOf(io.Discard))
					default:
						args = append(args, reflect.Zero(in))
					}
				}
				failed := false
				for _, out := range m.Func.Call(args) {
					err, ok := out.Interface().(error)
					if !ok {
						continue
					}
					failed = true
					for e := err; e != nil; e = errors.Unwrap(e) {
						if text := fmt.Sprintf("%v %+v %#v", e, e, e); strings.Contains(e.Error(), token) {
							t.Errorf("a daemon that %s, %s at %s: the token is in %s", what, m.Name, addr, text)
						}
					}
				}
				if m.Name == "Do" && what != "answers with what cannot be read" && what != "sends an answer that breaks off" {
					if body := m.Func.Call(args)[0].Bytes(); bytes.Contains(body, []byte(token)) {
						t.Errorf("a daemon that %s: the token is in the body of a refusal: %s", what, body)
					}
				}
				if strings.Contains(what, "identity in") && !failed && m.Name != "AnswerWarning" && m.Name != "CanAnswer" {
					t.Errorf("%s made nothing of a daemon that %s", m.Name, what)
				}
				called++
				cancel()
			}
			if called < 25 {
				t.Fatalf("only %d methods were called", called)
			}
		}
	}
}

func TestACancelledWaitLosesNoMessage(t *testing.T) {
	for _, tlsOn := range []bool{false, true} {
		t.Run(fmt.Sprint("tls ", tlsOn), func(t *testing.T) {
			d := newDaemon(t, tlsOn, "#a@h")
			c := d.client(t, "#a@h")
			const rounds = 150
			seen := map[string]int{}
			returned := 0
			for i := range rounds {
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() { // close to the cancel, on either side of it
					defer close(done)
					time.Sleep(time.Duration(i%30) * 20 * time.Microsecond)
					if _, err := d.bus.Send(protocol.Envelope{From: "admin@h", To: "#a@h", Body: fmt.Sprint(i)}); err != nil {
						t.Error(err)
					}
				}()
				time.AfterFunc(300*time.Microsecond+time.Duration(i%7)*50*time.Microsecond, cancel)
				m, err := c.Consume(ctx, Read{Wait: 20 * time.Second})
				if m != nil {
					seen[m.Body]++
					returned++
				} else if !errors.Is(err, context.Canceled) {
					t.Fatalf("round %d: %v", i, err)
				}
				cancel()
				<-done
			}
			for {
				m, err := c.Consume(t.Context(), Read{Wait: 50 * time.Millisecond})
				if err != nil {
					t.Fatal(err)
				}
				if m == nil {
					break
				}
				seen[m.Body]++
			}
			for i := range rounds {
				if n := seen[fmt.Sprint(i)]; n != 1 {
					t.Errorf("message %d was taken %d times", i, n)
				}
			}
			t.Logf("%d of %d came back from the read they met", returned, rounds)
		})
	}
}

// The daemon has handed the message over when the wait is given up: it comes back.
func TestAMessageAlreadyHandedOverComesBackFromACancelledWait(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/identity" {
			io.WriteString(w, `{"protocol":1,"protocol_min":1}`)
			return
		}
		cancel()
		<-r.Context().Done() // the reader has let go
		io.WriteString(w, `{"message_id":"m1","body":"kept"}`)
	}))
	defer srv.Close()
	m, err := client(t, Options{Addr: srv.URL, Token: "t"}).Consume(ctx, Read{Wait: time.Second})
	if err != nil || m == nil || m.Body != "kept" {
		t.Errorf("%+v, %v", m, err)
	}
}

func TestMessagesGoOutAndAnswersComeBack(t *testing.T) {
	d := newDaemon(t, false, "#a@h", "#b@h")
	a, b := d.client(t, "#a@h"), d.client(t, "#b@h")
	ctx := t.Context()
	served := make(chan error, 1)
	go func() {
		m, err := b.Consume(ctx, Read{Wait: 10 * time.Second})
		if err == nil {
			if _, err = b.Send(ctx, RouteOf(m.Envelope).Receipt(protocol.ReceiptAck)); err == nil {
				_, err = b.Send(ctx, RouteOf(m.Envelope).Reply("to "+m.Body))
			}
		}
		served <- err
	}()
	for len(served) == 0 && d.bus.Status().Waiting == 0 {
		time.Sleep(time.Millisecond)
	}
	bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var receipts []string
	m, err := a.Call(bounded, protocol.Envelope{To: "#b@h", Topic: "t", Tag: "g", Body: "question", ReplyTo: &protocol.ReplyTo{Name: "#a@h", Topic: "t", Tag: "g"}},
		10*time.Second, Hear{Receipt: func(e protocol.Envelope) { receipts = append(receipts, e.Receipt) }})
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	if err != nil || m.Body != "to question" || fmt.Sprint(receipts) != "[ack]" {
		t.Errorf("%+v, %v, receipts %v", m, err, receipts)
	}
	if known, err := a.Known(ctx, "#nobody@h"); known || err != nil {
		t.Errorf("an unknown name: %v, %v", known, err)
	}
	if known, err := a.Known(ctx, "#b@h"); !known || err != nil {
		t.Errorf("a known name: %v, %v", known, err)
	}
	if _, err := a.Send(ctx, protocol.Envelope{To: "#nobody@h", Body: "x"}); err == nil || errors.As(err, new(OutcomeUnknown)) {
		t.Errorf("a refused send: %v", err)
	}
	d.Close()
	if _, err := a.Send(ctx, protocol.Envelope{To: "#b@h", Body: "x"}); !errors.As(err, new(OutcomeUnknown)) || !Away(err) {
		t.Errorf("a send whose answer never came: %v", err)
	}
	// A second reader is refused at once, and says which refusal it is.
	e := newDaemon(t, false, "#a@h")
	first, stop := context.WithCancel(ctx)
	defer stop()
	go e.client(t, "#a@h").Consume(first, Read{Wait: 10 * time.Second})
	for e.bus.Status().Waiting == 0 {
		time.Sleep(time.Millisecond)
	}
	var refused *Refusal
	if _, err := e.client(t, "#a@h").Consume(ctx, Read{Wait: 10 * time.Second}); !errors.As(err, &refused) || !refused.SecondReader() {
		t.Errorf("a second reader: %v", err)
	}
}

func TestStoresPassTheDaemonsAnswerOn(t *testing.T) {
	d := newDaemon(t, false, "#a@h")
	c, ctx := d.client(t, "#a@h"), t.Context()
	raw, err := c.Lock(ctx, "#a@h", "l", "30s", "0s")
	if err != nil || !json.Valid(raw) {
		t.Fatalf("lock: %s, %v", raw, err)
	}
	if raw, err := c.LockHolders(ctx, "#a@h"); err != nil || !strings.Contains(string(raw), `"l"`) {
		t.Errorf("holders: %s, %v", raw, err)
	}
	if _, err := c.ReleaseLock(ctx, "#a@h", "l", false); err != nil {
		t.Errorf("release: %v", err)
	}
	if _, err := c.KVSet(ctx, map[string]any{"record": "#a@h", "name": "n", "kind": "string", "value": "v"}); err != nil {
		t.Logf("this fixture keeps no values: %v", err)
	}
	var refused *Refusal
	if _, err := c.ScheduleGet(ctx, "nope"); !errors.As(err, &refused) || refused.Text == "" {
		t.Errorf("a schedule that is not there: %v", err)
	}
}

func TestOneDaemonIsOneAddressHoweverWritten(t *testing.T) {
	for _, same := range [][]string{
		{"http://localhost:80", "http://LOCALHOST", "http://localhost/", "http://localhost.:80/"},
		{"https://bus.example:443/x", "https://BUS.example/x/"},
		{"/run/x/../x/bus.sock", "/run/x/bus.sock", "/run//x/bus.sock"},
	} {
		for _, a := range same[1:] {
			if CanonicalAddr(a) != CanonicalAddr(same[0]) {
				t.Errorf("%s is %s, %s is %s", a, CanonicalAddr(a), same[0], CanonicalAddr(same[0]))
			}
		}
	}
	for _, two := range [][2]string{{"http://h", "https://h"}, {"http://h:81", "http://h"}, {"http://h/a", "http://h/A"}, {"/a/b.sock", "/a/B.sock"}} {
		if CanonicalAddr(two[0]) == CanonicalAddr(two[1]) {
			t.Errorf("%s and %s are one", two[0], two[1])
		}
	}
}
