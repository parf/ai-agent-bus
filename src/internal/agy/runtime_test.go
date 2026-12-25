package agy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

func TestOnlyConversationsOfTheSessionsOwnNameAreOffered(t *testing.T) {
	program, _ := fakeAgy(t, "cat <<'X'\n"+theirs+" a b 2026-12-24 10:00 x Theirs\n"+mine+" a b 2026-12-23 10:00 x Mine\nX")
	broken := errors.New("unreadable")
	r := &Runtime{Program: program, Start: start(t), Own: func(id string) (bool, error) { return id == mine, nil }, Warn: func(line string) { t.Error(line) }}
	// A title would rename the session.
	if got, err := r.Sessions(t.Context()); err != nil || !slices.Equal(got, []launcher.Session{{ID: mine}}) {
		t.Errorf("offers %+v, %v", got, err)
	}
	r.Own = func(string) (bool, error) { return false, broken }
	if _, err := r.Sessions(t.Context()); !errors.Is(err, broken) {
		t.Errorf("an unreadable binding: %v", err)
	}
	ended, end := context.WithCancel(t.Context())
	end()
	if _, err := r.Sessions(ended); !errors.Is(err, context.Canceled) {
		t.Errorf("a start that ends: %v", err)
	}
	r.Program = "/nonexistent/agy" // neither of these asks agy
	r.Start = start(t, "--conversation", theirs)
	if got, err := r.Sessions(t.Context()); err != nil || !slices.Equal(got, []launcher.Session{{ID: theirs}}) {
		t.Errorf("asked for by its ID: %+v, %v", got, err)
	}
	for _, begins := range []*Start{start(t, "--continue"), {Fresh: true}} {
		r.Start = begins
		if got, err := r.Sessions(t.Context()); err != nil || got != nil {
			t.Errorf("%+v: %+v, %v", begins, got, err)
		}
	}
}

func TestAgyIsNotToldTheMadeUpID(t *testing.T) {
	r := &Runtime{Program: "/bin/agy", Start: start(t), Env: []string{"A=1"}, Warn: func(string) {}, Binds: "bind it", Prompt: []string{"--", "a question"}}
	made, err := r.New(t.Context(), "")
	if err != nil || made.ID == "" {
		t.Fatalf("a new one: %+v, %v", made, err)
	}
	if again, _ := r.New(t.Context(), ""); again.ID == made.ID {
		t.Error("two new ones have the same ID")
	} else {
		made = again
	}
	for id, want := range map[string]bool{made.ID: false, mine: true} {
		cmd, err := r.Command(launcher.Session{ID: id}, []string{"B=2"}, true)
		if err != nil {
			t.Fatal(err)
		}
		args := strings.Join(cmd.Args, " ")
		if strings.Contains(args, made.ID) || strings.Contains(args, "--conversation "+mine) != want || !strings.HasSuffix(args, " -- a question") || !strings.Contains(args, "`bind it`") {
			t.Errorf("%s: %q", id, args)
		}
		if !slices.Equal(cmd.Env, []string{"A=1", "B=2", "AGENT_BUS_FACE=light-agy"}) {
			t.Errorf("environment %q", cmd.Env)
		}
	}
	if _, err := r.New(t.Context(), made.ID); !errors.Is(err, errReset) || !errors.Is(r.NoReset(), errReset) {
		t.Errorf("a reset: %v, %v", err, r.NoReset())
	}
	// After a crash: the same conversation, or a new one when the first turn told of none.
	for id, want := range map[string]bool{made.ID: false, mine: true} {
		cmd, err := r.Command(launcher.Session{ID: id}, []string{"B=2"}, false)
		if err != nil {
			t.Fatal(err)
		}
		if args := strings.Join(cmd.Args, " "); strings.Contains(args, made.ID) || strings.Contains(args, "--conversation "+mine) != want || strings.Contains(args, "a question") || !strings.Contains(args, "`bind it`") {
			t.Errorf("again %s: %q", id, args)
		}
	}
	r.isBound()
	r.inbox.Bind(Bound{Conversation: mine})
	if _, err := r.Command(made, nil, false); err != nil || r.inbox.conversation() != mine || r.unbound.Stop() {
		t.Errorf("the question whether it can start again changes something: %v", err)
	}
	if _, err := r.Command(made, []string{}, false); err != nil || r.inbox.conversation() != "" {
		t.Errorf("messages still go to the agy that has crashed: %v", err)
	}
	r.Close()
}

func TestNoMessageBeforeAgyIsBound(t *testing.T) {
	program, dir := fakeAgy(t, "touch asked")
	r := &Runtime{Program: program, Home: t.TempDir(), Start: start(t), Warn: func(string) {}}
	if err := r.Open(t.Context(), launcher.Place{}); err == nil {
		t.Error("opens without a place for the session's file")
	}
	if err := r.Open(t.Context(), launcher.Place{Settings: []string{"AGENT_BUS_SESSION_FILE=" + dir + "/bus-env.json"}}); err != nil {
		t.Fatal(err)
	}
	if err := r.Deliver(t.Context(), mine, launcher.Message{ID: "m", Text: "x"}); !errors.Is(err, launcher.ErrNotNow) || r.inbox.Dir != dir {
		t.Errorf("%v, private place %q", err, r.inbox.Dir)
	}
	if _, err := os.Stat(dir + "/asked"); err == nil {
		t.Error("agy was asked")
	}
}

