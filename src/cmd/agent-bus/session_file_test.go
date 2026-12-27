package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/busclient"
)

// A test run from a launcher session's shell would otherwise hand every CLI it
// starts that session's identity and bus, whatever address the test set.
func init() {
	api.BlockHostSocketsForTests()
	if os.Getenv("AB_SESSION_FILE_FIXTURE") != "1" {
		os.Unsetenv("AGENT_BUS_SESSION_FILE")
	}
}

// testHome marks a process that a test of this run started: it has the home that its test gives it.
const testHome = "AB_CLI_TEST_HOME"

// TestMain gives the whole run, and every CLI that a test starts with this environment, a home of its own: a CLI keeps
// locks, logs and work folders there. A run that panics or is timed out leaves its ab-home-* folder behind.
func TestMain(m *testing.M) {
	if os.Getenv(testHome) != "" || os.Getenv("AB_SESSION_FILE_FIXTURE") == "1" || os.Getenv("AB_CLI_FLAG_HELPER") == "1" {
		os.Exit(m.Run())
	}
	// The Go tool that some tests run keeps its caches.
	kept, err := exec.Command("go", "env", "GOCACHE", "GOPATH", "GOMODCACHE").Output()
	if err != nil {
		panic(err)
	}
	for i, value := range strings.Split(strings.TrimSpace(string(kept)), "\n") {
		os.Setenv([]string{"GOCACHE", "GOPATH", "GOMODCACHE"}[i], value)
	}
	home, err := os.MkdirTemp("", "ab-home-")
	if err != nil {
		panic(err)
	}
	os.Setenv(testHome, home)
	os.Setenv("HOME", home)
	for key, dir := range map[string]string{"XDG_STATE_HOME": ".local/state", "XDG_CACHE_HOME": ".cache", "XDG_CONFIG_HOME": ".config", "XDG_RUNTIME_DIR": "run"} {
		os.Setenv(key, filepath.Join(home, dir))
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// `agent-bus run` keeps its state in the home, here the run's own and never the person's.
func TestNoStateGoesToThePersonsHome(t *testing.T) {
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "{}", http.StatusForbidden) }))
	defer server.Close()
	name := fmt.Sprintf("#home-probe-%d@h", os.Getpid())
	out, _ := cliRun(t, map[string]string{"AGENT_BUS_ADDR": server.URL, "AGENT_BUS_TOKEN": "t"}, "run", name, "--", "true")
	places := []string{os.Getenv("XDG_STATE_HOME"), filepath.Join(account.HomeDir, ".local/state")}
	for i, place := range places {
		found, _ := filepath.Glob(filepath.Join(place, "agent-bus", "*", name+"*"))
		if i == 0 && len(found) == 0 {
			t.Errorf("the run left nothing in %s, so this test shows nothing: %s", place, out)
		}
		if i == 1 && len(found) > 0 {
			t.Errorf("the person's home has %v", found)
			for _, path := range found {
				os.Remove(path)
			}
		}
	}
}

// The real CLI entry point, run in a child so os.Exit and the environment are its own.
func TestSessionFileMainFixture(t *testing.T) {
	if os.Getenv("AB_SESSION_FILE_FIXTURE") != "1" {
		return
	}
	os.Args = []string{"agent-bus", "status"}
	if args := os.Getenv("AB_SESSION_FILE_ARGS"); args != "" {
		os.Args = append([]string{"agent-bus"}, strings.Split(args, "\x1f")...)
	}
	main()
}

type seenTokens struct {
	sync.Mutex
	tokens []string
}

