package launcher

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/busclient"
)

// holding is a Go launcher with a session that has its name, all but Claude.
type holding struct {
	*Held
	control     *Control
	tab         *Tab
	named       Named
	saying      sync.Mutex
	said        []string
	lost, fresh atomic.Int32
}

// hold starts it. at is called at each step of a hand-over with the step's name.
func hold(url, token, dir, session, name string, at func(step string)) (*holding, error) {
	dial := func(_, token string) (*busclient.Client, error) {
		return busclient.New(busclient.Options{Addr: url, Token: token})
	}
	b, err := OpenBindings(dir, "claude")
	l, err2 := OpenLocks(b)
	owner, err3 := dial("", token)
	runs := filepath.Join(dir, "runs")
	run, err4 := NewRun(runs, "claude")
	if err := errors.Join(err, err2, err3, err4); err != nil {
		return nil, err
	}
	h := &holding{tab: OpenTab("claude", "/home/work", "/home", false, func(string) string { return "" }, nil)}
	warn := func(line string) { h.saying.Lock(); defer h.saying.Unlock(); h.said = append(h.said, line) }
	c := &Claim{Owner: owner, Dial: dial, Locks: l, Bindings: b, Runs: runs, Warn: warn, Ready: func(context.Context) error { return nil },
		Runtime: "claude", Cwd: "/home/work", Addr: url, Explicit: name, Session: Session{ID: session}, Options: Options{TakeOver: true}}
	if h.named, err = c.Take(context.Background()); err != nil {
		return nil, c.Abandon(err)
	}
	h.Held = &Held{Owner: owner, Locks: l, Bindings: b, Session: session, Base: h.named.Base, Dir: run, Warn: warn, Lost: func() { h.lost.Add(1); at("told") }, Fresh: func() { h.fresh.Add(1) },
		New: (&Claude{}).New}
	if h.control, err = Serve(Answers{func(name string) (string, error) { at("asked"); return h.HandOver(name) }, h.Arm, h.Commit, h.Deliver, func(line string) { h.Warn(line) }, h.tab.Label, nil, nil, h.Rename, h.Fork}); err != nil {
		return nil, err
	}
	env := c.SessionEnv(h.named, nil, h.File(), "/face")
	h.control.Tell(env)
	return h, h.Hold(h.named.Name, env)
}

func (o *office) hold(session string, at func(string)) *holding {
	o.t.Helper()
	if at == nil {
		at = func(string) {}
	}
	h, err := hold(o.URL, o.token, o.dir, session, mine, at)
	if err != nil {
		o.t.Fatal(err)
	}
	o.t.Cleanup(func() { h.control.Close(); h.End(); h.named.Bus.Close(); h.Owner.Close(); h.Locks.Close() })
	return h
}

// holdPeer is one in a process of its own, which gets HOLD_SIGNAL at the step HOLD_AT.
func holdPeer(url string) {
	time.AfterFunc(time.Minute, func() { os.Exit(3) })
	number, _ := strconv.Atoi(os.Getenv("HOLD_SIGNAL"))
	at := func(step string) {
		if step == os.Getenv("HOLD_AT") {
			syscall.Kill(os.Getpid(), syscall.Signal(number))
			time.Sleep(20 * time.Millisecond) // until it is there
		}
	}
	pass = func(l *Locks, key, offer string) (int, error) {
		at("written")
		pid, err := l.Pass(key, offer)
		at("passed")
		return pid, err
	}
	h, err := hold(url, os.Getenv("HOLD_TOKEN"), os.Getenv("HOLD_DIR"), "old", mine, at)
	if err != nil {
		panic(err)
	}
	fmt.Println(h.Dir)
	io.Copy(io.Discard, os.Stdin)
	h.control.Close()
	h.End()
	h.Locks.Close()
	os.RemoveAll(h.Dir)
	os.Exit(0)
}

func (h *holding) post(path, key, body string) (int, string) {
	req, _ := http.NewRequest(http.MethodPost, h.control.addr+path, strings.NewReader(body))
	req.Header.Set("Authorization", key)
	resp, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	text, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(text)
}

func fileEnv(t *testing.T, file string) map[string]string {
	t.Helper()
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	if err := json.Unmarshal(text, &env); err != nil {
		t.Fatal(err)
	}
	return env
}

