package stores

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/egress"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// session is one session's server on a daemon that handle plays.
func newSession(t *testing.T, token, dir string, handle http.HandlerFunc) *mcp.Server {
	t.Helper()
	d := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/identity" {
			io.WriteString(w, `{"protocol":1,"protocol_min":1}`)
			return
		}
		handle(w, r)
	}))
	t.Cleanup(d.Close)
	bus, err := busclient.New(busclient.Options{Addr: d.URL, Token: token})
	check(t, err)
	t.Cleanup(bus.Close)
	s, err := mcp.New(mcp.Options{Name: "#a@h", Tools: Tools(bus, "#a@h", dir, nil), Resources: NewResources(bus, egress.Route{})})
	check(t, err)
	return s
}

// The bus may grant a lock at the moment that a rename ends the wait for it.
func TestALockGrantedAsTheSessionIsRenamed(t *testing.T) {
	const granted = `{"granted":true,"holder":"#old@h"}`
	for _, c := range []struct {
		what, lock string // the bus's answer, or empty if it is lost
		status     int
		release    int // the bus's status for it
		released   int
		want, not  string
	}{
		{"granted", granted, 200, 200, 1, "was not taken", "not known"},
		{"granted and not given back", granted, 200, 503, 1, "#old@h holds it until its ttl of 60s ends", "was not taken"},
		{"the answer is lost", "", 200, 200, 0, "not known whether the lock was taken: if it was, #old@h holds it until its ttl of 60s ends", "was not taken"},
		{"refused", `{"error":"held by #x@h","kind":"held"}`, 409, 200, 0, "held by #x@h", "renamed"},
	} {
		t.Run(c.what, func(t *testing.T) {
			var released atomic.Int32
			d := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/identity":
					io.WriteString(w, `{"protocol":1,"protocol_min":1}`)
				case "/lock":
					if c.lock == "" {
						panic(http.ErrAbortHandler)
					}
					w.WriteHeader(c.status)
					io.WriteString(w, c.lock)
				default:
					released.Add(1)
					w.WriteHeader(c.release)
				}
			}))
			defer d.Close()
			bus, err := busclient.New(busclient.Options{Addr: d.URL, Token: "t"})
			check(t, err)
			defer bus.Close()
			s := &session{bus: bus, name: "#old@h"}
			got, err := bus.Lock(t.Context(), "r@h", "n", "60s", "30s")
			answer, err := s.leftWait(t.Context(), []string{"r@h", "n", "60s"}, got, err)
			check(t, err)
			said, _ := json.Marshal(answer)
			if !answer.IsError || !strings.Contains(string(said), c.want) || strings.Contains(string(said), c.not) || int(released.Load()) != c.released {
				t.Errorf("released %d times, and says %s", released.Load(), said)
			}
		})
	}
}

func request(t *testing.T, s *mcp.Server, ctx context.Context, name string, args any) (result, fail any) {
	t.Helper()
	method, params := name, args
	if !strings.Contains(name, "/") {
		method, params = "tools/call", map[string]any{"name": name, "arguments": args}
	}
	line, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	check(t, err)
	out := s.Respond(ctx, line)
	if out == nil {
		return nil, nil
	}
	var v struct{ Result, Error any }
	check(t, json.Unmarshal(out, &v))
	return v.Result, v.Error
}

// text is a tool's answer, an error marked by a leading "!".
func text(t *testing.T, s *mcp.Server, name string, args any) string {
	t.Helper()
	r, _ := request(t, s, t.Context(), name, args)
	m, _ := r.(map[string]any)
	if m == nil {
		return "no answer"
	}
	said := m["content"].([]any)[0].(map[string]any)["text"].(string)
	if m["isError"] == true {
		said = "!" + said
	}
	return said
}