// sessionFileRun writes file (when given) with $SERVER as the fixture's address,
// then runs `agent-bus status` with env, whose AGENT_BUS_ADDR is $SERVER
// unless env gives it; an empty value leaves it unset.
func sessionFileRun(t *testing.T, path string, file map[string]string, env map[string]string) (*seenTokens, string, error) {
	t.Helper()
	seen := &seenTokens{}
	server := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Lock()
		seen.tokens = append(seen.tokens, r.Header.Get("X-Agent-Bus-Token"))
		seen.Unlock()
		w.Write([]byte(`{"you":"whoever"}`))
	}))
	t.Cleanup(server.Close)
	if file != nil {
		for k, v := range file {
			file[k] = strings.ReplaceAll(v, "$SERVER", server.URL)
		}
		data, _ := json.Marshal(file)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSessionFileMainFixture$")
	// Never this shell's own bus identity: only what the case sets.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "AGENT_BUS_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "AB_SESSION_FILE_FIXTURE=1")
	if _, given := env["AGENT_BUS_ADDR"]; !given {
		cmd.Env = append(cmd.Env, "AGENT_BUS_ADDR="+server.URL)
	}
	for k, v := range env {
		if v != "" {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	out, err := cmd.CombinedOutput()
	return seen, string(out), err
}

// J1: a launcher rewrites its session file on a rename; the environment its
// runtime started with still names the old identity.
func TestCLITakesItsIdentityFromTheSessionFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "bus-env.json")
	seen, out, err := sessionFileRun(t, file,
		map[string]string{"AGENT_BUS_NAME": "#claude/renamed@h", "AGENT_BUS_TOKEN": "token-after-rename", "AGENT_BUS_ADDR": "$SERVER"},
		map[string]string{"AGENT_BUS_SESSION_FILE": file, "AGENT_BUS_TOKEN": "token-before-rename", "AGENT_BUS_NAME": "#claude/old@h"})
	if err != nil {
		t.Fatalf("status failed: %v\n%s", err, out)
	}
	seen.Lock()
	defer seen.Unlock()
	if len(seen.tokens) == 0 {
		t.Fatalf("no request reached the server:\n%s", out)
	}
	for _, token := range seen.tokens {
		if token != "token-after-rename" {
			t.Fatalf("the CLI sent %q, not the session file's token; all: %q", token, seen.tokens)
		}
	}
}