func TestOnlyTheKeyOpensTheControlAddress(t *testing.T) {
	o := newOffice(t)
	h := o.hold("s", nil)
	key := "Bearer " + h.control.key
	if len(h.control.key) < 26 || o.hold2(t).control.key == h.control.key {
		t.Error("the key is short, or another launcher's too")
	}
	for _, c := range []struct {
		path, key, body string
		status          int
		want            string
	}{
		{"/take-over", "", `{"name":"` + mine + `"}`, 401, "unauthorized"},
		{"/take-over", h.control.key, `{"name":"` + mine + `"}`, 401, "unauthorized"},
		{"/take-over", key + "x", `{"name":"` + mine + `"}`, 401, "unauthorized"},
		{"/state", key[:len(key)-1], `{}`, 401, "unauthorized"},
		{"/nothing", "", ``, 401, "unauthorized"},
		{"/nothing", key, ``, 404, "not found"},
		{"/bind", key, `{}`, 404, "not found"},
		{"/take-over", key, `{"name":""}`, 400, "name must be a non-empty string"},
		{"/take-over", key, `{"name":7}`, 400, "name must be a non-empty string"},
		{"/take-over", key, `secret words`, 409, "the request cannot be read"},
		{"/take-over", key, `{"name":"` + strings.Repeat("x", 4096) + `"}`, 409, "request body too large"},
		{"/take-over", key, `{"name":"` + mine + `"}`, 409, nobodyWaits()},
		{"/rename", key, `{"name":" "}`, 400, "name must be a non-empty string"},
		{"/rename", key, `{"name":7}`, 400, "name must be a non-empty string"},
		{"/rename", key, `{"name":"new"}`, 400, "the session has no name yet; try again"},
		{"/fork", key, `{"id":"../../../../../../../../../../../../x"}`, 400, "id must be a session id"},
		{"/fork", key, `{}`, 400, "id must be a session id"},
		{"/fork", key, `{"id":"` + night + `"}`, 400, "the session has no name yet; try again"},
		{"/label", key, `{}`, 200, `{"current":"work","recommended":"work"}`},
		{"/label", key, `{"label":"W1B\u001b]0;T-35\u0007"}`, 200, `{"current":"W1B]0;T-35","recommended":"work"}`},
		{"/label", key, `{"label":" \u001b "}`, 400, "the label needs printable text"},
		{"/label", key, `{"label":"a<b&c"}`, 200, `{"current":"a<b&c","recommended":"work"}`},
		{"/label", key, `{"label":7}`, 400, "label must be a string"},
		{"/label", key, `[]`, 400, "the request cannot be read"},
		{"/label", key, `{"label":null}`, 200, `{"current":"a<b&c","recommended":"work"}`},
		{"/reset", key, `[]`, 400, "reset payload must be an object"},
		{"/reset", key, `null`, 400, "reset payload must be an object"},
		{"/reset", key, `{`, 409, "the request cannot be read"},
		{"/reset", key, `{}`, 400, "reset needs the session's name and reset proof; nothing was reset"},
		{"/reset", key, `{"Name":"x","proof":"y"}`, 400, "reset needs the session's name and reset proof; nothing was reset"},
		{"/reset", key, `{"name":"x","proof":"y","account":7}`, 400, "account must be an integer from 1 to 5; nothing was reset"},
		{"/reset", key, `{"name":"x","proof":"y","home":"/x"}`, 400, "a reset takes only a reason and an account; nothing was reset"},
		{"/reset", key, `{"name":"x","proof":"y","reason":7}`, 400, "reason must be a string; nothing was reset"},
		{"/reset", key, `{"name":"x","proof":"y"}`, 409, "only the session itself may reset it"},
		{"/reset", key, `{"commit":7}`, 400, "commit must be the armed reset id alone"},
		{"/reset", key, `{"commit":"x","name":"y"}`, 400, "commit must be the armed reset id alone"},
		{"/reset", key, `{"commit":"x"}`, 409, "no such reset is armed"},
		{"/state", key, `{"hook_event_name":"Stop"}`, 204, ""},
		{"/state", key, strings.Repeat("no JSON", 1000), 204, ""},
	} {
		if status, said := h.post(c.path, c.key, c.body); status != c.status || said != c.want {
			t.Errorf("%s with %q: %d %q, want %d %q", c.path, c.body[:min(30, len(c.body))], status, said, c.status, c.want)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, h.control.addr+"/take-over", nil)
	req.Header.Set("Authorization", key)
	if resp, err := http.DefaultTransport.RoundTrip(req); err != nil || resp.StatusCode != 404 {
		t.Error("GET:", resp, err)
	}
	if !h.Locks.Holds(nameLock(mine)) || o.bound("s") != mine || h.lost.Load() != 0 || len(h.said) != 0 {
		t.Error("a request changed the session", h.said)
	}
}

func (o *office) hold2(t *testing.T) *holding {
	h, err := hold(o.URL, o.token, t.TempDir(), "s", "#claude/another", func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.control.Close(); h.Locks.Close() })
	return h
}

// No other address of this machine, 127.0.0.2 included, leads to the launcher.
// Another program may listen there at the same port, so an address counts only
// when it answers at three ports.
func TestTheControlAddressIsLocal(t *testing.T) {
	others := map[string]int{"127.0.0.2": 0, "::1": 0}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ip, _, err := net.ParseCIDR(a.String()); err == nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
			others[ip.String()] = 0
		}
	}
	for range 3 {
		c, err := Serve(Answers{})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close() // all at the end, so that each has a port of its own
		host, port, err := net.SplitHostPort(strings.TrimPrefix(c.addr, "http://"))
		if err != nil || host != "127.0.0.1" {
			t.Fatal(c.addr, err)
		}
		for other := range others {
			if conn, err := net.DialTimeout("tcp", net.JoinHostPort(other, port), time.Second); err == nil {
				conn.Close()
				others[other]++
			}
		}
	}
	for other, times := range others {
		if times == 3 {
			t.Error("reached at", other)
		}
	}
}