func layout(t *testing.T) (dir, outside string) {
	top, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	dir, outside = filepath.Join(top, "allowed"), filepath.Join(top, "allowed-outside")
	check(t, os.MkdirAll(filepath.Join(dir, "sub"), 0700))
	check(t, os.Mkdir(outside, 0700))
	for path, text := range map[string]string{outside + "/secret": "s", dir + "/in": "value\n", dir + "/empty": ""} {
		check(t, os.WriteFile(path, []byte(text), 0600))
	}
	for link, to := range map[string]string{"link-in": dir + "/in", "link-out": outside + "/secret", "dir-out": outside} {
		check(t, os.Symlink(to, filepath.Join(dir, link)))
	}
	check(t, syscall.Mkfifo(dir+"/fifo", 0600))
	return dir, outside
}

type asked struct {
	Method string            `json:"method"`
	Path   string            `json:"path"`
	Query  map[string]string `json:"query"`
	Body   any               `json:"body"`
}

// The examples are how today's face answered, recorded by
// src/mcp/light-catalogue.ts. This client asks the daemon the same and answers
// the same.
func TestEveryExampleIsAnsweredAsTodaysFaceAnswersIt(t *testing.T) {
	var examples []struct {
		Name    string
		Args    json.RawMessage
		Replies map[string]struct {
			Status  int
			Body    string
			Headers map[string]string
		}
		Asked  []asked
		Answer json.RawMessage
	}
	data, err := os.ReadFile("testdata/examples.json")
	check(t, err)
	check(t, json.Unmarshal(data, &examples))
	dir, _ := layout(t)
	tried := map[string]bool{}
	for i, e := range examples {
		tried[e.Name] = true
		var got []asked
		s := newSession(t, "a-token", dir, func(w http.ResponseWriter, r *http.Request) {
			a := asked{Method: r.Method, Path: r.URL.Path}
			for k, v := range r.URL.Query() {
				// Time left is not compared, and a lock tried has none to give.
				if k == "wait" && (a.Path == "/consume" || a.Path == "/try-lock") {
					continue
				}
				if a.Query == nil {
					a.Query = map[string]string{}
				}
				if a.Query[k] = v[0]; k == "tag" {
					a.Query[k] = "TAG"
				}
			}
			body, _ := io.ReadAll(r.Body)
			if len(body) > 0 && json.Unmarshal(body, &a.Body) != nil {
				a.Body = string(body)
			}
			if m, _ := a.Body.(map[string]any); m["tag"] != nil {
				m["tag"] = "TAG"
			}
			if m, _ := a.Body.(map[string]any); a.Path == "/send" { // an envelope's empty fields say nothing
				for k, v := range m {
					if v == "" || v == "0001-01-01T00:00:00Z" {
						delete(m, k)
					}
				}
			}
			got = append(got, a)
			reply, ok := e.Replies[r.URL.Path+"?"+r.URL.RawQuery]
			if !ok {
				if reply, ok = e.Replies[r.URL.Path]; !ok {
					t.Errorf("%d %s: %s was not expected", i, e.Name, r.URL)
				}
			}
			for k, v := range reply.Headers {
				w.Header().Set(k, v)
			}
			w.WriteHeader(max(reply.Status, 200))
			io.WriteString(w, reply.Body)
		})
		var args any
		check(t, json.Unmarshal([]byte(strings.ReplaceAll(string(e.Args), "DIR", dir)), &args))
		result, fail := request(t, s, t.Context(), e.Name, args)
		if fail != nil {
			result = map[string]any{"error": fail}
		}
		var want any
		check(t, json.Unmarshal([]byte(strings.ReplaceAll(string(e.Answer), "DIR", dir)), &want))
		if !reflect.DeepEqual(result, want) {
			t.Errorf("%d %s %s\n got %v\nwant %v", i, e.Name, e.Args, result, want)
		}
		if len(got) != len(e.Asked) || len(got) > 0 && !reflect.DeepEqual(got, e.Asked) {
			t.Errorf("%d %s %s asked\n     %v\nwant %v", i, e.Name, e.Args, got, e.Asked)
		}
	}
	for _, x := range Tools(anyClient(t), "", "", nil) {
		if !tried[x.Name] {
			t.Errorf("%s has no example", x.Name)
		}
	}
	for _, name := range []string{"new", "sub/new"} {
		if v, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(v) != "value\n" {
			t.Errorf("downloaded %s: %q %v", name, v, err)
		}
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".agent-bus-big-*"))
	if len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func anyClient(t *testing.T) *busclient.Client {
	c, err := busclient.New(busclient.Options{Addr: "/nowhere", Token: "a-token"})
	check(t, err)
	return c
}

