package opencode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

// The test's own program stands in for OpenCode's server.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		serve()
		return
	}
	os.Exit(m.Run())
}

func serve() {
	time.AfterFunc(time.Minute, func() { os.Exit(3) }) // also when nobody ends it
	if want := Serve("")[1:]; !slices.Equal(os.Args[1:], want) {
		fmt.Printf("no such arguments: %q\n", os.Args[1:])
		os.Exit(2)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	f := &fake{list: `[{"id":"ses_1","title":"A title"},{"id":"ses_0","title":"New session - 2026-12-25T15:04:05.123Z"}]`, password: os.Getenv("OPENCODE_SERVER_PASSWORD"), broken: map[string]int{}}
	if os.Getenv("STAND_IN") == "old" {
		f.broken["/api/config"] = http.StatusNotFound
	}
	if os.Getenv("STAND_IN") == "late" {
		time.Sleep(200 * time.Millisecond) // before it listens, and as long again before it is ready
		f.broken["/api/config"] = http.StatusServiceUnavailable
	}
	ready := time.Now().Add(200 * time.Millisecond)
	dir, _ := os.Getwd()
	fmt.Printf("in %s with %q\nserver listening on http://%s\n", dir, os.Environ(), l.Addr())
	http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/event" {
			for r.Context().Err() == nil {
				fmt.Fprint(w, `data: {"type":"form.replied","data":{"sessionID":"ses_1"}}`+"\n\n"+`data: {"type":"permission.asked","data":{"sessionID":"ses_2"}}`+"\n\n")
				w.(http.Flusher).Flush()
				time.Sleep(50 * time.Millisecond)
			}
			return
		}
		if fmt.Println("asked", r.Method, r.URL.Path); f.broken["/api/config"] == http.StatusServiceUnavailable && time.Now().After(ready) {
			delete(f.broken, "/api/config")
		}
		f.ServeHTTP(w, r)
	}))
}

func opened(t *testing.T, args ...string) (r *Runtime, log string) {
	t.Helper()
	r, place := closed(t, args...)
	if err := r.Open(t.Context(), place); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r, filepath.Join(filepath.Dir(strings.TrimPrefix(place.Settings[0], "AGENT_BUS_SESSION_FILE=")), "server.log")
}

func closed(t *testing.T, args ...string) (*Runtime, launcher.Place) {
	t.Helper()
	run := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(run, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "AGENT_BUS_TOKEN=the-person's", "AGENT_BUS_NAME=#outer", "AB_TAB_TITLE=x")
	return NewRuntime(os.Args[0], dir, args, env, func(line string) { t.Error("it says " + line) }),
		launcher.Place{Tools: "/bin/agent-bus", Settings: []string{"AGENT_BUS_SESSION_FILE=" + filepath.Join(run, "bus-env.json"), "AGENT_BUS_ADDR=/bus.sock"}, State: func(string) {}}
}

func asked(t *testing.T, log string) (out []string) {
	text, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(text)) {
		if what, ok := strings.CutPrefix(line, "asked "); ok && !strings.Contains(what, "/api/config") {
			out = append(out, strings.TrimSpace(what))
		}
	}
	return out
}