// What a conversation tells of itself reaches its runtime whole, and only with the key.
func TestOnlyTheSessionBinds(t *testing.T) {
	var got []string
	c, err := Serve(Answers{Bind: func(sent []byte) (string, error) {
		got = append(got, string(sent))
		if string(sent) == `"no"` {
			return "", errors.New("no such conversation")
		}
		return "bound", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	none, err := Serve(Answers{}) // of a runtime that has no use for it
	if err != nil {
		t.Fatal(err)
	}
	defer none.Close()
	const sent = `{"conversationId":"x", "csrfToken":"secret"}`
	for _, r := range []struct {
		to                *Control
		method, key, body string
		status            int
		says, given       string
	}{
		{c, "POST", c.key, sent, 200, "bound", sent},
		{c, "POST", c.key, `"no"`, 409, "no such conversation", `"no"`},
		{c, "POST", "wrong", sent, 401, "unauthorized", ""},
		{c, "POST", none.key, sent, 401, "unauthorized", ""},
		{c, "GET", c.key, sent, 404, "not found", ""},
		{c, "POST", c.key, `secret`, 400, "the request cannot be read", ""},
		{c, "POST", c.key, `"` + strings.Repeat("x", smallBody) + `"`, 400, "request body too large", ""},
		{none, "POST", none.key, sent, 404, "not found", ""},
	} {
		got = nil
		q, _ := http.NewRequest(r.method, r.to.addr+"/bind", strings.NewReader(r.body))
		q.Header.Set("Authorization", "Bearer "+r.key)
		a, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Error(err)
			continue
		}
		says, _ := io.ReadAll(a.Body)
		a.Body.Close()
		if a.StatusCode != r.status || string(says) != r.says || strings.Join(got, "|") != r.given {
			t.Errorf("%s %.40s: %d %q, given %q", r.method, r.body, a.StatusCode, says, got)
		}
	}
}

// The time that a wrong key takes says nothing of the right one. That cannot be
// measured here, so the code is asked.
func TestTheKeyIsComparedInConstantTime(t *testing.T) {
	code, err := os.ReadFile("control.go")
	if err != nil {
		t.Fatal(err)
	}
	_, handler, _ := strings.Cut(string(code), ") handler(")
	handler, _, _ = strings.Cut(handler, "\n		path := ")
	for part, times := range map[string]int{`Get("Authorization")`: 1, `given := []byte(r.Header.Get("Authorization"))`: 1, "given": 3,
		"subtle.ConstantTimeCompare(given, want)": 1, "subtle.ConstantTimeCompare(given, wantState)": 1} {
		if n := len(regexp.MustCompile(`\b`+regexp.QuoteMeta(part)).FindAllString(handler, -1)); n != times {
			t.Errorf("the keys are compared in another way: %q is there %d times", part, n)
		}
	}
}

func TestTheKeyIsInTheSessionsFileAlone(t *testing.T) {
	o := newOffice(t)
	h := o.hold("s", nil)
	if env := fileEnv(t, h.File()); env["AGENT_BUS_CONTROL_ADDR"] != h.control.addr || env["AGENT_BUS_CONTROL_TOKEN"] != h.control.key {
		t.Error("the file does not say how the launcher is reached:", keys(env))
	}
	for path, want := range map[string]os.FileMode{h.File(): 0o600, h.Dir: 0o700, filepath.Dir(h.Dir): 0o700, filepath.Join(h.Dir, "launcher"): 0o600} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v, %v, want %v", path, info.Mode(), err, want)
		}
	}
	texts := fmt.Sprintf("%v %+v %#v %s %q", h.control, h.control, h.control, h.control, h.control) +
		fmt.Sprintf("%v %+v %#v %s %q", h.Held, h.Held, h.Held, h.Held, h.Held)
	if strings.Contains(texts, h.named.Token) || !strings.Contains(texts, h.Dir) {
		t.Error("the session prints its token, or nothing")
	}
	_, refused := h.post("/take-over", "Bearer "+h.control.key, `{"name":"`+mine+`"}`)
	_, unread := h.post("/take-over", "Bearer "+h.control.key, `{"name":"`+h.control.key)
	h.control.Close()
	_, closed := h.post("/take-over", "Bearer "+h.control.key, `{}`)
	for _, text := range []string{texts, refused, unread, closed, strings.Join(os.Args, " "), strings.Join(h.said, " ")} {
		if strings.Contains(text, h.control.key) {
			t.Error("the key is in a text")
		}
	}
}

// Bus tools of today's: each a process that marked itself.
func face(t *testing.T, dir, fork string) (asked func() bool) {
	t.Helper()
	needsBun(t)
	cmd := exec.CommandContext(t.Context(), "bun", "--no-install", "testdata/takeover.ts", "face", dir, fork)
	cmd.Stderr = os.Stderr
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(out)
	if !lines.Scan() || lines.Text() != "marked" {
		t.Fatal(lines.Text())
	}
	return func() bool {
		in.Close() // one that was not asked ends here
		said := lines.Scan() && lines.Text() == "let go"
		cmd.Wait()
		return said
	}
}

func TestARunningSessionGivesItsNameAway(t *testing.T) {
	handsOver(t)
	for _, taker := range []string{"go", "bun"} {
		t.Run(taker, func(t *testing.T) {
			o := newOffice(t)
			h := o.hold("old", nil)
			const fork = "fork-0a0a0a0a-0a0a-0a0a-0a0a-0a0a0a0a0a0a.json"
			if err := WriteSession(filepath.Join(h.Dir, fork), map[string]string{"AGENT_BUS_NAME": "#claude/mine.job"}); err != nil {
				t.Fatal(err)
			}
			own, forks := face(t, h.Dir, ""), face(t, h.Dir, fork)
			// The name is read until a little after the session was told.
			reading, stop := context.WithCancel(t.Context())
			defer stop()
			go h.named.Bus.Consume(reading, busclient.Read{Wait: time.Minute})
			for r := o.records()[mine]; r.Readers == nil || *r.Readers == 0; r = o.records()[mine] {
				time.Sleep(5 * time.Millisecond)
			}
			go func() {
				for h.lost.Load() == 0 {
					time.Sleep(time.Millisecond)
				}
				time.Sleep(300 * time.Millisecond)
				stop()
			}()
			if from := o.take(taker, h.Locks); from != "" {
				t.Fatal(from)
			}
			if r := o.records()[mine]; r.Readers != nil && *r.Readers != 0 {
				t.Error("the answer came while the old session still read")
			}
			if !own() || forks() {
				t.Error("the session's bus tools were not told, or its fork's were")
			}
			env := fileEnv(t, h.File())
			if env["AGENT_BUS_LOST"] != "1" || env["AGENT_BUS_TAKEOVER"] != "" || env["AGENT_BUS_NAME"] != mine || env["AGENT_BUS_CONTROL_ADDR"] == "" {
				t.Error("the session's file:", keys(env))
			}
			want := mine + " was taken over by another session (--take-over); this one no longer receives under that name"
			if h.lost.Load() != 1 || !reflect.DeepEqual(h.said, []string{want}) || h.Locks.Holds(nameLock(mine)) || o.bound("old") != "" {
				t.Errorf("told %d times, said %q, bound to %q", h.lost.Load(), h.said, o.bound("old"))
			}
			b, _ := OpenBindings(o.dir, "claude")
			next, _ := OpenLocks(b)
			defer next.Close()
			next.Lock(offerLock(mine))
			if _, err := h.HandOver(mine); err == nil || err.Error() != "the session asked does not hold it any more, or nobody waits for it" {
				t.Error("a name that is gone was given away again:", err)
			}
		})
	}
}

