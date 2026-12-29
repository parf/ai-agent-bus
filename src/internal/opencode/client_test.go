package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const password = "the-password"

// fake answers as OpenCode 2 does: under /api, with the answer under "data". It
// refuses what OpenCode would not understand.
type fake struct {
	asked    []string
	prompts  []map[string]any
	list     string
	broken   map[string]int // status by path
	password string
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if user, pass, _ := r.BasicAuth(); user != "opencode" || pass != f.password {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	f.asked = append(f.asked, r.Method+" "+r.URL.RequestURI())
	if status := f.broken[r.URL.Path]; status != 0 {
		w.Header().Set("Location", "/api/config")
		w.WriteHeader(status)
		io.WriteString(w, "no: a private text")
		return
	}
	say := func(data string) { fmt.Fprintf(w, `{"data":%s}`, data) }
	switch r.Method + " " + r.URL.Path {
	case "GET /api/config":
		say("[]")
	case "GET /api/session":
		say(f.list)
	case "POST /api/session":
		say(`{"id":"ses_new","title":"New session - 2026-12-25T15:04:05.123Z"}`)
	case "GET /api/session/ses_1":
		say(`{"id":"ses_1","title":"A title"}`)
	case "POST /api/session/ses_1/prompt":
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		f.prompts = append(f.prompts, body)
		say(`{"id":"msg_1"}`)
	case "POST /api/session/ses_1/interrupt":
		say(`{"interrupted":true}`)
	case "POST /api/session/ses_1/compact", "POST /api/experimental/session/ses_1/wait", "POST /api/experimental/mcp/agent-bus/disconnect", "POST /api/experimental/mcp/agent-bus/connect":
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func client(t *testing.T, f *fake) *Client {
	f.password = password
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	return New(server.URL, password, func() error { return nil })
}

func TestSessions(t *testing.T) {
	f := &fake{list: `[
		{"id":"ses_3","title":"Newest","location":{"directory":"/work/"}},
		{"id":"ses_child","title":"A subagent's","parentID":"ses_3"},
		{"id":"ses_other","title":"Elsewhere","location":{"directory":"/other"}},
		{"id":"ses_1","title":null}]`}
	c := client(t, f)
	got, err := c.Sessions(t.Context(), "/work")
	if want := []Session{{"ses_3", "Newest"}, {"ses_1", ""}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := c.Sessions(t.Context(), "/a b&c"); err != nil || f.asked[1] != "GET /api/session?parentID=null&directory=%2Fa+b%26c" {
		t.Fatalf("asked %q, %v", f.asked, err)
	}
	for _, list := range []string{"null", "{}", `[{"title":"no ID"}]`, `[{"id":"--server=http://x"}]`} {
		f.list = list
		if got, err := c.Sessions(t.Context(), "/work"); err == nil {
			t.Errorf("%s gave %v", list, got)
		}
	}
}

func TestOneSession(t *testing.T) {
	f := &fake{}
	c := client(t, f)
	if s, err := c.NewSession(t.Context()); err != nil || s != (Session{"ses_new", "New session - 2026-12-25T15:04:05.123Z"}) {
		t.Fatalf("got %v, %v", s, err)
	}
	if title, err := c.Title(t.Context(), "ses_1"); err != nil || title != "A title" {
		t.Fatalf("got %q, %v", title, err)
	}
	if err := c.Prompt(t.Context(), "ses_1", "Hello <you>\nthere", "m1"); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"id": "msg_m1", "text": "Hello <you>\nthere", "delivery": "queue", "metadata": map[string]any{"source": "agent-bus", "message_id": "m1"}}
	if len(f.prompts) != 1 || !reflect.DeepEqual(f.prompts[0], want) {
		t.Fatalf("got %v", f.prompts)
	}
	f.asked = nil
	if err := c.Interrupt(t.Context(), "ses_1"); err != nil {
		t.Fatal(err)
	}
	// Idle is asked for only after the turn was told to end.
	if want := []string{"POST /api/session/ses_1/interrupt?resume=false", "POST /api/experimental/session/ses_1/wait"}; !reflect.DeepEqual(f.asked, want) {
		t.Fatalf("asked %q", f.asked)
	}
}

func TestReconnect(t *testing.T) {
	const at = "/api/experimental/mcp/agent-bus/"
	f := &fake{}
	r := &Runtime{client: client(t, f)}
	if err := r.StartTools(t.Context()); err != nil || !reflect.DeepEqual(f.asked, []string{"POST " + at + "disconnect", "POST " + at + "connect"}) {
		t.Errorf("asked %q, %v", f.asked, err)
	}
	f.broken = map[string]int{at + "connect": http.StatusNotFound}
	if err := r.StartTools(t.Context()); err == nil {
		t.Error("nobody is told that they stay ended")
	}
}

type hanging struct{}

func (hanging) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// The old tools have as long to end as the new ones to start.
func TestReconnectWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New("http://x", "p", nil)
		c.http.Transport = hanging{}
		began := time.Now()
		if err := c.Reconnect(t.Context(), "agent-bus"); err == nil || time.Since(began) != 2*askWait {
			t.Errorf("%v after %s", err, time.Since(began))
		}
	})
}

