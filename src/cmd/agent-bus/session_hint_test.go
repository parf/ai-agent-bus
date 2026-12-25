package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const askedAsSession = "This shell acts as its session, #codex/s@h. Whether to do this as your User is for them to decide: ask them. If you are the User, use a terminal of your own."

// refusingBus answers /identity and /status, and every other call with code
// and text, as a refusal for lack of rights.
func refusingBus(t *testing.T, code int, text string) string {
	t.Helper()
	return refusingBusOf(t, code, "acl", text)
}

func refusingBusOf(t *testing.T, code int, kind, text string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		switch r.URL.Path {
		case "/identity":
			io.WriteString(w, `{"protocol":1,"protocol_min":1}`)
		case "/status":
			io.WriteString(w, `{"you":"#codex/s@h"}`)
		default:
			w.WriteHeader(code)
			io.WriteString(w, `{"error":"`+text+`","kind":"`+kind+`"}`)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// A verb that the bus refuses for lack of rights says whom it asked as, and
// that acting as the User is theirs to decide, whatever way it goes to the bus.
func TestARefusalForLackOfRightsNamesTheSession(t *testing.T) {
	bus := refusingBus(t, http.StatusForbidden, "the bus says no")
	file := writeSession(t, map[string]string{"AGENT_BUS_ADDR": bus, "AGENT_BUS_TOKEN": "session-token-of-a-usual-length", "AGENT_BUS_NAME": "#codex/s@h"})
	session := map[string]string{"AGENT_BUS_SESSION_FILE": file, "AGENT_BUS_ADDR": bus}
	some := filepath.Join(t.TempDir(), "some")
	if err := os.WriteFile(some, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"register #x@h", "unregister #x@h", "manage #x@h --descr=new", "config #x@h", "secret #x@h", "secret #x@h value", "token #x@h", "token #x@h --rotate",
		"ls", "ls #x@h", "may-send #x@h", "send #x@h hi", "call #x@h hi", "consume", "publish --channel=#x@h hi", "lock #x@h a", "try-lock #x@h a",
		"release #x@h a", "extend #x@h a", "holders #x@h", "kv get #x@h a", "kv set #x@h a 1", "schedule list", "schedule in #x@h 1h #y@h hi", "schedule delete 1", "bigfile put #x@h some " + some, "bigfile get #x@h some",
		"bigfile ls #x@h", "bigfile rm #x@h some", "group @g", "run #x@h -- true",
	} {
		out, err := cliRun(t, session, strings.Split(line, " ")...)
		if err == nil || !strings.Contains(out, "the bus says no") || !strings.HasSuffix(out, "\n"+askedAsSession+"\n") {
			t.Errorf("%s: want the refusal and then the hint, got %v:\n%s", line, err, out)
		}
		if strings.Contains(out, "session-token") {
			t.Errorf("%s: the token was printed", line)
		}
		printsNoWayOut(t, out)
	}
}

// A call's own way to the bus counts too, not only the lookups before it.
func TestARefusedCallNamesTheSession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/identity":
			io.WriteString(w, `{"protocol":1,"protocol_min":1}`)
		case "/send":
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"error":"the bus says no","kind":"acl"}`)
		default:
			io.WriteString(w, `{"you":"#codex/s@h","name":"#codex/s@h"}`)
		}
	}))
	t.Cleanup(server.Close)
	file := writeSession(t, map[string]string{"AGENT_BUS_ADDR": server.URL, "AGENT_BUS_TOKEN": "session-token", "AGENT_BUS_NAME": "#codex/s@h"})
	out, err := cliRun(t, map[string]string{"AGENT_BUS_SESSION_FILE": file, "AGENT_BUS_ADDR": server.URL}, "call", "#x@h", "hi")
	if err == nil || !strings.HasSuffix(out, "\n"+askedAsSession+"\n") {
		t.Errorf("want the hint, got %v:\n%s", err, out)
	}
}

// The line belongs to a lack of rights and to a session's name alone.
func TestOtherFailuresDoNotNameTheSession(t *testing.T) {
	for _, code := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusNotFound, http.StatusConflict} {
		bus := refusingBus(t, code, "the bus says no")
		file := writeSession(t, map[string]string{"AGENT_BUS_ADDR": bus, "AGENT_BUS_TOKEN": "session-token", "AGENT_BUS_NAME": "#codex/s@h"})
		for _, line := range []string{"register #x@h", "token #x@h", "call #x@h hi"} {
			out, err := cliRun(t, map[string]string{"AGENT_BUS_SESSION_FILE": file, "AGENT_BUS_ADDR": bus}, strings.Split(line, " ")...)
			if err == nil || strings.Contains(out, "This shell acts as") {
				t.Errorf("%d, %s: %v\n%s", code, line, err, out)
			}
		}
	}
	// The daemon says 403 for these too, and another name does not help there.
	for _, kind := range []string{"enrolment", "suspended", ""} {
		bus := refusingBusOf(t, http.StatusForbidden, kind, "the bus says no")
		file := writeSession(t, map[string]string{"AGENT_BUS_ADDR": bus, "AGENT_BUS_TOKEN": "session-token", "AGENT_BUS_NAME": "#codex/s@h"})
		for _, line := range []string{"register #x@h", "token #x@h", "call #x@h hi", "bigfile get #x@h some"} {
			out, err := cliRun(t, map[string]string{"AGENT_BUS_SESSION_FILE": file, "AGENT_BUS_ADDR": bus}, strings.Split(line, " ")...)
			if err == nil || !strings.Contains(out, "the bus says no") || strings.Contains(out, "This shell acts as") {
				t.Errorf("kind %q, %s: %v\n%s", kind, line, err, out)
			}
		}
	}
	bus := refusingBus(t, http.StatusForbidden, "the bus says no")
	out, err := cliRun(t, map[string]string{"AGENT_BUS_ADDR": bus, "AGENT_BUS_TOKEN": "own-token"}, "register", "#x@h")
	if err == nil || strings.Contains(out, "This shell acts as") {
		t.Errorf("no session: %v\n%s", err, out)
	}
}

// Some verbs say "no such name" for a record that the caller may not see. Only
// they get the line then, and it says that the name may not exist.
func TestANameThatMayBeHiddenNamesTheSession(t *testing.T) {
	const line = "This shell acts as its session, #codex/s@h: the name may not exist, or this session may not see it. Whether to do this as your User is for them to decide: ask them. If you are the User, use a terminal of your own."
	run := func(text, args string) string {
		bus := refusingBus(t, http.StatusNotFound, text)
		file := writeSession(t, map[string]string{"AGENT_BUS_ADDR": bus, "AGENT_BUS_TOKEN": "session-token", "AGENT_BUS_NAME": "#codex/s@h"})
		out, err := cliRun(t, map[string]string{"AGENT_BUS_SESSION_FILE": file, "AGENT_BUS_ADDR": bus}, strings.Split(args, " ")...)
		if err == nil {
			t.Errorf("%s: not refused:\n%s", args, out)
		}
		return out
	}
	for _, args := range []string{"ls #x@h", "manage #x@h --descr=new", "config #x@h", "secret #x@h", "schedule get 1", "unsubscribe x@h"} {
		if out := run("no such name: #x@h", args); !strings.HasSuffix(out, "\n"+line+"\n") {
			t.Errorf("%s: want the hint, got:\n%s", args, out)
		}
	}
	for _, args := range []string{"send #x@h hi", "call #x@h hi", "token #x@h", "lock #x@h a"} {
		if out := run("no such name: #x@h", args); strings.Contains(out, "This shell acts as") {
			t.Errorf("%s: a typo got the hint:\n%s", args, out)
		}
	}
	if out := run("that record holds no secret: #x@h", "secret #x@h"); strings.Contains(out, "This shell acts as") {
		t.Errorf("a record that the session sees got the hint:\n%s", out)
	}
}

// `run` acts as its agent once it has the agent's token: a refusal after that
// is the agent's, not the session's.
func TestARunnerNoLongerActsAsTheSession(t *testing.T) {
	t.Setenv("AGENT_BUS_TOKEN", "session-token")
	t.Setenv("AGENT_BUS_ADDR", "http://127.0.0.1:1")
	sessionName = "#codex/s@h"
	defer func() { sessionName = "" }()
	useToken("agent-token")
	if sessionName != "" {
		t.Errorf("still %s", sessionName)
	}
}

// The other kind for a lack of rights.
func TestARefusalForLackOfAuthorityNamesTheSession(t *testing.T) {
	bus := refusingBusOf(t, http.StatusForbidden, "authority", "the bus says no")
	file := writeSession(t, map[string]string{"AGENT_BUS_ADDR": bus, "AGENT_BUS_TOKEN": "session-token", "AGENT_BUS_NAME": "#codex/s@h"})
	out, err := cliRun(t, map[string]string{"AGENT_BUS_SESSION_FILE": file, "AGENT_BUS_ADDR": bus}, "register", "#x@h")
	if err == nil || !strings.HasSuffix(out, "\n"+askedAsSession+"\n") {
		t.Errorf("want the hint, got %v:\n%s", err, out)
	}
}

// A key proves another name than the session's, and what is refused then was
// asked by that one.
func TestATokenAskedByKeyIsNotTheSessions(t *testing.T) {
	bus := refusingBus(t, http.StatusForbidden, "the bus says no")
	file := writeSession(t, map[string]string{"AGENT_BUS_ADDR": bus, "AGENT_BUS_TOKEN": "session-token", "AGENT_BUS_NAME": "#codex/s@h"})
	out, err := cliRun(t, map[string]string{"AGENT_BUS_SESSION_FILE": file, "AGENT_BUS_ADDR": bus}, "token", "alice@h", "--key=some", "--rotate")
	if err == nil || !strings.Contains(out, "the bus says no") || strings.Contains(out, "This shell acts as") {
		t.Errorf("%v:\n%s", err, out)
	}
}

// What fails after a good answer is not the refusal before it.
func TestAnEarlierRefusalSaysNothingOfALaterFailure(t *testing.T) {
	code, body := http.StatusForbidden, `{"error":"the bus says no","kind":"acl"}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/identity" {
			io.WriteString(w, `{"protocol":1,"protocol_min":1}`)
			return
		}
		w.WriteHeader(code)
		io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	t.Setenv("AGENT_BUS_ADDR", server.URL)
	t.Setenv("AGENT_BUS_TOKEN", "session-token")
	// An earlier test's call has bound the shared transport to its own server.
	saved := transport
	transport = sync.OnceValues(connect)
	sessionName = "#codex/s@h"
	answered.Store(nil) // of an earlier test
	defer func() { transport, sessionName = saved, ""; answered.Store(nil) }()
	local := errors.New("no such file")
	if hint := sessionHint("ls", local); hint != "" {
		t.Errorf("nothing was asked yet: %s", hint)
	}
	for _, want := range []bool{true, false} {
		if _, got, err := call("GET", "/ls", nil, nil); err != nil || got != code {
			t.Fatalf("%d %v", got, err)
		}
		if hint := sessionHint("ls", local); (hint != "") != want {
			t.Errorf("after %d: %q", code, hint)
		}
		code, body = http.StatusOK, `{}`
	}
}