// The bus tools are told first: a line for a terminal that stands still could
// wait for ever, and they would go on under the name.
func TestTheBusToolsAreToldBeforeTheScreen(t *testing.T) {
	handsOver(t)
	o := newOffice(t)
	h := o.hold("old", nil)
	own := face(t, h.Dir, "")
	told := false
	warn := h.Warn
	h.Warn = func(line string) {
		time.Sleep(100 * time.Millisecond)
		told = own()
		warn(line)
	}
	if from := o.take("go", h.Locks); from != "" {
		t.Fatal(from)
	}
	if !told {
		t.Error("the screen came first")
	}
}

// take has a new launcher take mine over, and says "" or why it did not get it.
// Of its own lock nothing is left.
func (o *office) take(kind string, old *Locks) string {
	o.t.Helper()
	if kind == "go" {
		b := o.begin("new", mine, takesOver)
		n, err := b.Take(o.t.Context())
		if err != nil {
			return errors.Join(b.Abandon(err), b.Locks.Close()).Error()
		}
		n.Bus.Close()
		if !b.Locks.Holds(nameLock(mine)) {
			o.t.Error("started without the name's lock")
		}
		if err := b.Locks.Close(); err != nil {
			o.t.Error(err)
		}
		return ""
	}
	needsBun(o.t)
	cmd := exec.CommandContext(o.t.Context(), "bun", "--no-install", "testdata/takeover.ts", "take", o.dir, mine)
	cmd.Stderr = os.Stderr
	text, err := cmd.Output()
	var said struct {
		From  int
		Error string
		Holds bool
	}
	if err != nil || json.Unmarshal(text, &said) != nil || said.Holds != (said.Error == "") {
		o.t.Fatalf("%s, %v", text, err)
	}
	return said.Error
}

// Whatever refuses leaves the session as it was: its lock, its file, its binding.
func TestARefusedTakeOverChangesNothing(t *testing.T) {
	handsOver(t)
	was := pass
	defer func() { pass = was }()
	broken := errors.New("disk trouble")
	for _, c := range []struct {
		why    string
		change func(*holding)
		pass   func(*Locks, string, string) (int, error)
		want   string
	}{
		{"Ask AI's", func(h *holding) { h.mu.Lock(); defer h.mu.Unlock(); h.AskAI = true }, nil, "an Ask AI session keeps its name; end it from Ask AI"},
		{"ending", func(h *holding) { h.End() }, nil, "the session that holds it is ending; try again"},
		{"another's name", func(h *holding) { h.mu.Lock(); defer h.mu.Unlock(); h.name = "#claude/another" }, nil, "the session asked does not hold it any more, or nobody waits for it"},
		{"the taker gave up", nil, func(*Locks, string, string) (int, error) { return 0, nil }, "nobody waits for it any more"},
		{"the lock cannot move", nil, func(*Locks, string, string) (int, error) { return 0, broken }, "disk trouble"},
		{"the file cannot be written", func(h *holding) { h.mu.Lock(); defer h.mu.Unlock(); h.Dir = filepath.Join(h.Dir, "gone") }, nil, "no such file or directory"},
	} {
		for _, taker := range []string{"go", "bun"} {
			t.Run(c.why+", "+taker, func(t *testing.T) {
				pass = was
				if c.pass != nil {
					pass = c.pass
				}
				o := newOffice(t)
				h := o.hold("old", nil)
				file, before := h.File(), fileEnv(t, h.File())
				if c.change != nil {
					c.change(h)
				}
				why := o.take(taker, h.Locks)
				if !strings.Contains(why, c.want) || !strings.HasSuffix(why, mine+" was not taken over") {
					t.Errorf("%q, want %q", why, c.want)
				}
				if after := fileEnv(t, file); !maps.Equal(before, after) || before["AGENT_BUS_TAKEOVER"] != "1" {
					t.Error("the session's file changed:", keys(after))
				}
				if !h.Locks.Holds(nameLock(mine)) || o.bound("old") != mine || h.lost.Load() != 0 || len(h.said) != 0 {
					t.Errorf("bound to %q, told %d times, said %q", o.bound("old"), h.lost.Load(), h.said)
				}
				if holder, err := h.Locks.Holder(nameLock(mine)); holder != os.Getpid() || err != nil {
					t.Error(holder, err)
				}
			})
		}
	}
}

