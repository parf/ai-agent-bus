package launcher

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/busclient"
)

func closed(c <-chan struct{}, wait time.Duration) bool {
	select {
	case <-c:
		return true
	case <-time.After(wait):
		return false
	}
}

// A reset needs both steps, in time and from the session itself, and ends the
// Claude that it was asked for and no other.
func TestAResetsTwoSteps(t *testing.T) {
	defer func(arm, grace time.Duration) { resetArmWait, resetGrace = arm, grace }(resetArmWait, resetGrace)
	resetGrace = 20 * time.Millisecond
	const quiet = 100 * time.Millisecond
	h := newOffice(t).hold("old", nil)
	proof := h.env["AGENT_BUS_RESET_PROOF"]
	refused := func(what string, err error, want string) {
		t.Helper()
		if said(err) != want {
			t.Errorf("%s: %q, want %q", what, said(err), want)
		}
	}
	arm := func() string {
		t.Helper()
		id, err := h.Arm(mine, proof, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	_, err := h.Arm(mine, proof, "", 0)
	refused("without Claude", err, "the session is between runs; nothing is running to reset")
	run := h.running()
	for _, by := range [][2]string{{"#claude/other@h", proof}, {mine, "wrong"}, {mine, ""}, {mine, proof[1:]}, {"", ""}} {
		_, err := h.Arm(by[0], by[1], "", 0)
		refused("another's", err, "only the session itself may reset it")
	}
	id := arm()
	_, err = h.Arm(mine, proof, "", 0)
	refused("a second one", err, "a reset is already under way")
	_, err = h.HandOver(mine)
	refused("a take-over", err, "a reset of the session that holds it is under way; try again")
	refused("another id", h.Commit("x"), "no such reset is armed")
	if closed(run, quiet) || h.stopped() != nil {
		t.Error("one step alone has reset it")
	}
	refused("the ended Claude's", h.Commit(id), "no such reset is armed")

	resetArmWait = time.Millisecond
	run = h.running()
	id = arm()
	time.Sleep(5 * time.Millisecond)
	refused("too late", h.Commit(id), "the reset expired before its reply was written; nothing was reset")
	resetArmWait = time.Minute
	id = arm() // an expired one is not in the way
	refused("in time", h.Commit(id), "")
	refused("twice", h.Commit(id), "no such reset is armed")
	if h.stopped() == nil {
		t.Error("the committed reset is lost")
	}
	_, err = h.Arm(mine, proof, "", 0)
	refused("while it moves", err, "a reset is already under way")
	_, err = h.HandOver(mine)
	refused("a take-over while it moves", err, "a reset of the session that holds it is under way; try again")
	next := h.running()
	if !closed(run, time.Second) {
		t.Error("the first Claude is not told to end")
	}
	if closed(next, quiet) || h.stopped() != nil {
		t.Error("the next Claude is reset too")
	}

	h.running()
	h.NoReset = errors.New("why")
	_, err = h.Arm(mine, proof, "", 0)
	refused("a start that cannot be repeated", err, "why; nothing was reset")
	h.NoReset = nil
	delete(h.env, "AGENT_BUS_RESET_PROOF")
	_, err = h.Arm(mine, "", "", 0)
	refused("without a proof", err, "only the session itself may reset it")
	h.env["AGENT_BUS_RESET_PROOF"] = proof
	h.env["AGENT_BUS_LOST"] = "1"
	_, err = h.Arm(mine, proof, "", 0)
	refused("after a take-over", err, mine+" was taken over by another session (--take-over); this one no longer receives under that name; nothing was reset")
	delete(h.env, "AGENT_BUS_LOST")
	id = arm()
	h.End()
	refused("at the end", h.Commit(id), "the launcher is stopping; nothing was reset")
}

// Without the bus nothing is reset and the program runs on; with it again, all is as
// before.
func TestNoResetWithoutTheBus(t *testing.T) {
	defer func(wait, grace time.Duration) { resetBusWait, resetGrace = wait, grace }(resetBusWait, resetGrace)
	resetBusWait, resetGrace = 200*time.Millisecond, time.Millisecond
	for how, why := range map[string]string{stallHow: "no answer within 200ms", beforeHow: "", refusedHow: "not today", "closed": ""} {
		o := newOffice(t)
		h := o.hold("old", nil)
		proof, run := h.env["AGENT_BUS_RESET_PROOF"], h.running()
		if how == "closed" {
			o.Listener.Close()
			o.CloseClientConnections()
		} else {
			o.fail("/lookup", 0, how)
		}
		from := time.Now()
		status, text := h.post("/reset", "Bearer "+h.control.key, `{"name":"`+mine+`","proof":"`+proof+`"}`)
		if status != 409 || !strings.HasPrefix(text, "the bus cannot be used now (") || !strings.Contains(text, why) || !strings.Contains(text, "nothing was reset") || strings.Contains(text, "\n") {
			t.Errorf("%s: %d %s", how, status, text)
		}
		if took := time.Since(from); took > 2*time.Second {
			t.Error(how, "took", took)
		}
		if h.busy() || closed(run, 20*time.Millisecond) || h.Session != "old" {
			t.Error(how, "has changed the session")
		}
		if how == "closed" {
			continue
		}
		o.fail("", 0, "")
		id, err := h.Arm(mine, proof, "", 0)
		if err != nil {
			t.Fatal(how, "and the bus is back:", err)
		}
		if err := h.Commit(id); err != nil || !closed(run, time.Second) {
			t.Error(how, "and the bus is back:", err)
		}
	}
	// What changed meanwhile counts, and nobody else waits for the bus.
	o := newOffice(t)
	h := o.hold("old", nil)
	proof := h.env["AGENT_BUS_RESET_PROOF"]
	h.running()
	resetBusWait = 10 * time.Second
	o.fail("/lookup", 0, heldHow)
	done := make(chan error)
	go func() { _, err := h.Arm(mine, proof, "", 0); done <- err }()
	<-o.stall
	h.End()
	o.fail("", 0, "") // lets it go on
	if err := <-done; said(err) != "the launcher is stopping" {
		t.Error("the session ended meanwhile:", err)
	}
}

// The lock, the file and the binding name one conversation, before and after.
func TestAResetMovesTheConversation(t *testing.T) {
	o := newOffice(t)
	h := o.hold("old", nil)
	lock := func(id string) string { return "claude:" + id }
	if ok, err := h.Locks.Lock(lock("old")); !ok || err != nil {
		t.Fatal(ok, err)
	}
	proof := h.env["AGENT_BUS_RESET_PROOF"]
	last, start := int32(0), h.New
	h.New = func(ctx context.Context, old string) (Session, error) {
		last = h.fresh.Load() // and now the old conversation reports for the last time
		return start(ctx, old)
	}
	if _, err := h.move(context.Background()); err != nil {
		t.Fatal(err)
	}
	if last == 0 || h.fresh.Load() == last {
		t.Error("the marker is not cleared both before and after:", last, h.fresh.Load())
	}
	id := h.Session
	saved, err := h.Bindings.Saved(id)
	if err != nil || saved == nil || *saved != (Binding{mine, h.named.Base}) {
		t.Error("bound to", saved, err)
	}
	env := fileEnv(t, h.File())
	if !sessionID.MatchString(id) || env["AGENT_BUS_SESSION_ID"] != id || env["AGENT_BUS_RESET_PROOF"] != proof || env["AGENT_BUS_NAME"] != mine {
		t.Error("the file names", env["AGENT_BUS_SESSION_ID"], "and not", id)
	}
	if h.Locks.Holds(lock("old")) || !h.Locks.Holds(lock(id)) {
		t.Error("the locks are of another conversation")
	}
	h.Dir += "/gone"
	if _, err := h.move(context.Background()); err == nil || h.Session != id || h.env["AGENT_BUS_SESSION_ID"] != id || !h.Locks.Holds(lock(id)) {
		t.Error("a move that failed:", err)
	}
	if h.fresh.Load() == last {
		t.Error("a move that failed leaves the marker")
	}
	h.Dir = h.Dir[:len(h.Dir)-len("/gone")]
}

// Rebind changes the lock, the file and the binding, or nothing.
func TestAnotherConversationWhileItRuns(t *testing.T) {
	o := newOffice(t)
	h := o.hold("old", nil)
	lock := func(id string) string { return "claude:" + id }
	if ok, err := h.Locks.Lock(lock("old")); !ok || err != nil {
		t.Fatal(ok, err)
	}
	is := func(id string) {
		t.Helper()
		if h.Session != id || fileEnv(t, h.File())["AGENT_BUS_SESSION_ID"] != id || !h.Locks.Holds(lock(id)) {
			t.Error("it is of", h.Session, "and not all of", id)
		}
	}
	refused := func(want string) {
		t.Helper()
		before := h.Session
		if err := h.Rebind(morning); said(err) != want {
			t.Errorf("%q, want %q", said(err), want)
		}
		is(before)
	}
	h.running()
	if err := h.Rebind("old"); err != nil || h.fresh.Load() != 0 {
		t.Error("the same one:", err, h.fresh.Load())
	}
	if err := h.Rebind(night); err != nil {
		t.Fatal(err)
	}
	is(night)
	if n := h.fresh.Load(); n != 1 {
		t.Error("the marker is cleared", n, "times")
	}
	if h.Locks.Holds(lock("old")) || o.bound(night) != mine {
		t.Error("the old one is still locked, or the new one is bound to", o.bound(night))
	}

	other, err := OpenLocks(h.Bindings)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := other.Lock(lock(morning)); !ok || err != nil {
		t.Fatal(ok, err)
	}
	refused("another launcher has that session")
	if o.bound(morning) != "" {
		t.Error("another launcher's session is bound to", o.bound(morning))
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	h.committed = &armedReset{}
	refused("a reset of this session is under way")
	if n := h.fresh.Load(); n != 1 {
		t.Error("a refused one clears the marker")
	}
	h.committed = nil
	h.env["AGENT_BUS_LOST"] = "1"
	if err := h.Rebind(morning); err != nil || o.bound(morning) != "" {
		t.Error("a session that lost its name:", err, o.bound(morning))
	}
	delete(h.env, "AGENT_BUS_LOST")
	h.End()
	if err := h.Rebind(night); said(err) != "the launcher is stopping" {
		t.Error(err)
	}
}

// Every runtime's options, told from the prompt.
func TestThePromptOfAnyRuntime(t *testing.T) {
	a := Arity{Prompt: []string{"--prompt", "-p"}, One: []string{"--model"}, Greedy: []string{"-i"}, None: []string{"--mini"}}
	for _, c := range []struct {
		args, want []string
		error      string
	}{
		{[]string{"--prompt", "one", "--model", "m", "two", "--prompt=three", "-p=four", "--mini", "five"}, []string{"--model", "m", "--mini"}, ""},
		{[]string{"-p"}, []string{}, ""},
		{[]string{"-i", "a.png", "--mini"}, []string{"-i", "a.png", "--mini"}, ""},
		{[]string{"-i", "a.png", "what is it"}, []string{"-i", "a.png", "what is it"}, "cannot tell whether the argument after -i is its value or the startup prompt; start the session with -i=<value>"},
		{[]string{"--new", "x"}, []string{"--new", "x"}, "cannot tell whether the argument after --new is its value or the startup prompt; start the session with --new=<value>"},
		{[]string{"zero", "--new", "x", "y", "--prompt", "one", "--model", "m", "two", "--other", "z", "--", "three"}, []string{"--new", "x", "y", "--model", "m", "--other", "z"}, "cannot tell whether the argument after --new is its value or the startup prompt; start the session with --new=<value>"},
	} {
		if got, err := a.WithoutPrompt(c.args); !slices.Equal(got, c.want) || said(err) != c.error {
			t.Errorf("%q: %q, %v", c.args, got, err)
		}
	}
}

// No reset, and after a crash the arguments as they are.
func TestAnUnclearCommandLine(t *testing.T) {
	c, err := NewClaude(&Claim{Cwd: "/w", Runtime: "claude"}, []string{"claude"}, []string{"--unknown", "value-or-prompt"}, nil, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if cmd, err := c.Command(Session{ID: morning}, nil, false); err == nil || strings.Contains(err.Error(), "value-or-prompt") {
		t.Errorf("got %v, %v", cmd, err)
	}
	cmd, err := c.Command(Session{ID: morning}, []string{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(cmd.Args, " "); !strings.Contains(all, "--session-id "+morning) || !strings.Contains(all, "--unknown value-or-prompt") {
		t.Errorf("after a crash: %q", cmd.Args)
	}
}

// When another launcher has the new conversation, the session stays with its old one.
func TestAResetToATakenConversation(t *testing.T) {
	o := newOffice(t)
	h := o.hold("old", nil)
	other, err := OpenLocks(h.Bindings)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if ok, err := other.Lock("claude:taken"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	h.New = func(context.Context, string) (Session, error) { return Session{ID: "taken"}, nil }
	if _, err := h.move(t.Context()); said(err) != "the new session id is already in use" {
		t.Error(err)
	}
	if h.conversation() != "old" || o.bound("old") != mine || o.bound("taken") != "" {
		t.Error("the session has", h.conversation(), "and is bound to", o.bound("old"), o.bound("taken"))
	}
}

// Only a runtime whose tools serve on is not waited for: they read the name all the time.
func TestAResetWaitsForTheOldTools(t *testing.T) {
	was := oldFaceWait
	defer func() { oldFaceWait = was }()
	oldFaceWait = 300 * time.Millisecond
	for _, tools := range []Tools{ToolsEnd, ToolsServe} {
		o := newOffice(t)
		h := o.hold("old", nil)
		h.Tools = tools
		reading, stop := context.WithCancel(t.Context())
		go h.named.Bus.Consume(reading, busclient.Read{Wait: time.Minute})
		for r := o.records()[mine]; r.Readers == nil || *r.Readers == 0; r = o.records()[mine] {
			time.Sleep(5 * time.Millisecond)
		}
		if _, err := h.move(t.Context()); err != nil {
			t.Error(tools, err)
		}
		if tools == ToolsEnd { // the record must not name an account under the old reader
			session := h.Session
			h.to = 2
			if _, err := h.move(t.Context()); said(err) != "the previous session still reads "+mine+"; the account was not changed" || h.Session != session {
				t.Errorf("onto another account: %v", err)
			}
			bus := h.Owner
			gone, err := busclient.New(busclient.Options{Addr: "http://127.0.0.1:1", Token: "x"})
			if err != nil {
				t.Fatal(err)
			}
			h.Owner = gone
			if _, err := h.move(t.Context()); !strings.HasPrefix(said(err), "the bus does not say whether the previous session still reads "+mine+"; the account was not changed: ") || h.Session != session {
				t.Errorf("onto another account without an answer: %v", err)
			}
			h.Owner, h.to = bus, 0
		}
		stop()
		if waited := strings.Contains(strings.Join(h.lines(), " "), "the previous session still reads "+mine); waited != (tools != ToolsServe) {
			t.Errorf("tools %d: waited %v", tools, waited)
		}
	}
}

// After a reset the runtime may never tell the new conversation's own id, as when
// it ends first. The next start then finds the old one under its name.
func TestAResetWhoseConversationIsNeverKnown(t *testing.T) {
	o := newOffice(t)
	h := o.hold("old", nil)
	if _, err := h.move(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.End()
	if o.bound("old") != mine {
		t.Fatal("the old conversation is bound to", o.bound("old"))
	}
	// The runtime knows nothing of the made-up id.
	got, err := (Start{name: mine}).Candidates([]Session{{ID: "a stranger"}, {ID: "old"}}, h.Bindings)
	if err != nil || len(got) != 1 || got[0].ID != "old" {
		t.Error("the next start takes", got, err)
	}
}

// The runtime's environment names the session as its file does, but for the launcher's
// own secrets. The session's token is there where a shell sees it.
func TestWhatTheEnvironmentSays(t *testing.T) {
	for runtime, token := range map[string]bool{"claude": true, "agy": true, "codex": false, "opencode": false} {
		h, _ := newOffice(t).renamable()
		h.Bindings.runtime = runtime
		secrets := []string{"AGENT_BUS_CONTROL_TOKEN", "AGENT_BUS_RESET_PROOF"}
		if !token {
			secrets = append(secrets, "AGENT_BUS_TOKEN")
		}
		for _, after := range []string{"the start", "a reset", "a rename"} {
			var err error
			switch after {
			case "a reset":
				_, err = h.move(context.Background())
			case "a rename":
				h.running()
				_, err = h.Rename("another")
			}
			if err != nil {
				t.Fatal(runtime, after, err)
			}
			want := fileEnv(t, h.File())
			if want["AGENT_BUS_TOKEN"] == "" {
				t.Error("the file has no token")
			}
			for _, secret := range secrets {
				if want[secret] == "" {
					t.Error("the file has no", secret)
				}
				delete(want, secret)
			}
			if token {
				want["AGENT_BUS_TOKEN_BUS"] = fmt.Sprintf("%x %s", sha256.Sum256([]byte(want["AGENT_BUS_TOKEN"])), want["AGENT_BUS_ADDR"])
			}
			h.env["AGENT_BUS_A_NEW_FIELD"], h.env[routeKey] = "x", "y"
			got := map[string]string{}
			for _, set := range h.settings() {
				name, value, _ := strings.Cut(set, "=")
				got[name] = value
			}
			delete(h.env, "AGENT_BUS_A_NEW_FIELD")
			delete(h.env, routeKey)
			if !maps.Equal(got, want) || got["AGENT_BUS_ADDR"] == "" || got["AGENT_BUS_SESSION_FILE"] != h.File() {
				t.Errorf("%s after %s: got %q", runtime, after, keys(got))
			}
		}
	}
}

// A program in Claude's shell speaks as the session, never as the person, and the
// token goes nowhere else.
func TestTheTokenInClaudesShell(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	s := o.open("go", `env > "$HOME/env"; `+ready("ready", "exec sleep 50"), "", "TERM=xterm", "AGENT_BUS_BIGFILE_DIR=/big")
	s.up("up")
	s.up("ready")
	read := func(file string) string { text, _ := os.ReadFile(filepath.Join(s.home, file)); return string(text) }
	env, token := read("env"), s.session()["AGENT_BUS_TOKEN"]
	if token == "" || token == o.token || !strings.Contains(env, "AGENT_BUS_TOKEN="+token+"\n") || strings.Contains(env, o.token) {
		t.Error("Claude does not have the session's token, or has the person's")
	}
	if !strings.Contains(env, "AGENT_BUS_BIGFILE_DIR=/big\n") {
		t.Error("the folder for big files is not passed on")
	}
	if you, err := o.client(token).Who(t.Context()); you != mine || err != nil {
		t.Errorf("the token is %q's, %v", you, err)
	}
	for what, text := range map[string]string{"Claude's arguments": read("args"), "screen": s.said(), "launcher's arguments": commandLine(s.cmd.Process.Pid)} {
		if text == "" || strings.Contains(text, token) {
			t.Error("the token is in the", what)
		}
	}
}

func TestAReasonIsOneShortLine(t *testing.T) {
	for reason, want := range map[string]string{"": "", " new \n\ttask\x1b[2J\u202e ": "new task [2J", "é" + string(make([]byte, 300)): "é"} {
		if got := oneLine(reason); got != want {
			t.Errorf("%q: %q", reason, got)
		}
	}
	long := []rune{}
	for range 300 {
		long = append(long, 'ü')
	}
	if n := len([]rune(oneLine(string(long)))); n != 200 {
		t.Error(n, "letters")
	}
}

// Two resets asked for in one turn, while the bus is slow: the second must not end the
// conversation that the first one has begun.
func TestAResetOvertakenByAnother(t *testing.T) {
	defer func(was time.Duration) { resetBusWait = was }(resetBusWait)
	resetBusWait = 10 * time.Second
	o := newOffice(t)
	h := o.hold("old", nil)
	proof := h.env["AGENT_BUS_RESET_PROOF"]
	h.running()
	o.fail("/lookup", 0, heldHow)
	late := make(chan error, 1)
	go func() { _, err := h.Arm(mine, proof, "", 0); late <- err }()
	for end := time.Now().Add(5 * time.Second); o.failures() == 0 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	h.stopped()
	next := h.running()
	o.fail("", 0, "") // lets it go on
	if err := <-late; err == nil || !strings.Contains(err.Error(), "started anew") {
		t.Error(err)
	}
	if h.busy() || closed(next, 20*time.Millisecond) {
		t.Error("the new conversation is to be reset")
	}
}
