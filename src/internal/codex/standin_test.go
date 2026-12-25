package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// The test's own program stands in for Codex: its App Server, its terminal
// program and, for the tests here, a session's bus tools. A trial by hand uses it
// too (go test -c -o codex). It does what Codex 0.180.0 did when it was asked:
//
//   - a conversation has bus tools of its own, which start with it and end with its
//     last watcher; without the launcher's setting only the first one's start;
//   - every client hears of a new conversation, of its state and of its end;
//   - a conversation without a message can be read by others, not opened, and is gone
//     when nobody watches it;
//   - it gets a name with its first message, from the beginning of that;
//   - its terminal program leaves the old conversation at /new and /resume, and not at
//     /fork.
//
// How turns begin and end is taken from Codex's description: no model was asked.
func TestMain(m *testing.M) {
	if len(os.Args) < 2 || strings.HasPrefix(os.Args[1], "-test.") {
		os.Exit(m.Run())
	}
	time.AfterFunc(10*time.Minute, func() { os.Exit(3) }) // also when nobody ends it
	switch os.Args[1] {
	case "--version":
		fmt.Println("codex-cli " + orElse(os.Getenv("STAND_IN_VERSION"), "0.180.0"))
	case "app-server":
		appServer(os.Args[2:])
	case "connector":
		connector()
	default:
		os.Exit(terminal(os.Args[1:]))
	}
}

func orElse(text, other string) string {
	if text == "" {
		return other
	}
	return text
}

// home is Codex's, where the conversations and what happened are written down.
func home() string { return orElse(os.Getenv("CODEX_HOME"), os.Getenv("HOME")+"/.codex") }

func note(kind string, data any) {
	text, _ := json.Marshal(map[string]any{"kind": kind, "data": data, "pid": os.Getpid()})
	f, err := os.OpenFile(filepath.Join(home(), "events"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	f.Write(append(text, '\n'))
}

// inline is an inline table of Codex's settings, in the form in which Serve writes it.
func inline(text string) (out map[string]any) {
	text = regexp.MustCompile(`"(\\.|[^"\\])*"|[A-Za-z0-9_-]+=|=`).ReplaceAllStringFunc(text, func(part string) string {
		switch {
		case part[0] == '"':
			return part
		case part == "=":
			return ":"
		}
		return `"` + strings.TrimSuffix(part, "=") + `":`
	})
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		panic(fmt.Sprintf("no such table: %s: %v", text, err))
	}
	return out
}

type server struct {
	mu      sync.Mutex
	delay   time.Duration
	lazy    bool // tools whose list is known start at the first call
	known   bool
	tools   map[string]any
	all     []*conversation // the oldest first
	clients map[*client]bool
	last    int
}

type conversation struct {
	ID, Cwd, Name, Parent string
	Preview               string // the first message
	Ephemeral             bool
	Turns                 []turn // empty: it is not saved
	Said                  []said

	loaded   bool
	watchers map[*client]bool
	active   string // the turn that runs
	kind     string // of that turn
	asks     string // what it waits for: the person's Approval or UserInput
	stdin    io.Closer
	call     func(method string, params any) any // of its bus tools
}

type said struct{ Client, Text string }

type client struct {
	ws    *websocket.Conn
	name  string
	deaf  []string
	ready bool
}

type fault struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type sent struct {
	ID     *int
	Method string
	Params struct {
		ThreadID, Cwd, Name, TurnID, ExpectedTurnID, ClientUserMessageID, ParentThreadID string
		Ephemeral                                                                        bool
		Input                                                                            []struct{ Text string }
		Capabilities                                                                     struct{ OptOutNotificationMethods []string }
	}
}

func appServer(args []string) {
	s := &server{delay: 30 * time.Minute, lazy: true, clients: map[*client]bool{}}
	socket := ""
	for i := 0; i+1 < len(args); i += 2 {
		name, value, _ := strings.Cut(args[i+1], "=")
		switch {
		case args[i] == "--listen":
			socket = strings.TrimPrefix(args[i+1], "unix://")
		case args[i] != "-c":
			panic("no such argument: " + args[i])
		case name == "thread_unload_delay_secs":
			s.delay, _ = time.ParseDuration(value + "s")
		case name == "features.mcp_lazy_stdio_startup":
			s.lazy = value == "true"
		case name == "mcp_servers.agent-bus":
			s.tools = inline(value)
		}
	}
	if text, err := os.ReadFile(filepath.Join(home(), "conversations")); err == nil {
		json.Unmarshal(text, &s.all)
	}
	note("server", args)
	note("server has", map[string]string{"AGENT_BUS_SESSION_FILE": os.Getenv("AGENT_BUS_SESSION_FILE"), "NO_PROXY": os.Getenv("NO_PROXY")})
	l, err := net.Listen("unix", socket)
	if err != nil {
		panic(err)
	}
	panic(http.Serve(l, websocket.Server{Handler: s.serve})) // no Handshake: any Origin will do, as on Codex's socket
}

func (s *server) serve(ws *websocket.Conn) {
	c := &client{ws: ws}
	s.mu.Lock()
	s.clients[c] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.clients, c)
		for _, t := range s.all {
			if t.watchers[c] {
				delete(t.watchers, c)
				s.left(t)
			}
		}
	}()
	for d := json.NewDecoder(ws); ; {
		var m sent
		if d.Decode(&m) != nil {
			return
		}
		s.mu.Lock()
		result, no, then := s.answer(c, m)
		switch {
		case m.ID == nil:
		case no != nil:
			send(c, map[string]any{"error": no, "id": *m.ID})
		default:
			send(c, map[string]any{"id": *m.ID, "result": result})
		}
		if then != nil {
			then()
		}
		s.mu.Unlock()
	}
}