func TestRuntime(t *testing.T) {
	t.Setenv("OPENCODE_DISABLE_TERMINAL_TITLE", "") // a launcher around the test has set it
	r, log := opened(t, "--model", "m", "--prompt", "one", "--auto", "--", "two")
	list, err := r.Sessions(t.Context())
	if want := []launcher.Session{{ID: "ses_1", Title: "A title"}, {ID: "ses_0"}}; err != nil || !reflect.DeepEqual(list, want) {
		t.Fatalf("got %v, %v", list, err)
	}
	if s, err := r.New(t.Context(), ""); err != nil || s != (launcher.Session{ID: "ses_new"}) {
		t.Fatalf("got %v, %v", s, err)
	}
	// A reset: the old turn has ended before there is a new conversation.
	if s, err := r.New(t.Context(), "ses_1"); err != nil || s.ID != "ses_new" {
		t.Fatalf("got %v, %v", s, err)
	}
	if got, want := asked(t, log), []string{"GET /api/session", "POST /api/session", "POST /api/session/ses_1/interrupt", "POST /api/experimental/session/ses_1/wait", "POST /api/session"}; !slices.Equal(got, want) {
		t.Errorf("asked %q", got)
	}
	// It never made a new one beside a turn that goes on.
	if s, err := r.New(t.Context(), "ses_unknown"); err == nil {
		t.Errorf("got %v", s)
	}
	for first, want := range map[bool][]string{true: {"--model", "m", "--prompt", "one", "--auto", "--", "two"}, false: {"--model", "m", "--auto"}} {
		cmd, err := r.Command(launcher.Session{ID: "ses_2"}, []string{"AGENT_BUS_NAME=#me"}, first)
		if err != nil {
			t.Fatal(err)
		}
		if want = append([]string{os.Args[0], "--server", r.server.URL, "--session", "ses_2"}, want...); !slices.Equal(cmd.Args, want) || cmd.Dir != r.dir {
			t.Errorf("first %v: %q in %s", first, cmd.Args, cmd.Dir)
		}
		if n := len(cmd.Env); cmd.Env[n-2] != "AGENT_BUS_NAME=#me" || cmd.Env[n-1] != "OPENCODE_SERVER_PASSWORD="+r.password {
			t.Errorf("first %v: its environment ends with %q", first, cmd.Env[n-2:])
		}
		if env := strings.Join(cmd.Env, "\n"); strings.Contains(env, "the-person's") || strings.Contains(env, "#outer") || strings.Contains(env, "AB_TAB_TITLE") {
			t.Errorf("first %v: the outer launcher's settings are in %q", first, cmd.Env)
		}
	}
	text, _ := os.ReadFile(log)
	begin, _, _ := strings.Cut(string(text), "\n")
	if !strings.HasPrefix(begin, "in "+r.dir+" with ") || !strings.Contains(begin, `"PWD=`+r.dir+`"`) || strings.Contains(begin, "the-person's") || strings.Contains(begin, "#outer") {
		t.Errorf("the server is %s", begin)
	}
	if !strings.Contains(begin, `\"command\":[\"/bin/agent-bus\",\"connector\"]`) {
		t.Errorf("the server has other bus tools: %s", begin)
	}
}

// No reset, and after a crash the arguments as they are.
func TestAnUnclearCommandLine(t *testing.T) {
	r, _ := opened(t, "--unknown", "value-or-prompt")
	if _, err := r.Command(launcher.Session{ID: "ses_1"}, nil, true); err != nil {
		t.Error(err)
	}
	if cmd, err := r.Command(launcher.Session{ID: "ses_1"}, nil, false); err == nil || strings.Contains(err.Error(), "value-or-prompt") {
		t.Errorf("got %v, %v", cmd, err)
	}
	if cmd, err := r.Command(launcher.Session{ID: "ses_1"}, []string{}, false); err != nil || !strings.HasSuffix(strings.Join(cmd.Args, " "), " --session ses_1 --unknown value-or-prompt") {
		t.Errorf("after a crash: %v, %v", cmd, err)
	}
}

func TestRuntimeEnds(t *testing.T) {
	r, _ := opened(t)
	select {
	case <-r.Down():
		t.Fatal("it is down")
	default:
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.Down():
	case <-time.After(5 * time.Second):
		t.Fatal("the server outlived its session")
	}
	if _, err := r.Sessions(t.Context()); err == nil {
		t.Error("a password went to a port that is nobody's")
	}
}

func TestOpenFails(t *testing.T) {
	t.Setenv("STAND_IN", "old") // OpenCode 1 has another server
	r, place := closed(t)
	defer r.Close()
	ctx, cancel := context.WithTimeoutCause(t.Context(), 700*time.Millisecond, fmt.Errorf("not ready"))
	defer cancel()
	err := r.Open(ctx, place)
	if err == nil || !strings.Contains(err.Error(), "not ready; its log: ") {
		t.Fatalf("got %v", err)
	}
	if err := r.Close(); err != nil {
		t.Error(err)
	}
	if strings.Contains(err.Error(), r.password) {
		t.Errorf("the password is in %q", err)
	}
}

// A slow start says what it waits for, once, whether the server listens already or not.
func TestSlowStartSaysSo(t *testing.T) {
	t.Setenv("STAND_IN", "late")
	r, place := closed(t)
	said := make(chan string, 9)
	r.warn, r.slow = func(line string) { said <- line }, 50*time.Millisecond
	if err := r.Open(t.Context(), place); err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if len(said) != 1 {
		t.Fatalf("it says %d lines", len(said))
	}
	if line := <-said; !strings.Contains(line, "OpenCode's server") || !strings.Contains(line, "Ctrl-C") {
		t.Errorf("it says %q", line)
	}
	r, place = closed(t) // one that is ready in time, and says nothing afterwards either
	r.slow = time.Hour
	if err := r.Open(t.Context(), place); err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if r.late.Stop() {
		t.Error("it would still say so")
	}
}