// J278: the lock went over, and beside it something could not be cleared away.
// Undone, two sessions would have the name.
func TestALockThatIsPassedStaysPassed(t *testing.T) {
	handsOver(t)
	was := pass
	defer func() { pass = was }()
	pass = func(l *Locks, key, offer string) (int, error) {
		pid, _ := l.Pass(key, offer)
		return pid, errors.New("disk trouble")
	}
	o := newOffice(t)
	h := o.hold("old", nil)
	if why := o.take("bun", h.Locks); why != "" {
		t.Fatal(why)
	}
	if fileEnv(t, h.File())["AGENT_BUS_LOST"] != "1" || o.bound("old") != "" || h.lost.Load() != 1 || len(h.said) != 2 || h.said[0] != "a file of "+mine+"'s lock could not be removed: disk trouble" {
		t.Errorf("bound to %q, said %q", o.bound("old"), h.said)
	}
}

// A request can wait behind another change of the session until its launcher has
// given up. Then nobody gets the name.
func TestATakerThatLeftWhileItWaited(t *testing.T) {
	handsOver(t)
	o := newOffice(t)
	h := o.hold("old", nil)
	b, _ := OpenBindings(o.dir, "claude")
	taker, _ := OpenLocks(b)
	if ok, err := taker.Lock(offerLock(mine)); !ok || err != nil {
		t.Fatal(ok, err)
	}
	h.mu.Lock()
	answer := make(chan string)
	go func() {
		_, said := h.post("/take-over", "Bearer "+h.control.key, `{"name":"`+mine+`"}`)
		answer <- said
	}()
	time.Sleep(50 * time.Millisecond)
	if passed, err := taker.Settle(nameLock(mine), offerLock(mine)); passed || err != nil {
		t.Fatal(passed, err)
	}
	h.mu.Unlock()
	if said := <-answer; said != "the session asked does not hold it any more, or nobody waits for it" || !h.Locks.Holds(nameLock(mine)) || fileEnv(t, h.File())["AGENT_BUS_LOST"] != "" {
		t.Error(said)
	}
}

// Two launchers want the name at once, and a third start tries all the time: one
// taker gets it, and it is never free in between.
func TestTwoTakersAndAThirdStart(t *testing.T) {
	handsOver(t)
	for range 5 {
		o := newOffice(t)
		h := o.hold("old", nil)
		var stop atomic.Bool
		var won atomic.Int32
		var all sync.WaitGroup
		b, _ := OpenBindings(o.dir, "claude")
		third, _ := OpenLocks(b)
		all.Go(func() {
			for !stop.Load() {
				if ok, _ := third.Lock(nameLock(mine)); ok {
					t.Error("the name was free")
					return
				}
			}
		})
		var takers sync.WaitGroup
		holds := make([]*begun, 2)
		for i := range holds {
			holds[i] = o.begin("new"+strconv.Itoa(i), mine, takesOver, func(c *Claim) { c.Warn = func(string) {} })
			takers.Go(func() {
				if n, err := holds[i].Take(o.t.Context()); err == nil {
					n.Bus.Close()
					won.Add(1)
				}
			})
		}
		takers.Wait()
		stop.Store(true)
		all.Wait()
		if won.Load() != 1 || h.lost.Load() != 1 {
			t.Errorf("%d have it, the old one was told %d times", won.Load(), h.lost.Load())
		}
		for _, b := range append(holds, &begun{Claim: &Claim{Locks: third}}) {
			b.Locks.Close()
		}
	}
}

// holdPeer starts one in a process of its own, and gives its input and its run directory.
func (o *office) holdPeer(step string, how syscall.Signal) (*exec.Cmd, io.Closer, string) {
	o.t.Helper()
	old := exec.CommandContext(o.t.Context(), os.Args[0])
	old.Env = append(os.Environ(), "HOLD_PEER="+o.URL, "HOLD_TOKEN="+o.token, "HOLD_DIR="+o.dir, "HOLD_AT="+step, "HOLD_SIGNAL="+strconv.Itoa(int(how)))
	old.Stderr = os.Stderr
	in, _ := old.StdinPipe()
	out, _ := old.StdoutPipe()
	if err := old.Start(); err != nil {
		o.t.Fatal(err)
	}
	line := bufio.NewScanner(out)
	line.Scan()
	return old, in, line.Text()
}

// One that is frozen after it passed the lock goes on when the new session has
// long begun to read: it tells its own session's bus tools, and not the new one's.
func TestAFrozenLauncherLeavesTheNewSessionAlone(t *testing.T) {
	handsOver(t)
	t.Parallel()
	for _, step := range []string{"passed", "told"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t)
			old, in, dir := o.holdPeer(step, syscall.SIGSTOP)
			first := face(t, dir, "")
			b := o.begin("new", mine, takesOver)
			n, err := b.Take(t.Context())
			if err != nil {
				t.Fatal(b.Abandon(err))
			}
			defer b.Locks.Close()
			defer n.Bus.Close()
			run, err := NewRun(filepath.Join(o.dir, "runs"), "claude")
			if err != nil {
				t.Fatal(err)
			}
			if err := WriteSession(filepath.Join(run, "bus-env.json"), map[string]string{"AGENT_BUS_NAME": mine}); err != nil {
				t.Fatal(err)
			}
			second := face(t, run, "")
			old.Process.Signal(syscall.SIGCONT)
			in.Close()
			old.Wait() // it ends when the hand-over is through
			if !first() {
				t.Error("the old session's bus tools were not told")
			}
			if second() {
				t.Error("the new session's bus tools were told to let go")
			}
			if !b.Locks.Holds(nameLock(mine)) {
				t.Error("the new launcher lost the lock")
			}
		})
	}
}