func send(c *client, message any) {
	text, _ := json.Marshal(message)
	c.ws.Write(text)
}

// tell is for the watchers of t, or for everybody.
func (s *server) tell(t *conversation, all bool, method string, params map[string]any) {
	params["threadId"] = t.ID
	for c := range s.clients {
		if c.ready && (all || t.watchers[c]) && !slices.Contains(c.deaf, method) {
			send(c, map[string]any{"method": method, "params": params, "emittedAtMs": 1})
		}
	}
}

func (t *conversation) status() map[string]any {
	switch {
	case !t.loaded:
		return map[string]any{"type": "notLoaded"}
	case t.active != "":
		flags := []string{}
		if t.asks != "" {
			flags = append(flags, "waitingOn"+t.asks)
		}
		return map[string]any{"type": "active", "activeFlags": flags}
	}
	return map[string]any{"type": "idle"}
}

func (t *conversation) shown() map[string]any {
	null := func(text string) any {
		if text == "" {
			return nil
		}
		return text
	}
	return map[string]any{"id": t.ID, "cwd": t.Cwd, "name": null(t.Name), "preview": t.Preview, "parentThreadId": null(t.Parent), "ephemeral": t.Ephemeral, "status": t.status(), "turns": []any{}}
}

func (s *server) save() {
	saved := slices.DeleteFunc(slices.Clone(s.all), func(t *conversation) bool { return len(t.Turns) == 0 })
	text, _ := json.Marshal(saved)
	if err := os.WriteFile(filepath.Join(home(), "conversations"), text, 0o600); err != nil {
		panic(err)
	}
}