func TestEverySessionActsAsItselfOnly(t *testing.T) {
	const sessions = 6
	var servers []*mcp.Server
	var mu sync.Mutex
	seen := make([][]string, sessions)
	for i := range sessions {
		// Two of each share a daemon's kind of answer, never a token.
		servers = append(servers, newSession(t, fmt.Sprint("token-", i), "", func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seen[i] = append(seen[i], r.Header.Get("X-Agent-Bus-Token"))
			mu.Unlock()
			io.WriteString(w, "[]")
		}))
	}
	calls := map[string]any{"resources/list": nil}
	for _, x := range Tools(anyClient(t), "", "", nil) {
		if !strings.HasPrefix(x.Name, "ab_bigfile_") {
			calls[x.Name] = map[string]any{"record": "r@h", "name": "n", "ttl": "1s", "id": "x"}
		}
	}
	calls["ab_bigfile_rm"] = map[string]any{"record": "r@h", "name": "n"}
	var wg sync.WaitGroup
	for _, s := range servers {
		wg.Go(func() {
			for name, args := range calls {
				request(t, s, t.Context(), name, args)
			}
		})
	}
	wg.Wait()
	for i, tokens := range seen {
		if len(tokens) != len(calls) || slices.ContainsFunc(tokens, func(x string) bool { return x != fmt.Sprint("token-", i) }) {
			t.Errorf("session %d made %d calls of %d, as %v", i, len(tokens), len(calls), slices.Compact(slices.Sorted(slices.Values(tokens))))
		}
	}
}

func TestACancelledLockWaitEndsAtTheDaemon(t *testing.T) {
	came, ended := make(chan struct{}), make(chan struct{})
	s := newSession(t, "a-token", "", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body) // so that the server watches for the end of the connection
		close(came)
		select {
		case <-r.Context().Done():
			close(ended)
		case <-time.After(5 * time.Second):
		}
	})
	answer := make(chan []byte, 1)
	go func() {
		answer <- s.Respond(t.Context(), []byte(`{"id":7,"method":"tools/call","params":{"name":"ab_lock","arguments":{"record":"r@h","name":"n","ttl":"30s"}}}`))
	}()
	<-came
	s.Respond(t.Context(), []byte(`{"method":"notifications/cancelled","params":{"requestId":7}}`))
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Error("the daemon still waits for a lock nobody will know of")
	}
	if out := <-answer; out != nil {
		t.Errorf("answered %s", out)
	}
}

func TestACancelledDownloadReplacesNothing(t *testing.T) {
	dir, _ := layout(t)
	half := make(chan struct{})
	s := newSession(t, "a-token", dir, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Bigfile-Sha256", strings.Repeat("a", 64))
		w.Header().Set("Content-Length", "6")
		io.WriteString(w, "new")
		w.(http.Flusher).Flush()
		close(half)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-half; cancel() }()
	request(t, s, ctx, "ab_bigfile_get", map[string]string{"record": "r@h", "name": "n", "output_path": "in"})
	v, _ := os.ReadFile(dir + "/in")
	left, _ := filepath.Glob(dir + "/.agent-bus-big-*")
	if string(v) != "value\n" || len(left) > 0 {
		t.Errorf("the file is %q, left behind %v", v, left)
	}
}

func TestADownloadStaysInTheDirectoryItMade(t *testing.T) {
	dir, _ := layout(t)
	const value = "the value"
	s := newSession(t, "a-token", dir, func(w http.ResponseWriter, r *http.Request) {
		made, _ := filepath.Glob(dir + "/.agent-bus-big-*")
		if len(made) != 1 {
			t.Errorf("a download works in %v", made)
			return
		}
		check(t, os.Rename(made[0], dir+"/moved"))
		check(t, os.Mkdir(made[0], 0700))
		check(t, os.WriteFile(made[0]+"/value", []byte("another"), 0600))
		w.Header().Set("X-Bigfile-Sha256", fmt.Sprintf("%x", sha256.Sum256([]byte(value))))
		io.WriteString(w, value)
	})
	got := text(t, s, "ab_bigfile_get", map[string]string{"record": "r@h", "name": "n", "output_path": "in"})
	if v, _ := os.ReadFile(dir + "/in"); strings.HasPrefix(got, "!") || string(v) != value {
		t.Errorf("%s; the file is %q", got, v)
	}
	if other, _ := filepath.Glob(dir + "/.agent-bus-big-*/value"); len(other) != 1 {
		t.Errorf("a directory of somebody else's was removed: %v", other)
	}
}