// The old launcher dies or is frozen at each step.
func TestTheOldLauncherStopsAtAStep(t *testing.T) {
	handsOver(t)
	t.Parallel()
	for _, taker := range []string{"go", "bun"} {
		for _, step := range []string{"asked", "written", "passed", "told"} {
			for _, how := range []syscall.Signal{syscall.SIGKILL, syscall.SIGSTOP} {
				t.Run(fmt.Sprintf("%s, %v, %s", step, how, taker), func(t *testing.T) {
					t.Parallel()
					o := newOffice(t)
					old, in, dir := o.holdPeer(step, how)
					file := filepath.Join(dir, "bus-env.json")
					// Its parent has to see it die, or it stays there as a zombie.
					gone := make(chan struct{})
					if how == syscall.SIGKILL {
						go func() { old.Wait(); close(gone) }()
					}
					why := o.take(taker, nil)
					if how == syscall.SIGKILL && strings.Contains(why, "does not answer") {
						// Its connection ends a moment before the system counts it as gone.
						// Then nothing was taken, and the next try gets the name.
						<-gone
						why = o.take(taker, nil)
					}
					if how == syscall.SIGSTOP && (step == "asked" || step == "written") {
						if !strings.Contains(why, "does not answer; continue it or end it; "+mine+" was not taken over") {
							t.Errorf("%q", why)
						}
						// Continued, it notices that nobody waits.
						old.Process.Signal(syscall.SIGCONT)
						for end := time.Now().Add(5 * time.Second); time.Now().Before(end) && (o.bound("old") != mine || fileEnv(t, file)["AGENT_BUS_LOST"] != ""); {
							time.Sleep(10 * time.Millisecond)
						}
						if o.bound("old") != mine || fileEnv(t, file)["AGENT_BUS_LOST"] != "" {
							t.Error("the old session did not get its name back")
						}
						b, _ := OpenBindings(o.dir, "claude")
						if l, _ := OpenLocks(b); func() int { pid, _ := l.Holder(nameLock(mine)); return pid }() != old.Process.Pid {
							t.Error("the old launcher has lost the lock")
						}
					} else if why != "" {
						t.Error(why)
					} else if fileEnv(t, file)["AGENT_BUS_LOST"] != "1" {
						t.Error("the old session does not know that its name is gone")
					} else if step != "asked" && o.bound("old") != "" {
						t.Error("the old conversation would still come back under", o.bound("old"))
					}
					if how == syscall.SIGSTOP {
						old.Process.Signal(syscall.SIGCONT)
						in.Close()
						old.Wait()
					} else {
						<-gone
					}
					// The label's lock of a killed one waits for the next start with that label.
					for _, key := range []string{nameLock(mine), offerLock(mine)} {
						if left := filesIn(lockDir(o.dir, key)); left != nil {
							t.Errorf("the lock %s has %v", key, left)
						}
					}
				})
			}
		}
	}
}

func TestOnlyACertainFaceIsToldToLetGo(t *testing.T) {
	handsOver(t)
	runs := t.TempDir()
	started := startTime(os.Getppid()) // some living process that is not this one
	pid := strconv.Itoa(os.Getppid())
	const fork = "fork-0a0a0a0a-0a0a-0a0a-0a0a-0a0a0a0a0a0a.json"
	env := func(name string) string { return `{"AGENT_BUS_NAME":"` + name + `"}` }
	for i, c := range []struct {
		what  string
		files map[string]string
		mode  os.FileMode
		want  bool
	}{
		{"the session's", map[string]string{"face-" + pid: started, "bus-env.json": env(mine)}, 0o600, true},
		{"the session's, told that it lost the name", map[string]string{"face-" + pid: started, "bus-env.json": `{"AGENT_BUS_NAME":"` + mine + `","AGENT_BUS_LOST":"1"}`}, 0o600, true},
		{"another name's", map[string]string{"face-" + pid: started, "bus-env.json": env("#claude/another")}, 0o600, false},
		{"of a process before this one with the pid", map[string]string{"face-" + pid: "1", "bus-env.json": env(mine)}, 0o600, false},
		{"without a start time", map[string]string{"face-" + pid: "", "bus-env.json": env(mine)}, 0o600, false},
		{"of a dead process", map[string]string{"face-999999999": started, "bus-env.json": env(mine)}, 0o600, false},
		{"this launcher's own pid", map[string]string{"face-" + strconv.Itoa(os.Getpid()): startTime(os.Getpid()), "bus-env.json": env(mine)}, 0o600, false},
		{"a pid in another form", map[string]string{"face-0" + pid: started, "bus-env.json": env(mine)}, 0o600, false},
		{"a fork's with the name", map[string]string{"face-" + pid: started, "fork-face-" + pid: started + "\n" + fork + "\n", fork: env(mine), "bus-env.json": env("#claude/another")}, 0o600, true},
		{"a fork's with another name", map[string]string{"face-" + pid: started, "fork-face-" + pid: started + "\n" + fork + "\n", fork: env("#claude/another"), "bus-env.json": env(mine)}, 0o600, false},
		{"an earlier fork's mark beside it", map[string]string{"face-" + pid: started, "fork-face-" + pid: "1\n" + fork + "\n", fork: env(mine), "bus-env.json": env(mine)}, 0o600, false},
		{"a fork's that names a file elsewhere", map[string]string{"../x.json": env(mine), "face-" + pid: started, "fork-face-" + pid: started + "\n../x.json\n", "bus-env.json": env(mine)}, 0o600, false},
		{"readable by others", map[string]string{"face-" + pid: started, "bus-env.json": env(mine)}, 0o644, false},
	} {
		dir := filepath.Join(runs, strconv.Itoa(i))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, text := range c.files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), c.mode); err != nil {
				t.Fatal(err)
			}
		}
		told := 0
		letGo(dir, mine, func(at int, s syscall.Signal) error {
			if told++; at != os.Getppid() || s != syscall.SIGUSR2 {
				t.Errorf("%s: %v to %d", c.what, s, at)
			}
			return nil
		})
		if (told == 1) != c.want || told > 1 {
			t.Errorf("%s: told %d times", c.what, told)
		}
		os.RemoveAll(dir)
	}
	// A mark that is a link says nothing.
	dir := filepath.Join(runs, "link")
	os.Mkdir(dir, 0o700)
	os.WriteFile(filepath.Join(runs, "mark"), []byte(started), 0o600)
	os.WriteFile(filepath.Join(dir, "bus-env.json"), []byte(env(mine)), 0o600)
	os.Symlink(filepath.Join(runs, "mark"), filepath.Join(dir, "face-"+pid))
	letGo(dir, mine, func(int, syscall.Signal) error { t.Error("told through a link"); return nil })
	// Nor one that went away between the two looks.
	defer func() { look = reads }()
	looks := 0
	look = func(string, int, string) string { looks++; return []string{"it", ""}[looks-1] }
	letGo(dir, mine, func(int, syscall.Signal) error { t.Error("told without a second look"); return nil })
	if looks != 2 {
		t.Errorf("%d looks", looks)
	}
}