// Nobody who has pressed Ctrl-C reads that they can.
func TestAStoppedStartSaysNothing(t *testing.T) {
	for _, stops := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			said := 0
			r := NewRuntime("", "", nil, nil, func(string) { said++ })
			r.saySlow(ctx)
			if stops {
				time.AfterFunc(time.Second, cancel)
			}
			time.Sleep(6 * time.Second)
			synctest.Wait()
			if (said == 0) != stops || said > 1 {
				t.Errorf("stopped %v: it says %d lines", stops, said)
			}
		})
	}
}

func TestAnEndingServerIsNoStranger(t *testing.T) {
	stranger, ended := errors.New("held by another process"), errors.New("has ended")
	for _, ends := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			done := make(chan struct{})
			if ends {
				time.AfterFunc(100*time.Millisecond, func() { close(done) })
			}
			err := orEnded(func() error {
				select {
				case <-done:
					return ended
				default:
					return stranger
				}
			}, done)()
			if want := map[bool]error{true: ended, false: stranger}[ends]; err != want {
				t.Errorf("ends %v: %v", ends, err)
			}
		})
	}
}

func TestDeliver(t *testing.T) {
	const text = "From #peer: the secret text"
	var mu sync.Mutex // the server keeps nobody waiting that it gives no answer
	status, answer := 0, ""
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r.URL.Path+" "+string(body))
		if status == 0 {
			panic(http.ErrAbortHandler) // no answer
		}
		w.WriteHeader(status)
		io.WriteString(w, answer)
	}))
	defer server.Close()
	ours := error(nil)
	r := &Runtime{client: New(server.URL, password, func() error { return ours })}
	session := "ses_1"
	deliver := func() error {
		return r.Deliver(t.Context(), session, launcher.Message{ID: "a1", From: "#peer", Text: text})
	}
	for _, c := range []struct {
		status       int
		answer, want string // "" for a yes, "later", or a refusal
	}{
		{200, `{"data":{"id":"msg_a1"}}`, ""},
		{409, `{"_tag":"ConflictError","message":"m","resource":"msg_a1"}`, ""},
		{409, `{"_tag":"ConflictError","message":"m","resource":"ses_1"}`, "OpenCode answered 409 to POST /api/session/ses_1/prompt"},
		{409, text, "OpenCode answered 409 to POST /api/session/ses_1/prompt"},
		{404, text, "OpenCode answered 404 to POST /api/session/ses_1/prompt"},
		{400, `{"resource":"msg_a1"}`, "OpenCode answered 400 to POST /api/session/ses_1/prompt"},
		{0, "", "later"},
	} {
		mu.Lock()
		status, answer = c.status, c.answer
		mu.Unlock()
		err := deliver()
		said := ""
		if errors.Is(err, launcher.ErrNotNow) {
			said = "later"
		} else if err != nil {
			said = err.Error()
		}
		if said != c.want || err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%d %s: %v", c.status, c.answer, err)
		}
	}
	mu.Lock()
	status, answer, session = 409, `{"_tag":"ConflictError","message":"m","resource":"msg_a1"}`, "ses_2"
	mu.Unlock()
	if err := deliver(); err != nil {
		t.Errorf("the conversation before a reset has it: %v", err)
	}
	mu.Lock()
	defer mu.Unlock() // no request comes any more
	want := `/api/session/ses_1/prompt {"delivery":"queue","id":"msg_a1","metadata":{"message_id":"a1","source":"agent-bus"},"text":"` + text + `"}`
	if len(got) != 8 || got[7] != strings.Replace(want, "ses_1", "ses_2", 1) || slices.ContainsFunc(got[:7], func(one string) bool { return one != want }) {
		t.Errorf("sent %q", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Deliver(ctx, "ses_1", launcher.Message{ID: "a1"}); !errors.Is(err, launcher.ErrNotNow) {
		t.Errorf("cut off by a reset: %v", err)
	}
	ours = errors.New("not ours")
	r.client.http.CloseIdleConnections()
	if err := deliver(); !errors.Is(err, launcher.ErrNotNow) || len(got) != 8 {
		t.Errorf("a server that is not ours: %v, asked %d times", err, len(got))
	}
	if r.Tools() != launcher.ToolsServe {
		t.Error("the server's bus tools are asked to end")
	}
}
