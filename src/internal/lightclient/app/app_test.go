package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/version"
)

// These tests run the programs as they are built: agent-busd, and agent-bus as
// each session's connector and as the backend that a connector starts. Only
// Claude and its launcher are played. Every place is a scratch one, given with
// --dir: without it a connector would use this account's own backend.

var programs string // where the built ones are

func TestMain(m *testing.M) {
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "lca-")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer os.RemoveAll(dir)
		args := []string{"build", "-o", dir}
		if info, ok := debug.ReadBuildInfo(); ok && slices.Contains(info.Settings, debug.BuildSetting{Key: "-race", Value: "true"}) {
			args = append(args, "-race") // as this test is
		}
		build := exec.Command("go", append(args, "./cmd/agent-bus", "./cmd/agent-busd")...)
		build.Dir = "../../.."
		if out, err := build.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "build the programs: %v\n%s", err, out)
			return 1
		}
		programs = dir
		return m.Run()
	}())
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not in time: %s", what)
		}
	}
}

// world is one daemon with the names on it, and the place of one backend.
type world struct {
	t           *testing.T
	root, addr  string
	place       link.Place
	secret      map[string]string // every credential there is, by whose it is
	owner, peer *busclient.Client
	noBackend   bool             // none is started in this test
	ended       func(log string) // judges what is only certain once nothing runs any more
}

// keeper ends the daemon and the backend of a test program that is killed, by go
// test because a test hangs or by anybody else: no cleanup runs then, and a
// backend with a message in hand would stay for an hour. It is told the daemon's
// pid, and then that the test has ended both itself. When its input ends before
// that, the test program is gone, and in 1 s no connector starts a backend any
// more.
//
// Either pid may be a stranger's by then. ps cannot tell, since both programs
// give themselves a title. So each is killed only while its own socket still
// answers: curl ends with 7 when it does not, and with 127 there is no curl. A
// backend that is leaving does not answer either, and is gone within 30 s.
const keeper = `read -r daemon
read -r _ && exit
sleep 1
lives() { curl -qs -m 1 --unix-socket "$1" http://x; case $? in 7 | 127) false; esac; }
lives "$1" && kill -9 $daemon
lives "$2" && kill -9 $(sed -n 's/.* started: release .*, pid //p' "$3")`

func newWorld(t *testing.T) *world {
	t.Parallel()
	root, err := os.MkdirTemp("", "lca-") // a socket's path must be short
	check(t, err)
	t.Cleanup(func() { os.RemoveAll(root) })
	w := &world{t: t, root: root, addr: filepath.Join(root, "bus.sock"), place: link.Place{Dir: filepath.Join(root, "client")}, secret: map[string]string{}}
	daemon := exec.Command(filepath.Join(programs, "agent-busd"), "--socket", w.addr, "--addr", "127.0.0.1:0", "--owner", "alice@h",
		"--db", filepath.Join(root, "bus.db"), "--create", "--flush-every", "0", "--dashboard", "")
	daemon.Env = []string{"HOME=" + root}
	var log bytes.Buffer
	daemon.Stdout, daemon.Stderr = &log, &log
	keep := exec.Command("sh", "-c", keeper, "keeper", w.addr, w.place.Socket(), w.place.Log())
	keep.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // a ^C is not for it
	tell, err := keep.StdinPipe()
	check(t, err)
	check(t, keep.Start())
	check(t, daemon.Start())
	fmt.Fprintln(tell, daemon.Process.Pid)
	t.Cleanup(func() {
		_ = daemon.Process.Signal(syscall.SIGTERM)
		_ = daemon.Wait()
		fmt.Fprintln(tell, "both have ended")
		_ = keep.Wait()
		if t.Failed() {
			t.Logf("the daemon's log:\n%s", log.String())
		}
	})
	t.Cleanup(w.end)
	me, err := user.Current()
	check(t, err)
	until(t, "the daemon gives its owner a token", func() bool {
		ask := exec.Command(filepath.Join(programs, "agent-bus"), "token", "alice@h")
		ask.Env = []string{"HOME=" + root, "AGENT_BUS_ADDR=" + api.UserSocket(root, me.Username)}
		out, err := ask.Output()
		w.secret["alice@h"] = strings.TrimSpace(string(out))
		return err == nil
	})
	w.owner = w.client("alice@h")
	for _, name := range []string{"#one@h", "#two@h", "#new@h", "#peer@h"} {
		_, err := w.owner.Register(t.Context(), protocol.Record{Kind: protocol.KindAgent, Name: name, Owner: "alice@h", Allow: []string{"*"}}, true)
		check(t, err)
		w.secret[name], err = w.owner.Token(t.Context(), name)
		check(t, err)
	}
	for _, who := range []string{"one", "two"} { // a card that only that session may see
		_, err := w.owner.Register(t.Context(), protocol.Record{Kind: protocol.KindResource, Name: "card-" + who + "@h", Owner: "alice@h",
			Allow: []string{"#" + who + "@h"}, Resource: &protocol.Resource{URI: "https://example.com/" + who}}, true)
		check(t, err)
	}
	w.peer = w.client("#peer@h")
	return w
}