// J282: a socket that the launcher finds by itself is used only from a directory
// that nobody else can put one into, as agent-bus does.
func TestASocketInAnOpenDirectoryIsNotUsed(t *testing.T) {
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	run := t.TempDir()
	if err := os.Chmod(run, 0o700); err != nil { // a umask may leave it open to the group
		t.Fatal(err)
	}
	dir := filepath.Join(run, "agent-bus")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sockets := map[string]string{}
	for token, name := range map[string]string{"": "user-" + account.Username + ".sock", "key": "bus.sock"} {
		sockets[token] = filepath.Join(dir, name)
		l, err := net.Listen("unix", sockets[token])
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
	}
	for token, socket := range sockets {
		env := map[string]string{"XDG_RUNTIME_DIR": run, "AGENT_BUS_TOKEN": token}
		if addr, err := FindBus(func(k string) string { return env[k] }); addr != socket || err != nil {
			t.Errorf("%q, %v; want %s", addr, err, socket)
		}
		if err := os.Chmod(dir, 0o770); err != nil {
			t.Fatal(err)
		}
		if addr, err := FindBus(func(k string) string { return env[k] }); addr != "" || err == nil || errors.Is(err, ErrNoBus) || !strings.Contains(err.Error(), dir+": directory is group- or other-writable") {
			t.Errorf("%q, %v", addr, err)
		}
		env["AGENT_BUS_ADDR"] = socket // named, it is used as it is
		if addr, err := FindBus(func(k string) string { return env[k] }); addr != socket || err != nil {
			t.Errorf("%q, %v", addr, err)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

// today is a whole launcher of today's, with a Claude that only waits. The guard
// lets it go to this test's bus alone (launchers/bus-guard.ts).
type today struct {
	cmd  *exec.Cmd
	home string
	log  string
}

func (o *office) today(args ...string) *today {
	o.t.Helper()
	needsBun(o.t)
	home := o.t.TempDir()
	l := &today{home: home, log: filepath.Join(home, "log")}
	claude := filepath.Join(home, "claude")
	if err := writeProgram(claude, "#!/bin/sh\n[ \"$1\" = plugin ] && exit 0\necho up >> '"+filepath.Join(home, "up")+"'\nexec sleep 50\n"); err != nil {
		o.t.Fatal(err)
	}
	log, err := os.Create(l.log)
	if err != nil {
		o.t.Fatal(err)
	}
	defer log.Close()
	l.cmd = exec.CommandContext(o.t.Context(), "bun", append([]string{"--no-install", "--preload", "../../launchers/bus-guard.ts", "../../launchers/launcher.ts", "claude"}, args...)...)
	l.cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + home, "NO_COLOR=1", "CLAUDE_BIN=" + claude,
		"XDG_STATE_HOME=" + strings.TrimSuffix(o.dir, "/agent-bus/sessions"), "XDG_RUNTIME_DIR=" + home,
		"AGENT_BUS_ADDR=" + o.URL, "AB_TEST_BUS=" + o.URL, "AGENT_BUS_TOKEN=" + o.token, "AGENT_BUS_NAME=" + mine}
	l.cmd.Stdout, l.cmd.Stderr = log, log
	l.cmd.Cancel = func() error { return l.cmd.Process.Signal(syscall.SIGTERM) } // it ends its Claude
	l.cmd.WaitDelay = 5 * time.Second
	if err := l.cmd.Start(); err != nil {
		o.t.Fatal(err)
	}
	return l
}

func (l *today) said() string { text, _ := os.ReadFile(l.log); return string(text) }

func (l *today) up() bool {
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end) && syscall.Kill(l.cmd.Process.Pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(l.home, "up")); err == nil {
			return true
		}
	}
	return false
}

func (l *today) end() { l.cmd.Process.Signal(syscall.SIGTERM); l.cmd.Wait() }