// The page's two commands for acting outside the session, which no refusal
// prints, run in a shell exactly as written there, in the environment that was
// refused: the first sends no token, the second only the other bus's, and
// neither ever the session's.
func TestThePagesCommandsForActingOutsideWork(t *testing.T) {
	// A short path without symlinks, for BSD's sun_path limit.
	base, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(base, "ab-hint-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "user-x.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	own, other := &seenTokens{}, &seenTokens{}
	serve := func(seen *seenTokens) *httptest.Server {
		s := httptest.NewUnstartedServer(counting(seen))
		t.Cleanup(s.Close)
		return s
	}
	ownBus, otherBus := serve(own), serve(other)
	ownBus.Listener.Close()
	ownBus.Listener = listener
	ownBus.Start()
	otherBus.Start()
	// `agent-bus` in that shell is the real entry point.
	cli := fmt.Sprintf("#!/bin/sh\na=\nfor x; do a=\"$a${a:+$(printf '\\037')}$x\"; done\nAB_SESSION_FILE_FIXTURE=1 AB_SESSION_FILE_ARGS=\"$a\" exec '%s' '-test.run=^TestSessionFileMainFixture$'\n", os.Args[0])
	if err := os.WriteFile(filepath.Join(dir, "agent-bus"), []byte(cli), 0o700); err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile("../../../docs/06-launchers.md")
	if err != nil {
		t.Fatal(err)
	}
	garbled := filepath.Join(dir, "garbled.json")
	if err := os.WriteFile(garbled, []byte("no session"), 0o600); err != nil {
		t.Fatal(err)
	}
	session := writeSession(t, map[string]string{"AGENT_BUS_ADDR": socket, "AGENT_BUS_TOKEN": "session-token"})
	for _, c := range []struct{ why, file, args string }{
		{"no file", filepath.Join(dir, "gone.json"), "status"},
		{"not a session file", garbled, "status"},
		{"another bus", session, "--addr=" + otherBus.URL + " status"},
	} {
		shell := func(command string) (string, error) {
			cmd := exec.Command("/bin/sh", "-c", command)
			for _, kv := range os.Environ() {
				if !strings.HasPrefix(kv, "AGENT_BUS_") && !strings.HasPrefix(kv, "PATH=") {
					cmd.Env = append(cmd.Env, kv)
				}
			}
			cmd.Env = append(cmd.Env, "PATH="+dir+":"+os.Getenv("PATH"), "AGENT_BUS_SESSION_FILE="+c.file, "AGENT_BUS_ADDR="+socket, "AGENT_BUS_TOKEN=session-token")
			out, err := cmd.CombinedOutput()
			return string(out), err
		}
		out, err := shell("agent-bus " + c.args)
		if err == nil {
			t.Errorf("%s: not refused:\n%s", c.why, out)
			continue
		}
		printsNoWayOut(t, out)
		noneSent(t, map[string]*seenTokens{"the session's bus": own, "the other bus": other})
		fill := strings.NewReplacer("<its token>", "other-token", "<bus>", otherBus.URL, "…", "status")
		for _, want := range []struct {
			label   string
			at, not *seenTokens
			token   string
		}{{"as your User", own, other, ""}, {"on another bus", other, own, "other-token"}} {
			written := regexp.MustCompile("(?m)^- For a one-off call " + want.label + ": `([^`]*…)`").FindSubmatch(page)
			if written == nil {
				t.Fatalf("no command for a call %s on the page", want.label)
			}
			command := fill.Replace(string(written[1]))
			if regexp.MustCompile(`env .*token`).MatchString(command) {
				t.Errorf("%s: the token is an argument: %s", c.why, command)
			}
			if out, err := shell(command); err != nil {
				t.Errorf("%s: %s: %v\n%s", c.why, command, err, out)
			}
			if got := want.at.take(); len(got) == 0 || slices.ContainsFunc(got, func(token string) bool { return token != want.token }) {
				t.Errorf("%s: %s: its bus saw the tokens %q, want %q alone", c.why, command, got, want.token)
			}
			if got := want.not.take(); len(got) != 0 {
				t.Errorf("%s: %s: it reached the wrong bus with %q", c.why, command, got)
			}
		}
	}
}

// take gives the tokens seen since the last take.
func (s *seenTokens) take() []string {
	s.Lock()
	defer s.Unlock()
	seen := s.tokens
	s.tokens = nil
	return seen
}

func TestASetSessionFileThatCannotBeReadRefusesLoudly(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone.json")
	seen, out, err := sessionFileRun(t, missing, nil, map[string]string{"AGENT_BUS_SESSION_FILE": missing, "AGENT_BUS_TOKEN": "token-before-rename"})
	if err == nil {
		t.Fatalf("a missing session file was not refused:\n%s", out)
	}
	if !strings.HasPrefix(out, "AGENT_BUS_SESSION_FILE: ") || !strings.Contains(out, missing) || !strings.HasSuffix(out, "; the launcher session may have ended. Nothing was sent.\n"+askedToTell) {
		t.Fatalf("the refusal does not name the variable and the file, and whom to tell:\n%s", out)
	}
	printsNoWayOut(t, out)
	seen.Lock()
	defer seen.Unlock()
	if len(seen.tokens) != 0 {
		t.Fatalf("the CLI still called the bus with the environment's identity: %q", seen.tokens)
	}
}

// A session file without an address is a session on the local socket: with
// only a token in the file and no address named, the CLI finds its bus as if
// no address were set (here a socket under XDG_RUNTIME_DIR), and the
// environment's stale pin and name are never used.
func TestASessionFileWithoutAnAddressFindsTheLocalSocket(t *testing.T) {
	// A test's umask is process-wide. Keep it through fixture creation
	// in this serial test and restore it before starting the child.
	previous := syscall.Umask(0o002)
	defer syscall.Umask(previous)
	// Keep the socket path within BSD's shorter sun_path limit and avoid
	// symlinked ancestors such as /tmp on macOS.
	base, err := filepath.EvalSymlinks("/tmp")
	if err != nil {
		t.Fatal(err)
	}
	temp, err := os.MkdirTemp(base, "ab-session-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(temp) })
	runtime := filepath.Join(temp, "xdg")
	if err := os.Mkdir(runtime, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(runtime, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(runtime, "agent-bus"), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", filepath.Join(runtime, "agent-bus", "bus.sock"))
	if err != nil {
		t.Fatal(err)
	}
	syscall.Umask(previous)
	found := &seenTokens{}
	local := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/identity" {
			io.WriteString(w, `{"protocol":1,"protocol_min":1}`)
			return
		}
		found.Lock()
		found.tokens = append(found.tokens, r.Header.Get("X-Agent-Bus-Token"))
		found.Unlock()
		w.Write([]byte(`{"you":"whoever"}`))
	}))
	local.Listener = listener
	local.Start()
	defer local.Close()
	file := filepath.Join(t.TempDir(), "bus-env.json")
	_, out, err := sessionFileRun(t, file,
		map[string]string{"AGENT_BUS_TOKEN": "token-after-rename"},
		map[string]string{"AGENT_BUS_SESSION_FILE": file, "XDG_RUNTIME_DIR": runtime, "AGENT_BUS_ADDR": "",
			"AGENT_BUS_TLS_FINGERPRINT": "sha256:stale", "AGENT_BUS_NAME": "#claude/old@h"})
	if err != nil {
		t.Fatalf("the private XDG fixture must be selected under umask 002: %v\n%s", err, out)
	}
	found.Lock()
	defer found.Unlock()
	if len(found.tokens) != 1 || found.tokens[0] != "token-after-rename" {
		t.Fatalf("the discovered bus saw %q, want the file's token once", found.tokens)
	}
}