func TestABindThatIsRefusedChangesNothing(t *testing.T) {
	var asked []string
	refused := errors.New("another launcher has that session")
	r := &Runtime{rebind: func(id string) error {
		if asked = append(asked, id); id == theirs {
			return refused
		}
		return nil
	}}
	body := func(id, address string) []byte { return bindBody(id, address, "a-key") }
	if said, err := r.Bind(body(mine, "127.0.0.1:45779")); err != nil || !strings.Contains(said, mine) || strings.Contains(said, "a-key") {
		t.Errorf("%q, %v", said, err)
	}
	before := r.inbox.bound
	if _, err := r.Bind(body(theirs, "127.0.0.1:45780")); !errors.Is(err, refused) {
		t.Errorf("held by another: %v", err)
	}
	if _, err := r.Bind(body(theirs, "192.0.2.1:45779")); err == nil || strings.Contains(err.Error(), "a-key") {
		t.Errorf("an address elsewhere: %v", err)
	}
	if before.Conversation != mine || r.inbox.bound != before || !slices.Equal(asked, []string{mine, theirs}) {
		t.Errorf("bound to %v after %v, asked for %q", r.inbox.bound, before, asked)
	}
}

func TestAMessageGoesOnlyIntoTheConversationThatIsMeant(t *testing.T) {
	state := "RUN_STATE_IDLE"
	in, b, dir := session(t, &state, record)
	r := &Runtime{Warn: func(line string) { t.Error(line) }, rebind: func(string) error { return nil }}
	r.inbox.Program, r.inbox.Env, r.inbox.Dir, r.inbox.Warn = in.Program, in.Env, dir, r.Warn
	m := launcher.Message{ID: "id-1", From: "#peer@h", Text: "the text"}
	if err := r.Deliver(t.Context(), "new-1", m); !errors.Is(err, launcher.ErrNotNow) {
		t.Errorf("before the bind: %v", err)
	}
	if _, err := r.Bind(bindBody(b.Conversation, b.server, b.key)); err != nil {
		t.Fatal(err)
	}
	err := r.Deliver(t.Context(), theirs, m) // the launcher means another one
	if _, sent := os.Stat(dir + "/sent"); !errors.Is(err, launcher.ErrNotNow) || sent == nil {
		t.Errorf("into another conversation: %v, sent: %v", err, sent == nil)
	}
	err = r.Deliver(t.Context(), mine, m)
	if text, _ := os.ReadFile(dir + "/sent"); err != nil || !strings.Contains(string(text), "--title=Message from #peer@h\n--\n"+mine+"\nthe text\n") {
		t.Errorf("%v, agy was given %q", err, text)
	}
}