func (s *server) answer(c *client, m sent) (result any, no *fault, then func()) {
	if m.Method == "initialized" {
		c.ready = true
		return nil, nil, nil
	}
	if m.Method == "initialize" {
		c.deaf = m.Params.Capabilities.OptOutNotificationMethods
		return map[string]any{"userAgent": "agent-bus/0.180.0 (stand-in)"}, nil, nil
	}
	refuse := func(why string, args ...any) (any, *fault, func()) {
		return nil, &fault{Code: -32600, Message: fmt.Sprintf(why, args...)}, nil
	}
	if !c.ready {
		return refuse("Not initialized")
	}
	p := m.Params
	var t *conversation
	if i := slices.IndexFunc(s.all, func(t *conversation) bool { return t.ID == p.ThreadID }); i >= 0 {
		t = s.all[i]
	}
	note("asked", strings.TrimSpace(m.Method+" "+p.ThreadID))
	if text, err := os.ReadFile(filepath.Join(home(), "refuse")); err == nil && strings.HasPrefix(string(text), m.Method+" ") {
		var f fault // what a test wants to hear
		if json.Unmarshal(text[len(m.Method)+1:], &f) != nil {
			os.Exit(1) // or that the server dies
		}
		return nil, &f, nil
	}
	switch m.Method {
	case "thread/start":
		s.last++
		t = &conversation{ID: fmt.Sprintf("01a2aba3-%04d-7000-8000-%012d", s.last, time.Now().UnixMicro()%1e12), Cwd: p.Cwd, Parent: p.ParentThreadID, Ephemeral: p.Ephemeral}
		s.all = append(s.all, t)
		s.load(t, c)
		return map[string]any{"thread": t.shown()}, nil, func() { s.tell(t, true, "thread/started", map[string]any{"thread": t.shown()}) }
	case "thread/fork":
		if t == nil || len(t.Turns) == 0 {
			return refuse("no rollout found for thread id %s", p.ThreadID)
		}
		s.last++
		t = &conversation{ID: fmt.Sprintf("01a2abaf-%04d-7000-8000-%012d", s.last, time.Now().UnixMicro()%1e12), Cwd: t.Cwd, Name: t.Name, Preview: t.Preview, Turns: slices.Clone(t.Turns)}
		s.all = append(s.all, t)
		s.load(t, c)
		s.save()
		return map[string]any{"thread": t.shown()}, nil, func() { s.tell(t, true, "thread/started", map[string]any{"thread": t.shown()}) }
	case "config/mcpServer/reload":
		for _, t := range s.all {
			if t.loaded && t.stdin == nil {
				s.begin(t)
			}
		}
		return map[string]any{}, nil, nil
	case "thread/loaded/list":
		ids := []string{}
		for _, t := range s.all {
			if t.loaded {
				ids = append(ids, t.ID)
			}
		}
		return map[string]any{"data": ids}, nil, nil
	case "thread/list":
		list := []any{}
		for _, t := range slices.Backward(s.all) {
			if len(t.Turns) > 0 && t.Cwd == p.Cwd {
				list = append(list, t.shown())
			}
		}
		return map[string]any{"data": list}, nil, nil
	case "thread/resume":
		if t == nil || len(t.Turns) == 0 {
			return refuse("no rollout found for thread id %s", p.ThreadID)
		}
		if _, err := os.Stat(filepath.Join(home(), "writer")); err == nil {
			return refuse("thread %s already has an active writer", t.ID)
		}
		was := t.loaded
		s.load(t, c)
		return map[string]any{"thread": t.shown()}, nil, func() {
			if !was {
				s.tell(t, true, "thread/status/changed", map[string]any{"status": t.status()})
			}
		}
	}
	if t == nil {
		return refuse("thread not found: %s", p.ThreadID)
	}
	switch m.Method {
	case "thread/read":
		return map[string]any{"thread": t.shown()}, nil, nil
	case "thread/name/set":
		if p.Name == "" {
			return refuse("thread name must not be empty")
		}
		t.Name = p.Name
		s.save()
		return map[string]any{}, nil, nil
	case "thread/turns/list":
		if len(t.Turns) == 0 {
			return refuse("thread %s is not materialized yet; thread/turns/list is unavailable before first user message", t.ID)
		}
		list := []turn{}
		for _, one := range slices.Backward(t.Turns) {
			list = append(list, one)
		}
		return map[string]any{"data": list[:min(len(list), 5)]}, nil, nil
	case "thread/unsubscribe":
		switch {
		case !t.loaded:
			return map[string]any{"status": "notLoaded"}, nil, nil
		case !t.watchers[c]:
			return map[string]any{"status": "notSubscribed"}, nil, nil
		}
		delete(t.watchers, c)
		return map[string]any{"status": "unsubscribed"}, nil, func() { s.left(t) }
	case "turn/interrupt":
		if t.active == "" || t.active != p.TurnID {
			return refuse("no active turn to interrupt")
		}
		return map[string]any{}, nil, func() { s.end(t, p.TurnID, "interrupted") }
	}
	if !t.loaded {
		return refuse("thread not found: %s", p.ThreadID)
	}
	text := p.Input[0].Text
	switch m.Method {
	case "turn/steer":
		switch {
		case t.active == "":
			return refuse("no active turn to steer")
		case t.active != p.ExpectedTurnID:
			return refuse("expected active turn id `%s` but found `%s`", p.ExpectedTurnID, t.active)
		case t.kind == "compact":
			return nil, &fault{Code: -32600, Message: "cannot steer a compact turn", Data: map[string]any{"codexErrorInfo": map[string]any{"activeTurnNotSteerable": map[string]any{"turnKind": "compact"}}}}, nil
		}
		s.hear(t, p.ClientUserMessageID, text)
		id := t.active
		switch text {
		case "enough":
			then = func() { s.end(t, id, "completed") }
		case "yes":
			then = func() { s.asks(t, "") }
		}
		return map[string]any{"turnId": id}, nil, then
	case "turn/start":
		if t.active != "" { // Codex may take it; the launcher must not count on that
			return refuse("a turn is running")
		}
		s.last++
		id := fmt.Sprintf("turn-%d-%d", os.Getpid(), s.last)
		t.active, t.kind, _ = strings.Cut(id+" "+text, " ")
		t.kind, _, _ = strings.Cut(t.kind, " ")
		t.Turns = append(t.Turns, turn{ID: id, Status: "inProgress"})
		s.hear(t, p.ClientUserMessageID, text)
		return map[string]any{"turn": turn{ID: id, Status: "inProgress"}}, nil, func() {
			s.tell(t, true, "thread/status/changed", map[string]any{"status": t.status()})
			s.tell(t, false, "turn/started", map[string]any{"turn": turn{ID: id, Status: "inProgress"}})
			go s.work(t, id, t.kind, text)
		}
	}
	return refuse("Invalid request: unknown variant `%s`", m.Method)
}