func TestADownloadWorksOnlyInAPrivateDirectory(t *testing.T) {
	dir := t.TempDir()
	check(t, os.Mkdir(dir+"/private", 0700))
	check(t, os.Mkdir(dir+"/open", 0755))
	check(t, os.Symlink("private", dir+"/link"))
	place, err := os.Open(dir)
	check(t, err)
	defer place.Close()
	for name, want := range map[string]bool{"private": true, "open": false, "link": false, "missing": false} {
		held, err := hold(place, name)
		if (err == nil) != want {
			t.Errorf("%s: %v", name, err)
		}
		if err == nil {
			held.Close()
		}
	}
}

func TestBytesThatAreNotTheValueReplaceNothing(t *testing.T) {
	dir, _ := layout(t)
	s := newSession(t, "a-token", dir, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Bigfile-Sha256", strings.Repeat("a", 64))
		io.WriteString(w, "forged")
	})
	got := text(t, s, "ab_bigfile_get", map[string]string{"record": "r@h", "name": "n", "output_path": "in"})
	if v, _ := os.ReadFile(dir + "/in"); !strings.HasPrefix(got, "!Error: ") || string(v) != "value\n" {
		t.Errorf("%s; the file is %q", got, v)
	}
}

// A path is judged and then opened, and may be changed in between.
func TestALinkPutInPlaceOfAJudgedPathLeadsNowhere(t *testing.T) {
	dir, outside := layout(t)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	check(t, os.Mkdir(dir+"/turn", 0700))
	check(t, os.WriteFile(dir+"/turn/secret", []byte("inside"), 0600))
	check(t, os.Symlink(outside, dir+"/turned"))
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default: // swap the directory and the link that leads out
				_ = os.Rename(dir+"/turn", dir+"/spare")
				_ = os.Rename(dir+"/turned", dir+"/turn")
				_ = os.Rename(dir+"/turn", dir+"/turned")
				_ = os.Rename(dir+"/spare", dir+"/turn")
			}
		}
	})
	read := 0
	for until := time.Now().Add(700 * time.Millisecond); time.Now().Before(until); {
		if f, err := input(dir, "turn/secret"); err == nil {
			v, _ := io.ReadAll(f)
			f.Close()
			if read++; string(v) != "inside" {
				t.Fatalf("read %q from outside", v)
			}
		}
		if place, name, err := output(dir, "turn/new"); err == nil {
			_ = place.WriteFile(name, []byte("x"), 0600)
			place.Close()
		}
	}
	close(stop)
	wg.Wait()
	if _, err := os.Stat(outside + "/new"); err == nil {
		t.Error("wrote outside")
	}
	if read == 0 {
		t.Error("nothing was ever read, so nothing was shown")
	}
}

func TestWithNoUsableDirectoryNoFileIsTouched(t *testing.T) {
	dir, _ := layout(t)
	for given, want := range map[string]string{"": "bigfile is not configured", "  ": "bigfile is not configured", "allowed": "must be an absolute path",
		dir + "/none": "does not name an existing directory", dir + "/in": "does not name an existing directory"} {
		s := newSession(t, "a-token", given, func(http.ResponseWriter, *http.Request) { t.Error("the daemon was asked") })
		for tool, path := range map[string]string{"ab_bigfile_put": "input_path", "ab_bigfile_get": "output_path"} {
			if got := text(t, s, tool, map[string]string{"record": "r@h", "name": "n", path: dir + "/in"}); !strings.Contains(got, want) || got[0] != '!' {
				t.Errorf("%s in %q: %s", tool, given, got)
			}
		}
	}
}