func (w *world) client(name string) *busclient.Client {
	c, err := busclient.New(busclient.Options{Addr: w.addr, Token: w.secret[name]})
	check(w.t, err)
	w.t.Cleanup(c.Close)
	return c
}

// send is a message from the peer. What answers it has the same topic.
func (w *world) send(to, text string) (id string) {
	w.t.Helper()
	sent, err := w.peer.Send(w.t.Context(), protocol.Envelope{To: to, Topic: "about " + to, Body: text})
	check(w.t, err)
	return sent.ID
}

// answer is what the peer gets next, or nothing.
func (w *world) answer(wait time.Duration) string {
	w.t.Helper()
	m, err := w.peer.Consume(w.t.Context(), busclient.Read{Wait: wait})
	check(w.t, err)
	if m == nil {
		return ""
	}
	return fmt.Sprintf("%s, %s: %s", m.From, m.Topic, m.Body)
}

// inbox is how many read a name's, and how much waits there.
func (w *world) inbox(name string) (readers, queued int) {
	w.t.Helper()
	raw, err := w.owner.Lookup(w.t.Context(), name)
	check(w.t, err)
	var r protocol.Record
	check(w.t, json.Unmarshal(raw, &r))
	if r.Readers != nil {
		readers = *r.Readers
	}
	return readers, r.Queued
}

var started = regexp.MustCompile(`started: release (\S+), pid (\d+)`)

// backend is the process that serves the sessions now, and the release it says it is.
func (w *world) backend() (pid int, release string) {
	log, _ := os.ReadFile(w.place.Log())
	if m := started.FindStringSubmatch(string(log)); m != nil {
		pid, _ = strconv.Atoi(m[2])
		release = m[1]
	}
	return pid, release
}