// Both launchers whole, but for Claude: a name goes from today's to Go and back.
func TestANameMovesBetweenBothLaunchers(t *testing.T) {
	handsOver(t)
	o := newOffice(t)
	o.dir = filepath.Join(o.dir, "agent-bus/sessions")
	first := o.today()
	if !first.up() {
		t.Fatal(first.said())
	}
	if _, err := hold(o.URL, "wrong", o.dir, "s", mine, func(string) {}); err == nil {
		t.Error("a start with a wrong key took the name")
	}
	h := o.hold("s", nil)
	if !strings.Contains(first.said(), mine+" was taken over by another session (--take-over)") {
		t.Error("the first one's screen:", first.said())
	}
	if holder, err := h.Locks.Holder(nameLock(mine)); holder != os.Getpid() || err != nil {
		t.Error(holder, err)
	}
	// Without --take-over the name stays where it is.
	plain := o.today("--fresh")
	if err := plain.cmd.Wait(); err == nil || !strings.Contains(plain.said(), "already launched") {
		t.Error("a plain start:", err, plain.said())
	}
	h.mu.Lock()
	h.AskAI = true
	h.mu.Unlock()
	refused := o.today("--fresh", "--take-over")
	if err := refused.cmd.Wait(); err == nil || !strings.Contains(refused.said(), "an Ask AI session keeps its name; end it from Ask AI; "+mine+" was not taken over") {
		t.Error("a refused take-over:", err, refused.said())
	}
	h.mu.Lock()
	h.AskAI = false
	h.mu.Unlock()
	last := o.today("--fresh", "--take-over")
	if !last.up() {
		t.Fatal(last.said())
	}
	if holder, err := h.Locks.Holder(nameLock(mine)); holder != last.cmd.Process.Pid || err != nil || h.lost.Load() != 1 {
		t.Error(holder, err, h.lost.Load())
	}
	first.end()
	last.end()
	if holder, err := h.Locks.Holder(nameLock(mine)); holder != 0 || err != nil {
		t.Error("the last one left its lock:", holder, err)
	}
}

// A launcher that ends while it gives the name away finishes that first, but
// does not wait for the readers.
func TestAnEndDuringAHandOver(t *testing.T) {
	handsOver(t)
	o := newOffice(t)
	h := o.hold("old", nil)
	reading, stop := context.WithCancel(t.Context())
	defer stop()
	go h.named.Bus.Consume(reading, busclient.Read{Wait: time.Minute})
	for r := o.records()[mine]; r.Readers == nil || *r.Readers == 0; r = o.records()[mine] {
		time.Sleep(5 * time.Millisecond)
	}
	var done atomic.Bool
	ended := make(chan time.Duration, 1)
	h.mu.Lock()
	h.Lost = func() {
		go func() {
			start := time.Now()
			h.End()
			if !done.Load() {
				t.Error("it ended in the middle")
			}
			ended <- time.Since(start)
		}()
		time.Sleep(100 * time.Millisecond)
		done.Store(true)
	}
	h.mu.Unlock()
	if why := o.take("go", nil); why != "" {
		t.Error(why)
	}
	if took := <-ended; took > letGoWait-500*time.Millisecond {
		t.Error("the end waited for the readers:", took)
	}
}

func TestAnEndBeforeTheSessionHasItsFile(t *testing.T) {
	h := &Held{Dir: t.TempDir()}
	h.End()
	h.End()
	if err := h.Hold(mine, map[string]string{}); err == nil {
		t.Error("a session began after its launcher's end")
	}
	if _, err := os.Stat(h.File()); err == nil {
		t.Error("its file is there")
	}
	if _, err := h.HandOver(mine); err == nil || err.Error() != "the session that holds it is ending; try again" {
		t.Error(err)
	}
}

// Without start times nobody can tell a face from another process with its pid.
func TestASystemWithoutStartTimes(t *testing.T) {
	o := newOffice(t)
	h := o.hold("s", nil)
	defer func(was string) { proc = was }(proc)
	proc = t.TempDir()
	if _, err := h.HandOver(mine); err == nil || err.Error() != "a running session cannot be told to let go on this system; end it first" {
		t.Error(err)
	}
}

// Somebody without the key cannot keep connections, and a slow answer comes all the same.
func TestAConnectionThatSaysNothingIsClosed(t *testing.T) {
	defer func(was time.Duration) { controlWait = was }(controlWait)
	controlWait = 200 * time.Millisecond
	c, err := Serve(Answers{HandOver: func(string) (string, error) { time.Sleep(4 * controlWait); return "passed on", nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	head := "POST /take-over HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer " + c.key + "\r\n"
	for _, sent := range []string{"", "POST /take", head, head + "Content-Length: 9\r\n\r\n{", "GET / HTTP/1.1\r\nHost: x\r\n\r\n"} {
		conn, err := net.Dial("tcp", strings.TrimPrefix(c.addr, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(conn, sent)
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("after %q the connection stays", sent[:min(12, len(sent))])
		}
		conn.Close()
	}
	h := &holding{control: c}
	if status, said := h.post("/take-over", "Bearer "+c.key, `{"name":"x"}`); status != 200 || said != "passed on" {
		t.Error(status, said)
	}
}

// Other accounts can never read a session's file, not even while it is written.
func TestASessionsFileIsPrivateFromTheStart(t *testing.T) {
	dir := t.TempDir()
	defer syscall.Umask(syscall.Umask(0))
	stop, seen := make(chan struct{}), make(chan int)
	go func() {
		n := 0
		for {
			select {
			case <-stop:
				seen <- n
				return
			default:
			}
			files, _ := os.ReadDir(dir)
			for _, f := range files {
				if info, err := f.Info(); err == nil {
					if n++; info.Mode().Perm() != 0o600 {
						t.Errorf("%s: %v", f.Name(), info.Mode())
					}
				}
			}
		}
	}()
	err := WriteSession(filepath.Join(dir, "bus-env.json"), map[string]string{"X": strings.Repeat("x", 16<<20)})
	close(stop)
	if n := <-seen; err != nil || n == 0 {
		t.Error("never looked while it was written:", n, err)
	}
}