func TestASessionThatDoesNotBindSaysSoOnce(t *testing.T) {
	for _, binds := range []bool{false, true} {
		said := make(chan string, 9)
		r := &Runtime{Program: "/bin/agy", Start: start(t), Binds: "b", bindWait: 100 * time.Millisecond, Warn: func(line string) { said <- line }, rebind: func(string) error { return nil }}
		if _, err := r.Command(launcher.Session{ID: mine}, []string{}, true); err != nil {
			t.Fatal(err)
		}
		if binds {
			if _, err := r.Bind(bindBody(mine, "127.0.0.1:45779", "k")); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(300 * time.Millisecond)
		if got := len(said); got != map[bool]int{false: 1, true: 0}[binds] {
			t.Errorf("bound %v: said %d times", binds, got)
		}
		r.Close()
	}
}

// A conversation that this start has made has no title until its first turn is over, and
// then none of its own. One that is opened again keeps what it has.
func TestWhichConversationIsCalledLikeTheSession(t *testing.T) {
	was := titleWait
	defer func() { titleWait = was }()
	const own, idle, runs = "agy's own", "RUN_STATE_IDLE", "RUN_STATE_RUNNING"
	var mu sync.Mutex
	title, state, status := "", "", http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var in struct {
			ConversationID string
			Annotations    struct{ Title string }
		}
		json.NewDecoder(req.Body).Decode(&in)
		if req.Header.Get("X-Antigravity-Csrf-Token") != "lk" || in.ConversationID == "" || status != http.StatusOK {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if strings.HasSuffix(req.URL.Path, "/UpdateConversation") {
			title = in.Annotations.Title
		}
		json.NewEncoder(w).Encode(map[string]any{"state": map[string]string{"runState": state}, "annotations": map[string]string{"title": title}})
	}))
	defer server.Close()
	begin := func(id string, args ...string) *Runtime {
		t.Helper()
		title, state, status, titleWait = own, idle, http.StatusOK, time.Hour
		r := &Runtime{Program: "/bin/agy", Start: start(t, args...), Warn: func(string) {}, rebind: func(string) error { return nil }}
		made, _ := r.New(t.Context(), "")
		if id == "" {
			id = made.ID
		}
		if _, err := r.Command(launcher.Session{ID: id}, []string{}, true); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { r.Close() })
		return r
	}
	bind := func(r *Runtime, id string) {
		t.Helper()
		if _, err := r.Bind(bindBody(id, strings.TrimPrefix(server.URL, "http://"), "lk")); err != nil {
			t.Fatal(err)
		}
	}
	is := func(what string, r *Runtime, id, want string, why error) {
		t.Helper()
		if got, err := r.Title(t.Context(), id); got != want || !errors.Is(err, why) || why == nil && err != nil {
			t.Errorf("%s: %q, %v", what, got, err)
		}
	}

	r := begin("")
	is("before the bind", r, mine, "", launcher.ErrNotNow)
	if err := r.SetTitle(t.Context(), mine, "x"); !errors.Is(err, launcher.ErrNotNow) {
		t.Error("a title before the bind:", err)
	}
	bind(r, mine)
	state = runs
	is("in the first turn", r, mine, "", launcher.ErrNotNow)
	state, title = idle, ""
	is("agy has made none yet", r, mine, "", launcher.ErrNotNow)
	titleWait = 0
	is("agy makes none", r, mine, "", nil)
	titleWait, title = time.Hour, own
	is("agy has made one", r, mine, "", nil)
	if err := r.SetTitle(t.Context(), mine, "#agy/x"); err != nil || title != "#agy/x" {
		t.Error("the session's name:", title, err)
	}
	title = "the person's"
	is("a later one", r, mine, "the person's", launcher.ErrMadeUp)
	bind(r, theirs)
	is("an older one that is opened in agy", r, theirs, "the person's", launcher.ErrMadeUp)

	r = begin("")
	bind(r, mine)
	status = http.StatusForbidden
	is("no answer", r, mine, "", launcher.ErrNotNow)
	titleWait = 0
	if _, err := r.Title(t.Context(), mine); err == nil || errors.Is(err, launcher.ErrNotNow) {
		t.Error("no answer for a while:", err)
	}
	status = http.StatusOK
	is("its answer after that", r, mine, own, launcher.ErrMadeUp)

	for what, r := range map[string]*Runtime{"resumed": begin(mine), "--continue": begin("", "-c")} {
		bind(r, mine)
		is(what, r, mine, own, nil)
		is(what+", later", r, mine, own, launcher.ErrMadeUp)
	}
}

func TestTwoBindsAtOnceEndInOneConversation(t *testing.T) {
	var now string // the launcher's
	inside := make(chan bool, 2)
	r := &Runtime{rebind: func(id string) error {
		now = id
		inside <- true
		time.Sleep(100 * time.Millisecond)
		return nil
	}}
	var both sync.WaitGroup
	both.Go(func() { r.Bind(bindBody(mine, "127.0.0.1:45779", "k")) })
	<-inside
	both.Go(func() { r.Bind(bindBody(theirs, "127.0.0.1:45780", "k")) })
	both.Wait()
	if now != theirs || r.inbox.conversation() != now {
		t.Errorf("the launcher has %s, messages go to %s", now, r.inbox.conversation())
	}
}

func TestAFirstBindThatIsRefusedLeavesNoConversation(t *testing.T) {
	refused := errors.New("another launcher has that session")
	r := &Runtime{rebind: func(string) error { return refused }}
	if _, err := r.Bind(bindBody(mine, "127.0.0.1:45779", "k")); !errors.Is(err, refused) || r.inbox.conversation() != "" {
		t.Errorf("%v, and messages go to %q", err, r.inbox.conversation())
	}
}

func TestAProxyDoesNotGetTheMessages(t *testing.T) {
	state := "RUN_STATE_IDLE"
	in, b, dir := session(t, &state, `echo "$NO_PROXY $no_proxy ${AGENT_BUS_SESSION_FILE-no file}" > sent`)
	r := &Runtime{Program: in.Program, Home: t.TempDir(), Start: start(t), Env: append(in.Env, "NO_PROXY=corp"), Warn: func(string) {}}
	place := launcher.Place{Rebind: func(string) error { return nil },
		Settings: []string{"AGENT_BUS_SESSION_FILE=" + dir + "/bus-env.json", "NO_PROXY=corp,127.0.0.1", "no_proxy=127.0.0.1"}}
	if err := r.Open(t.Context(), place); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Bind(bindBody(mine, b.server, b.key)); err != nil {
		t.Fatal(err)
	}
	if err := r.Deliver(t.Context(), mine, launcher.Message{ID: "m", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dir + "/sent"); string(got) != "corp,127.0.0.1 127.0.0.1 no file\n" {
		t.Errorf("agy's command has %q", got)
	}
}