// shows checks all that the process list tells of one of the programs.
func (w *world) shows(pid int, want string) {
	w.t.Helper()
	if info, ok := debug.ReadBuildInfo(); !ok || !slices.Contains(info.Settings, debug.BuildSetting{Key: "CGO_ENABLED", Value: "1"}) {
		w.t.Log("NOT TESTED: a program built without cgo sets no title")
		return
	}
	out, err := exec.Command("ps", "-ww", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	if got := strings.TrimSpace(string(out)); err != nil || got != want+" "+version.String {
		w.t.Errorf("the process list shows %q for %s: %v", got, want, err)
	}
}

func alive(pid int) bool { return pid > 1 && syscall.Kill(pid, 0) == nil }

// end stops the backend, which outlives its sessions, and reads what it logged.
func (w *world) end() {
	pid, _ := w.backend()
	if w.noBackend {
		if pid != 0 {
			w.t.Error("a backend was started")
		}
		return
	}
	if !alive(pid) || syscall.Kill(pid, syscall.SIGTERM) != nil {
		w.t.Errorf("there is no backend to stop: pid %d", pid)
	}
	// For a message in hand whose session is gone it waits 10 s, and it is gone
	// after 30 s in any case.
	late := time.AfterFunc(40*time.Second, func() {
		w.t.Error("the backend does not leave")
		_ = syscall.Kill(pid, syscall.SIGKILL)
	})
	for alive(pid) {
		time.Sleep(5 * time.Millisecond)
	}
	late.Stop()
	before, _ := os.ReadFile(w.place.Log() + ".1") // a killed one's
	log, _ := os.ReadFile(w.place.Log())
	log = append(before, log...)
	if w.ended != nil {
		w.ended(string(log))
	}
	w.clean("the backend's log", string(log))
	if strings.Contains(string(log), "\ninit ") {
		w.t.Error("the backend has the environment of a session")
	}
	if w.t.Failed() {
		w.t.Logf("the backend's log:\n%s", log)
	}
}

func (w *world) clean(what, text string) {
	for whose, secret := range w.secret {
		if secret == "" || strings.Contains(text, secret) {
			w.t.Errorf("%s has the credential of %s", what, whose)
		}
	}
}

// claude is one session: Claude Code, and the launcher that started it.
type claude struct {
	w           *world
	name        string            // at the start
	files, file string            // the directory for its bigfiles, and the launcher's file about it
	root        string            // the directory for all runs of its launcher, by its name if none is given
	run         string            // the launcher's directory for it, "run" if none is given
	more        map[string]string // what the launcher's file also says
	runtimeID   string            // the id Claude gives its session, if any
	today       bool              // it has today's face, not the light client's
	cmd         *exec.Cmd
	killed      bool // by the test
	launcher    *httptest.Server
	in          io.Writer
	n           int
	listens     time.Time
	said        bytes.Buffer // on its standard error, to be read once it has ended

	mu    sync.Mutex
	asked []string // of the launcher
	lines []line   // from the connector
}

type line struct {
	at     time.Time
	raw    string
	ID     json.RawMessage
	Method string
	Params struct{ Content string }
	Result struct {
		IsError      bool
		Content      []struct{ Text string }
		Instructions string
		ServerInfo   struct{ Version string }
		Tools        []struct{ Name string }
		Resources    []struct{ URI string }
	}
}

func (l line) text() (all string) {
	for _, c := range l.Result.Content {
		all += c.Text
	}
	return all
}

// sessions starts two at the same moment, as far as Claude's first request.
func (w *world) sessions() (one, two *claude) {
	w.t.Helper()
	one, two = w.session("#one@h"), w.session("#two@h")
	one.hello()
	two.hello()
	for _, c := range []*claude{one, two} {
		hello := c.answer(1).Result
		if hello.ServerInfo.Version != version.String {
			w.t.Errorf("%s is told release %q", c.name, hello.ServerInfo.Version)
		}
		for _, want := range []string{"You are " + c.name + " on the agent bus", "the tab of " + c.name} {
			if !strings.Contains(hello.Instructions, want) {
				w.t.Errorf("%s is told nothing of %q in %q", c.name, want, hello.Instructions)
			}
		}
		c.listens = time.Now()
		fmt.Fprintln(c.in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	}
	return one, two
}

func (c *claude) hello() int {
	return c.request("initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "claude", "version": "1"}})
}

func (w *world) session(name string, how ...func(*claude)) *claude {
	c := &claude{w: w, name: name, root: strings.TrimSuffix(name[1:], "@h"), run: "run"}
	for _, set := range how {
		set(c)
	}
	dir := filepath.Join(w.root, c.root)
	c.files, c.file = filepath.Join(dir, "files"), filepath.Join(dir, c.run, "bus-env.json")
	check(w.t, os.MkdirAll(filepath.Dir(c.file), 0700))
	check(w.t, os.MkdirAll(c.files, 0700))
	check(w.t, os.WriteFile(filepath.Join(c.files, "in.txt"), []byte("a file of "+name), 0600))
	control := "the launcher of " + name
	w.secret[control] = "control-" + strings.Repeat(name[1:2], 20)
	c.launcher = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "Bearer "+w.secret[control] {
			w.t.Errorf("%s is asked for %s with another credential", control, r.URL)
		}
		c.mu.Lock()
		c.asked = append(c.asked, r.URL.Path+" "+string(body))
		c.mu.Unlock()
		switch r.URL.Path {
		case "/rename":
			c.becomes("#new@h")
			io.WriteString(rw, "registered as #new@h")
		case "/fork":
			c.writes("fork-"+c.runtimeID+".json", "#new@h")
			io.WriteString(rw, "#new@h")
		case "/deliver": // the first time it is not now
			if n := len(slices.DeleteFunc(c.launcherWas(), func(l string) bool { return !strings.HasPrefix(l, "/deliver ") })); n == 1 {
				rw.WriteHeader(http.StatusServiceUnavailable)
			} else {
				rw.WriteHeader(http.StatusNoContent)
			}
		case "/label":
			io.WriteString(rw, `{"current":"`+control+`","recommended":"r"}`)
		default:
			io.WriteString(rw, "the-id")
		}
	}))
	w.t.Cleanup(c.launcher.Close)
	c.becomes(name)

	cmd := exec.Command(filepath.Join(programs, "agent-bus"), "connector", "--dir="+w.place.Dir)
	// Had the backend this GODEBUG, its log would show how it was initialized.
	cmd.Env = []string{"HOME=" + w.root, "AGENT_BUS_SESSION_FILE=" + c.file, "GODEBUG=inittrace=1"}
	if c.today {
		cmd = c.todaysFace()
	}
	if c.cmd = cmd; c.runtimeID != "" {
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_SESSION_ID="+c.runtimeID)
	}
	in, err := cmd.StdinPipe()
	check(w.t, err)
	out, err := cmd.StdoutPipe()
	check(w.t, err)
	cmd.Stderr = &c.said
	check(w.t, cmd.Start())
	c.in = in
	read := make(chan struct{})
	go func() {
		defer close(read)
		for r := bufio.NewReader(out); ; {
			text, err := r.ReadString('\n')
			if err != nil {
				return
			}
			l := line{at: time.Now(), raw: text}
			if json.Unmarshal([]byte(text), &l) != nil {
				w.t.Errorf("%s is written %q", name, text)
			}
			c.mu.Lock()
			c.lines = append(c.lines, l)
			c.mu.Unlock()
		}
	}()
	w.t.Cleanup(func() {
		in.Close()
		<-read
		if err := cmd.Wait(); err != nil && !c.killed {
			w.t.Errorf("the connector of %s: %v", name, err)
		}
		w.clean("what the connector of "+name+" wrote", c.said.String()+c.all())
		if !c.today && !strings.Contains(c.said.String(), "init ") {
			w.t.Error("GODEBUG shows nothing, so nothing is known of the backend's environment")
		}
	})
	return c
}