// TestASessionFileLeavesNoKeyItLacks: the Unix-socket case above cannot see
// the pin, which only an https address reads, so assert the environment. The
// address is unset on both sides, as in a session on the local socket.
func TestASessionFileLeavesNoKeyItLacks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bus-env.json")
	if err := os.WriteFile(path, []byte(`{"AGENT_BUS_TOKEN":"file-token"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_BUS_SESSION_FILE", path)
	for _, key := range sessionKeys {
		t.Setenv(key, "stale-"+key)
	}
	os.Unsetenv("AGENT_BUS_ADDR")
	if err := loadSessionFile(); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("AGENT_BUS_TOKEN"); got != "file-token" {
		t.Errorf("AGENT_BUS_TOKEN=%q, want the file's", got)
	}
	for _, key := range []string{"AGENT_BUS_NAME", "AGENT_BUS_ADDR", "AGENT_BUS_TLS_FINGERPRINT"} {
		if v, ok := os.LookupEnv(key); ok {
			t.Errorf("%s=%q survived a session file without it", key, v)
		}
	}
}

// TestHelpAnswersBeforeAnUnreadableSessionFile: help that needs no bus answers
// even when the session has ended; help that asks an agent still refuses.
func TestHelpAnswersBeforeAnUnreadableSessionFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "ended", "bus-env.json")
	cases := []struct {
		args   []string
		answer bool
	}{
		{[]string{"--help"}, true},
		{[]string{"help"}, true},
		{[]string{"help", "send"}, true},
		{[]string{"help", "--no-color", "send"}, true},
		{[]string{"send", "--help"}, true},
		{[]string{"help", "#debug"}, false},
		{[]string{"status"}, false},
	}
	for _, c := range cases {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSessionFileMainFixture$")
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "AGENT_BUS_") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		cmd.Env = append(cmd.Env, "AB_SESSION_FILE_FIXTURE=1", "AGENT_BUS_SESSION_FILE="+missing,
			"AB_SESSION_FILE_ARGS="+strings.Join(c.args, "\x1f"))
		out, err := cmd.CombinedOutput()
		refused := strings.Contains(string(out), "AGENT_BUS_SESSION_FILE:")
		if c.answer && (err != nil || refused || !strings.Contains(string(out), "USAGE")) {
			t.Errorf("%q: want help, got err=%v\n%s", c.args, err, out)
		}
		if !c.answer && (err == nil || !refused) {
			t.Errorf("%q: want the session-file refusal, got err=%v\n%s", c.args, err, out)
		}
	}
}

// countingServer answers as a bus and counts every request it is sent, the
// /identity probe included, by the token each carried.
func countingServer(t *testing.T) (*httptest.Server, *seenTokens) {
	t.Helper()
	seen := &seenTokens{}
	server := httptest.NewServer(counting(seen))
	t.Cleanup(server.Close)
	return server, seen
}

func counting(seen *seenTokens) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Lock()
		seen.tokens = append(seen.tokens, r.Header.Get("X-Agent-Bus-Token"))
		seen.Unlock()
		if r.URL.Path == "/identity" {
			io.WriteString(w, `{"protocol":1,"protocol_min":1}`)
			return
		}
		w.Write([]byte(`{"you":"whoever"}`))
	})
}

// cliRun runs the real CLI entry with args and env alone: none of this
// shell's AGENT_BUS_* reaches it.
func cliRun(t *testing.T, env map[string]string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestSessionFileMainFixture$")
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "AGENT_BUS_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "AB_SESSION_FILE_FIXTURE=1", "AB_SESSION_FILE_ARGS="+strings.Join(args, "\x1f"))
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// writeSession writes a launcher's session file with the given keys.
func writeSession(t *testing.T, keys map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bus-env.json")
	data, _ := json.Marshal(keys)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// noneSent fails when any request reached a server: the session's token goes
// nowhere before the refusal.
func noneSent(t *testing.T, servers map[string]*seenTokens) {
	t.Helper()
	for name, seen := range servers {
		seen.Lock()
		if len(seen.tokens) != 0 {
			t.Errorf("%s was sent %d requests", name, len(seen.tokens))
		}
		seen.Unlock()
	}
}

const askedToTell = "Tell your User. Acting as them is for them to decide. If you are the User, use a terminal of your own.\n"

// printsNoWayOut: no refusal in a session's shell hands its reader, mostly an
// AI, a command for acting as the User.
func printsNoWayOut(t *testing.T, out string) {
	t.Helper()
	for _, way := range []string{"env -u", "AGENT_BUS_TOKEN="} {
		if strings.Contains(out, way) {
			t.Errorf("the refusal prints %q:\n%s", way, out)
		}
	}
}

func TestAFileThatIsNoSessionFileIsRefused(t *testing.T) {
	bus, toBus := countingServer(t)
	file := filepath.Join(t.TempDir(), "bus-env.json")
	if err := os.WriteFile(file, []byte("no JSON"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := cliRun(t, map[string]string{"AGENT_BUS_SESSION_FILE": file, "AGENT_BUS_ADDR": bus.URL, "AGENT_BUS_TOKEN": "session-token"}, "status")
	if err == nil || !strings.Contains(out, "AGENT_BUS_SESSION_FILE "+file+" is not a session file: ") || !strings.HasSuffix(out, ". Nothing was sent.\n"+askedToTell) {
		t.Errorf("%v:\n%s", err, out)
	}
	printsNoWayOut(t, out)
	noneSent(t, map[string]*seenTokens{"the bus": toBus})
}

// J166: the session file's token is for the session's bus alone. A call that
// names another, by AGENT_BUS_ADDR or --addr, on any verb, or no address
// where the file names one, is refused before any request, and says both.
func TestACallNamingAnotherBusThanTheSessionsIsRefused(t *testing.T) {
	session, toSession := countingServer(t)
	other, toOther := countingServer(t)
	onSocket := writeSession(t, map[string]string{"AGENT_BUS_TOKEN": "session-token", "AGENT_BUS_NAME": "#claude/s@h"})
	onServer := writeSession(t, map[string]string{"AGENT_BUS_ADDR": session.URL, "AGENT_BUS_TOKEN": "session-token", "AGENT_BUS_NAME": "#claude/s@h"})
	moved := writeSession(t, map[string]string{"AGENT_BUS_ADDR": "/run/x/bus.sock", "AGENT_BUS_TOKEN": "session-token", "AGENT_BUS_NAME": "#codex/s@h"})
	busIs := `the session's bus is "` + session.URL + `"`
	for _, c := range []struct {
		why, file string
		env       map[string]string
		args      []string
		said      []string
	}{
		{"AGENT_BUS_ADDR names another bus", onServer, map[string]string{"AGENT_BUS_ADDR": other.URL, "AGENT_BUS_TOKEN": "other-token"}, []string{"status"},
			[]string{busIs, `AGENT_BUS_ADDR is "` + other.URL + `"`}},
		// The launcher moved the session to the shared socket after its server had started.
		{"the server's shell kept the address from before a move", moved, map[string]string{"AGENT_BUS_ADDR": "/run/x/user-me.sock"}, []string{"status"},
			[]string{`the session's bus is "/run/x/bus.sock"`, `AGENT_BUS_ADDR is "/run/x/user-me.sock"`}},
		{"--addr names another bus", onServer, map[string]string{"AGENT_BUS_ADDR": session.URL}, []string{"--addr=" + other.URL, "status"},
			[]string{busIs, `--addr is "` + other.URL + `"`}},
		{"--addr names another bus, in the shell of a session with its token and name", onServer,
			map[string]string{"AGENT_BUS_ADDR": session.URL, "AGENT_BUS_TOKEN": "session-token", "AGENT_BUS_NAME": "#claude/s@h"}, []string{"--addr=" + other.URL, "status"},
			[]string{busIs, `--addr is "` + other.URL + `"`}},
		{"--addr names another bus for a token", onServer, map[string]string{"AGENT_BUS_ADDR": session.URL}, []string{"--addr", other.URL, "token", "someone@h"},
			[]string{busIs, `--addr is "` + other.URL + `"`}},
		{"no address where the file names one", onServer, nil, []string{"send", "#x@h", "hi"},
			[]string{busIs, "AGENT_BUS_ADDR is unset (the local socket)"}},
		{"an address where the file names none", onSocket, map[string]string{"AGENT_BUS_ADDR": other.URL}, []string{"status"},
			[]string{"the session file names no address (the local socket)", `AGENT_BUS_ADDR is "` + other.URL + `"`}},
	} {
		env := map[string]string{"AGENT_BUS_SESSION_FILE": c.file}
		for k, v := range c.env {
			env[k] = v
		}
		out, err := cliRun(t, env, c.args...)
		if err == nil {
			t.Errorf("%s: not refused:\n%s", c.why, out)
			continue
		}
		for _, want := range append(c.said, "AGENT_BUS_SESSION_FILE "+c.file+":", "nothing was sent.\nFrom this shell only the session's own bus can be called. Another bus, or acting as your User, is for your User to decide. If you are the User, use a terminal of your own.\n") {
			if !strings.Contains(out, want) {
				t.Errorf("%s: the refusal does not say %q:\n%s", c.why, want, out)
			}
		}
		printsNoWayOut(t, out)
	}
	noneSent(t, map[string]*seenTokens{"the session's bus": toSession, "the other bus": toOther})
}

// The addresses are compared as written: another spelling of the session's
// own bus is refused on purpose, fail-safe, and the refusal shows both as
// given, so the difference can be seen.
func TestAnotherSpellingOfTheSessionsBusIsRefusedToo(t *testing.T) {
	session, toSession := countingServer(t)
	file := writeSession(t, map[string]string{"AGENT_BUS_ADDR": session.URL, "AGENT_BUS_TOKEN": "session-token"})
	for _, spelled := range []string{session.URL + "/", strings.Replace(session.URL, "http://", "HTTP://", 1)} {
		out, err := cliRun(t, map[string]string{"AGENT_BUS_SESSION_FILE": file, "AGENT_BUS_ADDR": spelled}, "status")
		if err == nil || !strings.Contains(out, fmt.Sprintf("the session's bus is %q, but AGENT_BUS_ADDR is %q", session.URL, spelled)) {
			t.Errorf("%q: want a refusal showing both addresses as given, got %v:\n%s", spelled, err, out)
		}
	}
	noneSent(t, map[string]*seenTokens{"the session's bus": toSession})
}

// J271: after --take-over the file still holds the name and its token, which
// are the other session's now. No verb acts under them; help and the version
// need no bus and still answer.
func TestASessionThatLostItsNameActsNoMoreUnderIt(t *testing.T) {
	session, toSession := countingServer(t)
	other, toOther := countingServer(t)
	lost := map[string]string{"AGENT_BUS_ADDR": session.URL, "AGENT_BUS_TOKEN": "session-token", "AGENT_BUS_NAME": "#claude/s@h", "AGENT_BUS_LOST": "1"}
	env := map[string]string{"AGENT_BUS_SESSION_FILE": writeSession(t, lost), "AGENT_BUS_ADDR": session.URL, "AGENT_BUS_TOKEN": "session-token"}
	for _, args := range [][]string{{"status"}, {"ls"}, {"send", "#x@h", "hi"}, {"consume", "--wait=1s"}, {"call", "#x@h", "hi"}, {"release", "rec@h", "gate"}, {"token", "#x@h"}, {"--addr=" + other.URL, "status"}} {
		out, err := cliRun(t, env, args...)
		if err == nil {
			t.Errorf("%q: not refused:\n%s", args, out)
			continue
		}
		for _, want := range []string{"AGENT_BUS_SESSION_FILE " + env["AGENT_BUS_SESSION_FILE"] + ":", "another session has taken over the name #claude/s@h (--take-over)", "nothing was sent.\nThis session has no name on the bus any more. " + askedToTell} {
			if !strings.Contains(out, want) {
				t.Errorf("%q: the refusal does not say %q:\n%s", args, want, out)
			}
		}
		printsNoWayOut(t, out)
	}
	noneSent(t, map[string]*seenTokens{"the session's bus": toSession, "the other bus": toOther})
	for _, args := range [][]string{{"help"}, {"--help"}, {"send", "-h"}, {"--version"}} {
		if out, err := cliRun(t, env, args...); err != nil || strings.Contains(out, "taken over") {
			t.Errorf("%q: %v\n%s", args, err, out)
		}
	}
	// A take-over that was refused takes the mark back.
	delete(lost, "AGENT_BUS_LOST")
	env["AGENT_BUS_SESSION_FILE"] = writeSession(t, lost)
	if out, err := cliRun(t, env, "status"); strings.Contains(out, "taken over") {
		t.Errorf("without the mark: %v\n%s", err, out)
	}
	toSession.Lock()
	defer toSession.Unlock()
	if len(toSession.tokens) == 0 {
		t.Error("without the mark nothing reached the session's bus")
	}
}

// Without the session's file, its token still goes to its own bus alone, and
// another bus's token to that bus.
func TestASessionsTokenGoesToItsOwnBusAlone(t *testing.T) {
	for token, refused := range map[string]bool{"session-token": true, "other-token": false} {
		other, seen := countingServer(t)
		cmd := exec.Command(os.Args[0], "-test.run=^TestSessionFileMainFixture$")
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "AGENT_BUS_") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		cmd.Env = append(cmd.Env, "AB_SESSION_FILE_FIXTURE=1", "AB_SESSION_FILE_ARGS=--addr="+other.URL+"\x1fstatus",
			"AGENT_BUS_ADDR=/run/session.sock", "AGENT_BUS_TOKEN="+token, "AGENT_BUS_TOKEN_BUS="+busclient.TokenBus("session-token", "/run/session.sock"))
		out, _ := cmd.CombinedOutput()
		said := strings.Contains(string(out), `the session's bus "/run/session.sock", not for "`+other.URL+`"`)
		if said != refused || refused != (len(seen.tokens) == 0) || strings.Contains(string(out), "session-token") {
			t.Errorf("%s: %d requests\n%s", token, len(seen.tokens), out)
		}
	}
}