// hear puts what somebody said into the conversation.
func (s *server) hear(t *conversation, client, text string) {
	if t.Said = append(t.Said, said{client, text}); t.Preview == "" {
		t.Preview = text
		if words := []rune(strings.Join(strings.Fields(text), " ")); len(words) > 58 {
			t.Name = string(words[:58]) + "…"
		} else {
			t.Name = string(words)
		}
	}
	note("said", map[string]string{"to": t.ID, "client": client, "text": text})
	s.save()
}

// asks has the running turn wait for something of the person's, or go on.
func (s *server) asks(t *conversation, what string) {
	t.asks = what
	s.tell(t, true, "thread/status/changed", map[string]any{"status": t.status()})
}

// work is a turn. The first word says what it does: "hold" waits to be stopped, or
// to hear "enough", "ask" waits for an approval first and "choose" for an answer, a
// "yes" in both, "answer" says the rest, in several answers where it has a "|",
// "compact" takes nothing and ends after a second, "call" uses a bus tool.
func (s *server) work(t *conversation, id, kind, text string) {
	switch kind {
	case "hold":
		return
	case "ask", "choose":
		s.mu.Lock()
		defer s.mu.Unlock()
		s.asks(t, map[string]string{"ask": "Approval", "choose": "UserInput"}[kind])
		return
	case "answer":
		s.mu.Lock()
		for one := range strings.SplitSeq(strings.TrimPrefix(text, "answer "), "|") {
			s.tell(t, false, "item/completed", map[string]any{"turnId": id, "item": map[string]string{"type": "agentMessage", "text": one}})
		}
		s.mu.Unlock()
	case "compact":
		time.Sleep(time.Second)
	case "call":
		_, rest, _ := strings.Cut(text, " ")
		name, args, _ := strings.Cut(rest, " ")
		s.mu.Lock()
		call := t.call
		s.mu.Unlock()
		if call == nil {
			note("called", "this conversation has no bus tools")
			break
		}
		note("called", call("tools/call", map[string]any{"name": name, "arguments": json.RawMessage(orElse(args, "{}"))}))
	default:
		time.Sleep(20 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.end(t, id, "completed")
}

func (s *server) end(t *conversation, id, status string) {
	if t.active != id {
		return
	}
	t.active, t.asks = "", ""
	t.Turns[len(t.Turns)-1].Status = status
	s.save()
	s.tell(t, false, "turn/completed", map[string]any{"turn": turn{ID: id, Status: status}})
	s.tell(t, true, "thread/status/changed", map[string]any{"status": t.status()})
	s.left(t)
}

func (s *server) load(t *conversation, c *client) {
	if t.watchers == nil {
		t.watchers = map[*client]bool{}
	}
	t.watchers[c] = true
	if t.loaded {
		return
	}
	t.loaded = true
	if s.tools != nil && !(s.lazy && s.known) {
		s.known = true
		s.begin(t)
	}
}

// left ends a conversation that nobody watches, when it is at rest.
func (s *server) left(t *conversation) {
	if !t.loaded || len(t.watchers) > 0 || t.active != "" {
		return
	}
	time.AfterFunc(s.delay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !t.loaded || len(t.watchers) > 0 || t.active != "" {
			return
		}
		t.loaded, t.call = false, nil
		if t.stdin != nil {
			t.stdin.Close()
			t.stdin = nil
		}
		note("closed", t.ID)
		s.tell(t, true, "thread/status/changed", map[string]any{"status": t.status()})
		s.tell(t, true, "thread/closed", map[string]any{})
		if len(t.Turns) == 0 {
			s.all = slices.DeleteFunc(s.all, func(other *conversation) bool { return other == t })
		}
	})
}

// passed is all that Codex gives a tool server of its environment. AB_TEST_BUS is
// for the tests' guard.
var passed = strings.Fields("HOME LOGNAME PATH SHELL USER LANG LC_ALL TERM TMPDIR TZ AB_TEST_BUS")

func (s *server) begin(t *conversation) {
	cmd := exec.Command(s.tools["command"].(string))
	for _, arg := range s.tools["args"].([]any) {
		cmd.Args = append(cmd.Args, arg.(string))
	}
	for _, name := range passed {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	more, _ := s.tools["env"].(map[string]any)
	for name, value := range more {
		cmd.Env = append(cmd.Env, name+"="+value.(string))
	}
	cmd.Stderr = os.Stderr
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	note("tools", map[string]any{"of": t.ID, "pid": cmd.Process.Pid})
	t.stdin = stdin
	var one sync.Mutex
	last, lines := 0, bufio.NewScanner(stdout)
	lines.Buffer(nil, 16<<20)
	call := func(method string, params any) any {
		one.Lock()
		defer one.Unlock()
		last++
		text, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": last, "method": method, "params": params})
		stdin.Write(append(text, '\n'))
		for lines.Scan() {
			var a struct {
				ID            int
				Result, Error any
			}
			if json.Unmarshal(lines.Bytes(), &a) == nil && a.ID == last {
				if a.Error != nil {
					return a.Error
				}
				return a.Result
			}
		}
		return "the bus tools have ended"
	}
	go func() {
		hello := call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "codex-mcp-client", "version": "0.180.0"}})
		stdin.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n"))
		note("greeted", map[string]any{"of": t.ID, "says": hello})
		s.mu.Lock()
		if t.loaded {
			t.call = call
		}
		s.mu.Unlock()
	}()
	go func() {
		cmd.Process.Wait()
		note("tools ended", map[string]any{"of": t.ID, "pid": cmd.Process.Pid})
		s.mu.Lock()
		if t.stdin == stdin {
			t.stdin, t.call = nil, nil
		}
		s.mu.Unlock()
	}()
}