// becomes writes the launcher's file for the session under a name, whole.
func (c *claude) becomes(name string) { c.writes(filepath.Base(c.file), name) }

func (c *claude) writes(file, name string) {
	data, _ := json.Marshal(c.env(name))
	file = filepath.Join(filepath.Dir(c.file), file)
	if err := os.WriteFile(file+".new", data, 0600); err != nil {
		c.w.t.Error(err)
	}
	if err := os.Rename(file+".new", file); err != nil {
		c.w.t.Error(err)
	}
}

// env is what the launcher tells the session's face.
func (c *claude) env(name string) map[string]string {
	env := map[string]string{"AGENT_BUS_NAME": name, "AGENT_BUS_TOKEN": c.w.secret[name], "AGENT_BUS_ADDR": c.w.addr,
		"AGENT_BUS_RUNTIME": "claude", "AGENT_BUS_BIGFILE_DIR": c.files, "AGENT_BUS_TAB_LABEL": "the tab of " + c.name,
		"AGENT_BUS_CONTROL_ADDR": c.launcher.URL, "AGENT_BUS_CONTROL_TOKEN": c.w.secret["the launcher of "+c.name],
		"AGENT_BUS_RESET_PROOF": "the proof of " + c.name}
	maps.Copy(env, c.more)
	return env
}

func (c *claude) request(method string, params any) (id int) {
	c.n++
	r := map[string]any{"jsonrpc": "2.0", "id": c.n, "method": method}
	if params != nil {
		r["params"] = params
	}
	data, _ := json.Marshal(r)
	fmt.Fprintf(c.in, "%s\n", data)
	return c.n
}

func (c *claude) find(ok func(line) bool) (found []line) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, l := range c.lines {
		if ok(l) {
			found = append(found, l)
		}
	}
	return found
}

func (c *claude) all() (raw string) {
	for _, l := range c.find(func(line) bool { return true }) {
		raw += l.raw
	}
	return raw
}