func TestNoIsAnError(t *testing.T) {
	for _, status := range []int{302, 400, 500} {
		f := &fake{broken: map[string]int{"/api/session/ses_1/prompt": status, "/api/session/ses_1/interrupt": status}}
		c := client(t, f)
		err := c.Prompt(t.Context(), "ses_1", "a private text", "m1")
		var no *Refused
		if !errors.As(err, &no) || no.Status != status || strings.Contains(err.Error(), "private") {
			t.Errorf("%d: %v", status, err)
		}
		if err := c.Interrupt(t.Context(), "ses_1"); err == nil {
			t.Errorf("%d: a turn that goes on counts as ended", status)
		}
		if len(f.asked) != 2 {
			t.Errorf("%d: asked %q: a redirect was followed, or the wait was asked for", status, f.asked)
		}
	}
}

func TestReady(t *testing.T) {
	f := &fake{}
	if err := client(t, f).Ready(t.Context()); err != nil || len(f.asked) != 1 {
		t.Fatalf("asked %q, %v", f.asked, err)
	}
	// It is still starting.
	f = &fake{broken: map[string]int{"/api/config": 503}}
	c := client(t, f)
	checks := 0
	c.check = func() error {
		if checks++; checks == 3 {
			delete(f.broken, "/api/config")
		}
		return nil
	}
	if err := c.Ready(t.Context()); err != nil || checks != 3 {
		t.Fatalf("%d checks, %v", checks, err)
	}
}

// Asking whose listener it is reads the whole list of processes.
func TestOneCheckForOneConnection(t *testing.T) {
	checks := 0
	f := &fake{list: "[]", broken: map[string]int{"/api/session/ses_9": http.StatusNotFound}}
	c := client(t, f)
	c.check = func() error { checks++; return nil }
	for range 3 {
		c.Sessions(t.Context(), "/work")
		c.Title(t.Context(), "ses_1")
		c.Title(t.Context(), "ses_9")
		c.Interrupt(t.Context(), "ses_1")
	}
	if len(f.asked) < 12 || checks != 1 {
		t.Errorf("%d checks for %q", checks, f.asked)
	}
	c.http.CloseIdleConnections()
	if c.Sessions(t.Context(), "/work"); checks != 2 {
		t.Errorf("%d checks for two connections", checks)
	}
}

type never struct{}

func (never) RoundTrip(*http.Request) (*http.Response, error) { return nil, errors.New("not yet") }

func TestReadyGivesUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New("http://127.0.0.1:1", password, func() error { return nil })
		c.http.Transport = never{}
		began := time.Now()
		if err := c.Ready(t.Context()); err == nil || err.Error() != "the OpenCode server did not become ready" {
			t.Fatalf("got %v", err)
		}
		if took := time.Since(began); took != readyWait {
			t.Fatalf("it took %s", took)
		}
		if readyWait < 70*time.Second {
			t.Errorf("only %s, and the launcher before had 70 s", readyWait)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := c.Ready(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	})
}

// late is a server that takes requests from ready on, and takes its time for each.
type late struct {
	ready time.Time
	takes time.Duration
}

func (l late) RoundTrip(r *http.Request) (*http.Response, error) {
	if time.Now().Before(l.ready) {
		return nil, errors.New("not yet")
	}
	select {
	case <-r.Context().Done():
		return nil, r.Context().Err()
	case <-time.After(l.takes):
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: r}, nil
	}
}

func TestReadyWaitsForALateServer(t *testing.T) {
	for _, l := range []struct{ after, takes, most time.Duration }{{20 * time.Second, 0, 21 * time.Second}, {0, 2 * time.Second, 10 * time.Second}} {
		synctest.Test(t, func(t *testing.T) {
			c := New("http://127.0.0.1:1", password, func() error { return nil })
			began := time.Now()
			c.http.Transport = late{began.Add(l.after), l.takes}
			if err := c.Ready(t.Context()); err != nil || time.Since(began) > l.most {
				t.Errorf("ready after %s, each answer in %s: %v after %s", l.after, l.takes, err, time.Since(began))
			}
		})
	}
}

func TestReadyEndsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		began := time.Now()
		dead := errors.New("the server has ended")
		c := New("http://127.0.0.1:1", password, func() error {
			if time.Since(began) >= 3*time.Second {
				return dead
			}
			return nil
		})
		c.http.Transport = never{}
		if err := c.Ready(t.Context()); err != dead || time.Since(began) > 3*time.Second+readyEvery {
			t.Errorf("the server has ended: %v after %s", err, time.Since(began))
		}
		// Ctrl-C while an answer is waited for.
		c.check, c.http.Transport = func() error { return nil }, late{takes: time.Hour}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		began = time.Now()
		time.AfterFunc(20*time.Second, cancel)
		if err := c.Ready(ctx); !errors.Is(err, context.Canceled) || time.Since(began) != 20*time.Second {
			t.Errorf("stopped by the person: %v after %s", err, time.Since(began))
		}
	})
}

// The password goes nowhere once the server is not ours any more, to no proxy,
// and into no text.
func TestPasswordStaysHere(t *testing.T) {
	proxied := false
	proxy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { proxied = true }))
	defer proxy.Close()
	for _, name := range []string{"HTTP_PROXY", "http_proxy", "ALL_PROXY"} {
		t.Setenv(name, proxy.URL)
	}
	f := &fake{list: "[]"}
	c := client(t, f)
	if p := c.http.Transport.(*http.Transport).Proxy; p != nil {
		t.Fatal("it asks for a proxy")
	}
	if _, err := c.Sessions(t.Context(), "/work"); err != nil || proxied {
		t.Fatalf("proxied %v, %v", proxied, err)
	}
	f.asked = nil
	gone := errors.New("not ours")
	c.check = func() error { return gone }
	c.http.CloseIdleConnections()
	_, listed := c.Sessions(t.Context(), "/work")
	_, made := c.NewSession(t.Context())
	_, titled := c.Title(t.Context(), "ses_1")
	for _, err := range []error{listed, made, titled, c.Ready(t.Context()), c.Prompt(t.Context(), "ses_1", "x", "m"), c.Interrupt(t.Context(), "ses_1")} {
		if !errors.Is(err, gone) {
			t.Errorf("got %v", err)
		}
	}
	if len(f.asked) != 0 {
		t.Errorf("asked %q", f.asked)
	}
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		if text := fmt.Sprintf(format, c); strings.Contains(text, password) {
			t.Errorf("%s shows it: %s", format, text)
		}
	}
}