// connector is as much of a session's bus tools as the server needs.
func connector() {
	for in := bufio.NewScanner(os.Stdin); in.Scan(); {
		var m struct{ ID *int }
		if json.Unmarshal(in.Bytes(), &m) == nil && m.ID != nil {
			fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{}}`+"\n", *m.ID)
		}
	}
}

// terminal is the terminal program. The file "keys" is what the person does in it,
// a list on each line: say something, go to another conversation by /new, /fork or
// /resume, break the connection for some milliseconds, quit with a code.
func terminal(args []string) int {
	value := func(name string) string {
		if i := slices.Index(args, name); i >= 0 {
			return args[i+1]
		}
		return ""
	}
	socket, dir, id := strings.TrimPrefix(value("--remote"), "unix://"), value("-C"), value("resume")
	ours := map[string]bool{}
	for _, set := range os.Environ() {
		if name, _, _ := strings.Cut(set, "="); strings.HasPrefix(name, "AGENT_BUS_") {
			ours[name] = true
		}
	}
	note("terminal", map[string]any{"args": args, "env": slices.Sorted(maps.Keys(ours))})
	var c *Client
	var mu sync.Mutex
	active := ""
	open := func() error {
		var err error
		if c, err = Dial(context.Background(), socket, func(method string, params json.RawMessage) {
			var p struct{ Turn turn }
			json.Unmarshal(params, &p)
			mu.Lock()
			defer mu.Unlock()
			switch method {
			case "turn/started":
				active = p.Turn.ID
			case "turn/completed":
				active = ""
			}
		}); err != nil {
			return err
		}
		method, params := "thread/start", map[string]any{"cwd": dir}
		if id != "" {
			method, params = "thread/resume", map[string]any{"threadId": id}
		}
		is, err := get[struct{ Thread thread }](context.Background(), c, askWait, method, params)
		if err == nil {
			id = is.Thread.ID
			note("open", id)
		}
		return err
	}
	if err := open(); err != nil {
		note("not opened", err.Error())
		fmt.Println(err)
		return 1
	}
	fmt.Println("the stand-in for Codex, in", id)
	if i := slices.Index(args, "--"); i >= 0 {
		say(c, id, "", args[i+1])
	}
	before, _ := os.ReadFile(filepath.Join(home(), "keys"))
	for seen := strings.Count(string(before), "\n"); ; time.Sleep(20 * time.Millisecond) {
		text, _ := os.ReadFile(filepath.Join(home(), "keys"))
		for _, line := range strings.SplitAfter(string(text), "\n")[min(seen, strings.Count(string(text), "\n")):] {
			if !strings.HasSuffix(line, "\n") {
				break
			}
			seen++
			var key []any
			json.Unmarshal([]byte(line), &key)
			switch key[0] {
			case "say":
				mu.Lock()
				turn := active
				mu.Unlock()
				say(c, id, turn, key[1].(string))
			case "name":
				c.ask(context.Background(), askWait, "thread/name/set", map[string]any{"threadId": id, "name": key[1]}, nil)
			case "/new", "/fork", "/resume":
				method, params := "thread/start", map[string]any{"cwd": dir}
				if key[0] == "/fork" {
					method, params = "thread/fork", map[string]any{"threadId": id}
				} else if key[0] == "/resume" {
					method, params = "thread/resume", map[string]any{"threadId": key[1]}
				}
				is, err := get[struct{ Thread thread }](context.Background(), c, askWait, method, params)
				if err != nil {
					note("not opened", err.Error())
					break
				}
				if key[0] != "/fork" {
					c.ask(context.Background(), askWait, "thread/unsubscribe", map[string]any{"threadId": id}, nil)
				}
				id = is.Thread.ID
				note("open", id)
			case "break":
				c.Close()
				time.Sleep(time.Duration(key[1].(float64)) * time.Millisecond)
				if err := open(); err != nil {
					note("not opened", err.Error())
					id = ""
					open()
				}
			case "quit":
				return int(key[1].(float64))
			}
		}
	}
}

func say(c *Client, id, turn, text string) {
	method, params := "turn/start", map[string]any{"threadId": id, "input": []any{map[string]any{"type": "text", "text": text}}}
	if turn != "" {
		method, params["expectedTurnId"] = "turn/steer", turn
	}
	if err := c.ask(context.Background(), askWait, method, params, nil); err != nil {
		note("not said", err.Error())
	}
}