func (c *claude) answer(id int) line {
	c.w.t.Helper()
	var got []line
	until(c.w.t, fmt.Sprintf("%s gets answer %d", c.name, id), func() bool {
		got = c.find(func(l line) bool { return l.Method == "" && string(l.ID) == strconv.Itoa(id) })
		return len(got) > 0
	})
	return got[0]
}

func (c *claude) calls(tool string, args map[string]any) (id int) {
	if args == nil {
		args = map[string]any{}
	}
	return c.request("tools/call", map[string]any{"name": tool, "arguments": args})
}

// tool calls one and wants something in its answer.
func (c *claude) tool(want, tool string, args map[string]any) {
	c.w.t.Helper()
	if l := c.answer(c.calls(tool, args)); l.Result.IsError || !strings.Contains(l.text(), want) {
		c.w.t.Errorf("%s: %s answers %q, not %q", c.name, tool, l.raw, want)
	}
}

// lists waits for a name in ab_ls, which leaves out a session between two reads.
func (c *claude) lists(name string) {
	c.w.t.Helper()
	until(c.w.t, c.name+" has "+name+" in ab_ls", func() bool {
		l := c.answer(c.calls("ab_ls", nil))
		if l.Result.IsError {
			c.w.t.Fatalf("%s: ab_ls answers %q", c.name, l.raw)
		}
		return strings.Contains(l.text(), name)
	})
}

func (c *claude) pushed(text string) []line {
	return c.find(func(l line) bool { return l.Method != "" && strings.Contains(l.Params.Content, text) })
}

// sees waits until a text is pushed, and says when it was.
func (c *claude) sees(text string) time.Time {
	c.w.t.Helper()
	until(c.w.t, fmt.Sprintf("%s sees %q", c.name, text), func() bool { return len(c.pushed(text)) > 0 })
	return c.pushed(text)[0].at
}

func (c *claude) launcherWas() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.asked)
}