// The bus that was found and checked is the one that is called, also when
// another look would find another; and none found is said at once.
func TestTheCheckedBusIsTheOneCalled(t *testing.T) {
	base, err := filepath.EvalSymlinks("/tmp") // a socket's path is short on a Mac
	if err != nil {
		t.Fatal(err)
	}
	serve := func() (string, *atomic.Int32) {
		dir, err := os.MkdirTemp(base, "ab-session-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		calls := &atomic.Int32{}
		if err := os.Mkdir(filepath.Join(dir, "agent-bus"), 0o700); err != nil {
			t.Fatal(err)
		}
		listener, err := net.Listen("unix", filepath.Join(dir, "agent-bus", "bus.sock"))
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
		server.Listener = listener
		server.Start()
		t.Cleanup(server.Close)
		return dir, calls
	}
	old := cliAddress
	t.Cleanup(func() { cliAddress = old })
	cliAddress = ""
	own, ownCalls := serve()
	other, otherCalls := serve()
	for _, key := range []string{"AGENT_BUS_SESSION_FILE", "AGENT_BUS_ADDR"} {
		t.Setenv(key, "")
	}
	t.Setenv("AGENT_BUS_TOKEN", "session-token")
	t.Setenv(busclient.TokenBusKey, busclient.TokenBus("session-token", filepath.Join(own, "agent-bus", "bus.sock")))
	t.Setenv("XDG_RUNTIME_DIR", own)
	if err := loadSessionFile(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", other) // the next look finds this one
	client, url := connect()
	if resp, err := client.Get(url + "/identity"); err != nil {
		t.Error(err)
	} else {
		resp.Body.Close()
	}
	if ownCalls.Load() != 1 || otherCalls.Load() != 0 {
		t.Errorf("the checked bus had %d calls, the other %d", ownCalls.Load(), otherCalls.Load())
	}
	cliAddress = ""
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	if err := loadSessionFile(); !errors.Is(err, api.ErrNoSocket) {
		t.Error("no bus found:", err)
	}
}