// Another runtime's messages go to its launcher, one after the other and with the
// text of today, while Claude's beside it go to its channel. An answer finds its way.
func TestALauncherIsHandedTheMessages(t *testing.T) {
	w := newWorld(t)
	codex := w.session("#one@h", func(c *claude) { c.more = map[string]string{"AGENT_BUS_RUNTIME": "codex"} })
	beside := w.session("#two@h")
	for _, c := range []*claude{codex, beside} {
		c.hello()
		c.answer(1)
		fmt.Fprintln(c.in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	}
	id := w.send("#one@h", "first\nline two")
	second := w.send("#one@h", "second")
	w.send("#two@h", "for claude")
	beside.sees("for claude")
	message := func(id, text string) string {
		body, _ := json.Marshal(map[string]string{"message_id": id, "from": "#peer@h", "text": "from #peer@h · id " + id + " · topic \"about #one@h\"\nReply to #peer@h · topic \"about #one@h\"\n\n" + text})
		return string(body)
	}
	until(t, "the launcher has both", func() bool { return len(codex.launcherWas()) >= 3 })
	for i, want := range []string{message(id, "> first\n> line two"), message(id, "> first\n> line two"), message(second, "> second")} {
		var got, wanted any
		path, body, _ := strings.Cut(codex.launcherWas()[i], " ")
		if json.Unmarshal([]byte(body), &got) != nil || json.Unmarshal([]byte(want), &wanted) != nil || path != "/deliver" || !reflect.DeepEqual(got, wanted) {
			t.Errorf("the launcher got %s %s\nand not %s", path, body, want)
		}
	}
	codex.tool("", "ab_reply", map[string]any{"message_id": id, "text": "an answer"})
	if got := w.answer(5 * time.Second); got != "#one@h, about #one@h: an answer" {
		t.Errorf("the peer got %q", got)
	}
	if said := codex.all(); strings.Contains(said, "claude/channel") || strings.Contains(said, "line two") {
		t.Errorf("the runtime was written %s", said)
	}
	if n := len(beside.launcherWas()); n != 0 {
		t.Errorf("Claude's launcher was asked %d times", n)
	}
}

func TestTwoSessionsShareOneBackendAndNothingElse(t *testing.T) {
	w := newWorld(t)
	for _, name := range []string{"#one@h", "#two@h"} { // before anybody reads
		w.send(name, "early for "+name)
	}
	one, two := w.sessions()
	both := []*claude{one, two}
	for _, c := range both {
		if after := c.sees("early for " + c.name).Sub(c.listens); after < 2*time.Second {
			t.Errorf("%s was pushed a message %s after its handshake", c.name, after)
		}
	}
	pid, release := w.backend()
	if _, err := os.Stat(w.place.Log() + ".1"); err == nil || release != version.String {
		t.Errorf("a second backend was started, or this one is release %q", release)
	}
	if runtime.GOOS == "linux" {
		limits, err := os.ReadFile(fmt.Sprintf("/proc/%d/limits", pid))
		if err != nil || !regexp.MustCompile(`Max core file size +0 +0 `).Match(limits) {
			t.Errorf("the backend may leave a core file: %v\n%s", err, limits)
		}
		if _, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid)); err == nil && os.Geteuid() != 0 {
			t.Error("another process can look into the backend")
		}
	}
	w.shows(pid, "agent-bus client-backend")
	for _, c := range both {
		w.shows(c.cmd.Process.Pid, "agent-bus connector")
	}
	for _, c := range both {
		var names []string
		for _, tool := range c.answer(c.request("tools/list", nil)).Result.Tools {
			names = append(names, tool.Name)
		}
		if !slices.Equal(names, mcp.Names()) {
			t.Errorf("%s is offered %q", c.name, names)
		}
		// Each part acts as this session, on what only this session may use.
		c.lists("#two@h")
		c.tool("", "ab_send", map[string]any{"to": "#peer@h", "topic": "hello", "text": "from " + c.name})
		if got := w.answer(5 * time.Second); got != c.name+", hello: from "+c.name {
			t.Errorf("%s has sent %q", c.name, got)
		}
		c.tool("the launcher of "+c.name, "ab_tab_title", map[string]any{"label": "x"})
		c.tool(c.name, "ab_lock", map[string]any{"record": c.name, "name": "l", "ttl": "30s"})
		c.tool("", "ab_kv_set", map[string]any{"record": c.name, "name": "k", "value": "kept by " + c.name})
		c.tool("kept by "+c.name, "ab_kv_get", map[string]any{"record": c.name, "name": "k"})
		c.tool("", "ab_schedule_list", map[string]any{"record": c.name})
		c.tool("", "ab_bigfile_put", map[string]any{"record": c.name, "name": "f", "input_path": "in.txt"})
		c.tool("", "ab_bigfile_get", map[string]any{"record": c.name, "name": "f", "output_path": "out.txt"})
		if got, err := os.ReadFile(filepath.Join(c.files, "out.txt")); string(got) != "a file of "+c.name {
			t.Errorf("%s has stored %q, %v", c.name, got, err)
		}
		cards := c.answer(c.request("resources/list", nil)).Result.Resources
		if len(cards) != 1 || cards[0].URI != "https://example.com/"+c.name[1:4] {
			t.Errorf("%s sees the cards %v", c.name, cards)
		}
		// A question about the session is answered by its backend, once.
		_, err := w.peer.Send(t.Context(), protocol.Envelope{To: c.name, Topic: "ask", Ask: "status"})
		check(t, err)
		if got := w.answer(5 * time.Second); !strings.HasPrefix(got, c.name+", ask: ") {
			t.Errorf("%s is asked and the peer gets %q", c.name, got)
		}
	}
	if got := w.answer(300 * time.Millisecond); got != "" {
		t.Errorf("the peer also got %q", got)
	}
	for i, c := range both {
		other := both[1-i].name
		for _, text := range []string{"early for ", "a file of ", "kept by ", "the tab of ", "the launcher of ", "You are "} {
			if strings.Contains(c.all(), text+other) {
				t.Errorf("%s was shown %q", c.name, text+other)
			}
		}
	}
	if now, _ := w.backend(); now != pid || !alive(pid) {
		t.Errorf("the backend is %d, and was %d", now, pid)
	}
}

func TestAKilledBackendTakesNothingFromEitherSession(t *testing.T) {
	w := newWorld(t)
	one, two := w.sessions()
	both := []*claude{one, two}
	first := map[*claude]string{}
	for _, c := range both {
		first[c] = w.send(c.name, "before, for "+c.name)
		c.sees("before, for " + c.name)
	}
	pid, _ := w.backend()
	call := one.calls("ab_call", map[string]any{"to": "#peer@h", "text": "a question", "wait": "1m"})
	if got := w.answer(5 * time.Second); !strings.HasSuffix(got, ": a question") {
		t.Fatalf("asked %q", got)
	}
	check(t, syscall.Kill(pid, syscall.SIGKILL))
	killed := time.Now()
	for _, c := range both {
		// For some milliseconds the daemon still has the dead backend's read and
		// gives it what comes: a message is handed out at most once. After that
		// it waits in the inbox. The next backend reads in 2 s at the soonest.
		until(t, "the dead backend's read is gone", func() bool {
			readers, _ := w.inbox(c.name)
			return readers == 0 || time.Since(killed) > time.Second
		})
		w.send(c.name, "after, for "+c.name)
	}
	if got := one.answer(call).raw; !strings.Contains(got, "outcome unknown") {
		t.Errorf("a call that the kill cut off is answered %q", got)
	}
	for _, c := range both {
		c.sees("after, for " + c.name)
		c.tool("", "ab_reply", map[string]any{"message_id": first[c], "text": "a late answer"})
		if got := w.answer(5 * time.Second); got != c.name+", about "+c.name+": a late answer" {
			t.Errorf("%s has answered %q", c.name, got)
		}
	}
	if now, _ := w.backend(); now == pid || !alive(now) {
		t.Errorf("the backend is %d, and %d was killed", now, pid)
	}
	if got := w.answer(300 * time.Millisecond); got != "" {
		t.Errorf("the peer also got %q", got)
	}
	for i, c := range both {
		for _, text := range []string{"before, for ", "after, for "} {
			if mine, others := len(c.pushed(text+c.name)), len(c.pushed(text+both[1-i].name)); mine != 1 || others != 0 {
				t.Errorf("%s was shown %q %d times, and the other session's %d times", c.name, text, mine, others)
			}
		}
	}
}

func TestARenameAndAResetAreOneSessionsOwn(t *testing.T) {
	w := newWorld(t)
	one, two := w.sessions()
	first := w.send("#one@h", "to the old name")
	one.sees("to the old name")
	pid, _ := w.backend()
	one.tool("registered as #new@h", "ab_rename", map[string]any{"name": "new"})
	w.send("#one@h", "to nobody")
	w.send("#new@h", "to the new name")
	w.send("#two@h", "to the other")
	one.sees("to the new name")
	two.sees("to the other")
	for _, c := range []struct {
		*claude
		now string
	}{{one, "#new@h"}, {two, "#two@h"}} {
		c.tool(c.now, "ab_lock", map[string]any{"record": c.now, "name": "l", "ttl": "30s"})
		c.tool("", "ab_send", map[string]any{"to": "#peer@h", "topic": "t", "text": "x"})
		if got := w.answer(5 * time.Second); got != c.now+", t: x" {
			t.Errorf("%s has sent %q", c.now, got)
		}
	}
	one.tool("", "ab_reply", map[string]any{"message_id": first, "text": "answered"})
	if got := w.answer(5 * time.Second); got != "#new@h, about #one@h: answered" {
		t.Errorf("the message to the old name is answered %q", got)
	}
	if len(one.pushed("to nobody"))+len(two.pushed("to nobody")) != 0 {
		t.Error("a message to the old name was shown")
	}

	one.tool("reset", "ab_reset", map[string]any{"reason": "a new task"})
	until(t, "the reset is committed", func() bool { return len(one.launcherWas()) == 3 })
	if asked := one.launcherWas(); !strings.HasPrefix(asked[0], "/rename ") || !strings.HasPrefix(asked[1], "/reset ") || !strings.Contains(asked[1], "the proof of ") || strings.Contains(asked[1], w.secret["#new@h"]) || !strings.Contains(asked[2], "the-id") {
		t.Errorf("the launcher was asked %q", asked)
	}
	if asked := two.launcherWas(); len(asked) != 0 {
		t.Errorf("the other session's launcher was asked %q", asked)
	}
	if now, _ := w.backend(); now != pid || !alive(pid) {
		t.Errorf("the backend is %d, and was %d", now, pid)
	}
}

// A lock is its name's, so one that the session still waits for at a rename is not taken
// for the name that it leaves.
func TestAWaitForALockEndsAtARename(t *testing.T) {
	w := newWorld(t)
	c := w.session("#one@h")
	c.answer(c.hello())
	fmt.Fprintln(c.in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	_, err := w.owner.Lock(t.Context(), "#one@h", "gate", "60s", "0s")
	check(t, err)
	waits := c.calls("ab_lock", map[string]any{"record": "#one@h", "name": "gate", "ttl": "60s", "wait": "30s"})
	c.tool("#peer@h", "ab_ls", map[string]any{"all": true}) // the lock is asked for by now, or soon
	c.tool("registered as #new@h", "ab_rename", map[string]any{"name": "n"})
	if got := c.answer(waits); !strings.Contains(got.text(), "being renamed") || !strings.Contains(got.text(), "if it was, #one@h holds it until its ttl of 60s ends") {
		t.Errorf("the wait ended with %s", got.raw)
	}
	_, err = w.owner.ReleaseLock(t.Context(), "#one@h", "gate", false)
	check(t, err)
	time.Sleep(200 * time.Millisecond)
	if held, err := w.owner.LockHolders(t.Context(), "#one@h"); err != nil || strings.Contains(string(held), "gate") {
		t.Errorf("held: %s, %v", held, err)
	}
}

func TestANameThatIsReadElsewhereStopsTheToolsOfThatSessionAlone(t *testing.T) {
	w := newWorld(t)
	elsewhere := make(chan error, 1)
	reader := w.client("#one@h")
	go func() {
		_, err := reader.Consume(t.Context(), busclient.Read{Wait: 50 * time.Second})
		elsewhere <- err
	}()
	until(t, "somebody else reads #one@h", func() bool { readers, _ := w.inbox("#one@h"); return readers == 1 })
	one, two := w.sessions()
	until(t, "the tools of #one@h are refused", func() bool {
		l := one.answer(one.calls("ab_ls", nil))
		return l.Result.IsError && strings.Contains(l.text(), "#one@h is already read by another session")
	})
	two.lists("#two@h")
	w.send("#two@h", "to the other")
	two.sees("to the other")
	select {
	case err := <-elsewhere:
		t.Errorf("the first reader lost the name: %v", err)
	default:
	}
}

func TestAConnectorThatNamesNoPlaceWaitsInTheOldOne(t *testing.T) {
	old, err := link.DefaultPlace()
	check(t, err)
	for given, want := range map[link.Place]link.Place{{}: old, {Dir: "/a place"}: {Dir: "/a place"}} {
		if got, err := chosen(given); err != nil || got != want {
			t.Errorf("%v: %v, %v", given, got, err)
		}
	}
}

// beside is the same daemon and its names, for sessions that share a backend in
// another place, as those of another release do. When the test program is killed
// that backend leaves by itself, later than the first.
func (w *world) beside() *world {
	other := *w
	other.place, other.ended = link.Place{Dir: filepath.Join(w.root, "other")}, nil
	w.t.Cleanup(other.end)
	return &other
}

func (c *claude) starts() {
	c.w.t.Helper()
	c.answer(c.hello())
	fmt.Fprintln(c.in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
}

const (
	parentID = "11111111-2222-3333-4444-555555555555"
	otherID  = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
)

func TestATakeOverReachesASessionOnAnotherReleasesBackend(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("without /proc a connector cannot be told from another process, and is not signalled")
	}
	w := newWorld(t)
	old := w.session("#one@h", func(c *claude) { c.more, c.runtimeID = map[string]string{"AGENT_BUS_SESSION_ID": parentID}, parentID })
	old.starts()
	w.send("#one@h", "before")
	old.sees("before")
	taker := w.beside().session("#one@h", func(c *claude) {
		c.run, c.runtimeID = "run-2", otherID
		c.more = map[string]string{"AGENT_BUS_SESSION_ID": otherID, "AGENT_BUS_TAKEOVER": "1"}
	})
	taker.starts()
	until(t, "the old session's tools say that the name is gone", func() bool {
		l := old.answer(old.calls("ab_ls", nil))
		return l.Result.IsError && strings.Contains(l.text(), "taken over by another session")
	})
	w.send("#one@h", "after")
	taker.sees("after")
	if len(old.pushed("after")) > 0 {
		t.Error("the old session was shown it as well")
	}
	taker.lists("#one@h")
}
