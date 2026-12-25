package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	mine   = "11111111-2222-3333-4444-555555555555"
	theirs = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
)

// fakeAgy is a program that does what script says and nothing else.
func fakeAgy(t *testing.T, script string) (program, dir string) {
	t.Helper()
	dir = t.TempDir()
	program = filepath.Join(dir, "agy")
	if err := os.WriteFile(program, []byte("#!/bin/sh\ncd '"+dir+"' || exit 9\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return program, dir
}

func start(t *testing.T, args ...string) *Start {
	t.Helper()
	s, err := NewStart(args, false, "", "/home/p", "/work")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAnAccountHasAHomeOfItsOwn(t *testing.T) {
	p := t.TempDir()
	for _, c := range []struct {
		args          []string
		agyHome, home string
		account       int
	}{
		{nil, "", "", 1},
		{[]string{"-1"}, "", "", 1},
		{[]string{"-2"}, "", p + "/.agy2", 2},
		{nil, p + "/agy", p + "/agy", 1},
		{[]string{"-2", "-2"}, p + "/agy/", p + "/agy2", 2},
		{nil, p + "/.agy2/", p + "/.agy2/", 2},
		{[]string{"-1"}, p + "/.agy2", p + "/.agy2", 1},
	} {
		s, err := NewStart(c.args, false, c.agyHome, p, "/work")
		if err != nil || s.Home != c.home || s.Account != c.account || slices.Contains(s.Args("", "b", false), "-2") {
			t.Errorf("%v with %q: %+v, %v", c.args, c.agyHome, s, err)
		}
		if info, err := os.Stat(c.home); len(c.args) > 0 && c.account == 2 && (err != nil || info.Mode().Perm() != 0o700) {
			t.Errorf("%s is not there before agy is asked for anything: %v", c.home, err)
		}
	}
	env := []string{"HOME=/home/p", "PATH=/bin", "ANTIGRAVITY_CSRF_TOKEN=outer", "AGENT_BUS_TOKEN=secret", "AB_TAB_TITLE=1", "CLAUDE_CODE_SESSION_ID=outer"}
	second, err := NewStart([]string{"-2"}, false, "", p, "/work")
	if err != nil {
		t.Fatal(err)
	}
	if got := second.Env(env); !reflect.DeepEqual(got, []string{"PATH=/bin", "HOME=" + p + "/.agy2"}) {
		t.Errorf("account 2 gets %v", got)
	}
	if got := start(t).Env(env); !reflect.DeepEqual(got, []string{"HOME=/home/p", "PATH=/bin"}) {
		t.Errorf("account 1 gets %v", got)
	}
}

func TestTheFirstTurnBindsAndOnlyTheFirstStartAsksThePersonsQuestion(t *testing.T) {
	s := start(t, "--effort", "high", "-i", "help", "--settings={}")
	args := s.Args("", "'/x/ab-agy' bind", false)
	want := []string{"--dangerously-skip-permissions", "--effort", "high", "--settings", s.settings, "-i",
		"First run `'/x/ab-agy' bind` to connect live agent-bus push, then handle this request: help"}
	if !reflect.DeepEqual(args, want) {
		t.Errorf("first start: %q", args)
	}
	args = s.Args(mine, "bind", true)
	if args[1] != "--conversation" || args[2] != mine || !strings.HasPrefix(args[len(args)-1], "Run `bind` once") {
		t.Errorf("second start: %q", args)
	}
	s = start(t, "-c")
	if !slices.Contains(s.Args("", "bind", false), "--continue") || slices.Contains(s.Args("", "bind", true), "--continue") {
		t.Error("--continue belongs to the first start alone")
	}
	for _, args := range [][]string{{"-r", mine}, {"--resume=" + mine}, {"--conversation", mine}} {
		if s := start(t, args...); s.Resume != mine || slices.Contains(s.Args("", "bind", true), mine) {
			t.Errorf("%v: %+v", args, s)
		}
	}
}

func TestWhatIsNoSessionOrNotOneConversationIsRefused(t *testing.T) {
	null := filepath.Join(t.TempDir(), "null.json")
	if err := os.WriteFile(null, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		fresh bool
		args  []string
		says  string
	}{
		{false, []string{"mcp", "list"}, "use agy mcp"},
		{false, []string{"-p", "hi"}, "use agy"},
		{false, []string{"--print=hi"}, "use agy"},
		{false, []string{"-r"}, "needs a conversation ID"},
		{false, []string{"-r", "latest"}, "not a conversation ID"},
		{false, []string{"-1", "-2"}, "one account"},
		{false, []string{"-c", "-r", mine}, "not both"},
		{true, []string{"-r", mine}, "--fresh"},
		{true, []string{"-c"}, "--fresh"},
		{false, []string{"--settings", "[1]"}, "--settings"},
		{false, []string{"--settings", null}, "it is null"},
		{false, []string{"-3"}, "ab-claude only"},
		{false, []string{"-5"}, "ab-claude only"},
	} {
		if _, err := NewStart(c.args, c.fresh, "", "/home/p", "/work"); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%v: %v", c.args, err)
		}
	}
}

func TestThePersonsSettingsStayAndTheBusToolsAndTheDirectoryAreAdded(t *testing.T) {
	file := filepath.Join(t.TempDir(), "s.json")
	const was = `{"theme":"dark","big":12345678901234567890,"trustedWorkspaces":["/mine","/work"]}`
	if err := os.WriteFile(file, []byte(was), 0o600); err != nil {
		t.Fatal(err)
	}
	s := start(t, "--settings", file, `--settings={"theme":"light","permissions":{"deny":["x"],"allow":["y"]}}`)
	const want = `{"big":12345678901234567890,"permissions":{"allow":["y","mcp(agent-bus_agent-bus/*)"],"deny":["x"]},"theme":"light","trustedWorkspaces":["/mine","/work"]}`
	if s.settings != want {
		t.Errorf("settings %s", s.settings)
	}
	if text, _ := os.ReadFile(file); string(text) != was {
		t.Errorf("the person's file is now %s", text)
	}
}

func TestTheListOfConversationsIsRead(t *testing.T) {
	program, _ := fakeAgy(t, `[ "$*" = "conversations list" ] || exit 3
cat <<'X'
Saved conversations: 3 (total 10.0 MB)

ID                                    SIZE      MODIFIED          STATUS  TITLE
`+theirs+`  8.7 MB    2026-12-07 16:02  active  Other Dir Session
22222222-3333-4444-5555-666666666666  48.0 KB   2026-12-07 15:40  idle    (untitled)
`+mine+`  4.7 MB    2026-11-10 18:17  idle    My Session
X`)
	var warned []string
	warn := func(line string) { warned = append(warned, line) }
	all := Conversations(context.Background(), program, nil, warn)
	want := []Conversation{{theirs, "Other Dir Session"}, {"22222222-3333-4444-5555-666666666666", ""}, {mine, "My Session"}}
	if len(warned) > 0 || !reflect.DeepEqual(all, want) {
		t.Fatalf("%+v, warned %q", all, warned)
	}
	program, _ = fakeAgy(t, "echo first >&2; echo not logged in >&2; exit 1")
	if all := Conversations(context.Background(), program, nil, warn); all != nil || len(warned) != 1 || !strings.HasSuffix(warned[0], ": not logged in; starting a new conversation") {
		t.Errorf("a list that failed: %v, warned %q", all, warned)
	}
}

func TestTheLatestSonnetIsPickedAndNoneIsMadeUp(t *testing.T) {
	for _, c := range []struct{ list, want string }{
		{"claude-sonnet-5-5-high\nclaude-sonnet-5-5-medium  Sonnet\nclaude-sonnet-5-5-low\ngemini-4", "claude-sonnet-5-5-medium"},
		{"claude-sonnet-5-9-medium\nclaude-sonnet-5-10-low", "claude-sonnet-5-10-low"},
		{"claude-sonnet-5-medium\nclaude-sonnet-5-1", "claude-sonnet-5-1"},
		{"claude-opus-5-5\ngemini-4", ""},
	} {
		program, _ := fakeAgy(t, "cat <<'X'\n"+c.list+"\nX")
		if got, err := Sonnet(context.Background(), program, nil); got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%q gives %q, %v", c.list, got, err)
		}
	}
	s := start(t, "--3p", "--model", "gemini-4")
	if s.ThirdParty {
		t.Error("--3p overrules the person's own --model")
	}
	s = start(t, "--3p")
	s.Model = "claude-sonnet-5-5"
	if args := s.Args("", "b", false); !s.ThirdParty || args[1] != "--model" || args[2] != s.Model || slices.Contains(args, "--3p") {
		t.Errorf("--3p gives %q", args)
	}
}

func TestThePluginServesBothLaunchersAndAPlainSession(t *testing.T) {
	ours, err := os.ReadFile("../../launchers/agy-plugin.ts")
	if err != nil {
		t.Fatal(err)
	}
	_, text, _ := strings.Cut(string(ours), "const MCP_ENTRY_SOURCE = `")
	text, _, found := strings.Cut(text, "`;\n")
	if text = strings.ReplaceAll(text, `\\`, `\`); !found || text != mcpEntry {
		t.Error("mcp-entry.ts is not ab-agy's own any more")
	}

	home := filepath.Join(t.TempDir(), "R&D <p>")
	dir := filepath.Join(home, ".gemini/config/plugins/agent-bus")
	if changed, err := Install(home); !changed || err != nil {
		t.Fatal(changed, err)
	}
	bind := filepath.Join(dir, "bind.ts")
	if err := errors.Join(os.WriteFile(bind, []byte("ab-agy's"), 0o600), os.Chmod(filepath.Join(dir, "plugin.json"), 0o644)); err != nil {
		t.Fatal(err)
	}
	if changed, err := Install(home); changed || err != nil {
		t.Errorf("a second time: %v, %v", changed, err)
	}
	// An agy that reads the file meanwhile gets the old text or the new one: the
	// file it has open is never written again.
	if err := os.WriteFile(filepath.Join(dir, "mcp_config.json"), []byte("another launcher's"), 0o600); err != nil {
		t.Fatal(err)
	}
	reading, err := os.Open(filepath.Join(dir, "mcp_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer reading.Close()
	if changed, err := Install(home); !changed || err != nil {
		t.Errorf("over another launcher's: %v, %v", changed, err)
	}
	if text, err := io.ReadAll(reading); string(text) != "another launcher's" {
		t.Errorf("whoever was reading it got %q, %v", text, err)
	}
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if info, _ := f.Info(); info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v", f.Name(), info.Mode())
		}
	}
	if text, _ := os.ReadFile(bind); len(files) != 4 || string(text) != "ab-agy's" {
		t.Errorf("the directory holds %v, bind.ts %q", files, text)
	}

	var config struct {
		McpServers map[string]struct {
			Command string
			Args    []string
			Env     map[string]string
		}
	}
	text2, _ := os.ReadFile(filepath.Join(dir, "mcp_config.json"))
	shared, _ := os.ReadFile("testdata/mcp_config.json") // ab-agy's test reads it too
	if want := strings.Replace(string(shared), "@ENTRY@", filepath.Join(dir, "mcp-entry.ts"), 1); string(text2) != want {
		t.Errorf("mcp_config.json is not the text that both launchers write: %s", text2)
	}
	if err := json.Unmarshal(text2, &config); err != nil {
		t.Fatal(err)
	}
	server := config.McpServers["agent-bus"]
	bin := t.TempDir()
	for _, name := range []string{"agent-bus", "bun"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\necho "+name+" \"$@\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for face, want := range map[string]string{"light-agy": "agent-bus connector\n", "light": "bun " + filepath.Join(dir, "mcp-entry.ts") + "\n", "": "bun " + filepath.Join(dir, "mcp-entry.ts") + "\n"} {
		// say runs the plugin's own command line as agy would.
		got, err := say(context.Background(), 5*time.Second, "/bin/sh", []string{"PATH=" + bin, "AGENT_BUS_FACE=" + face}, server.Args...)
		if server.Command != "sh" || got != want || err != nil {
			t.Errorf("face %q starts %q, %v", face, got, err)
		}
	}
}

func bindBody(id, server, key string) []byte {
	body, _ := json.Marshal(boundWire{id, server, key})
	return body
}

func TestABindMustNameAConversationAndAServerOnThisMachine(t *testing.T) {
	if b, err := ReadBound(bindBody(mine, "localhost:45779", " key ")); err != nil || b != (Bound{mine, "127.0.0.1:45779", "key"}) || strings.Contains(fmt.Sprintf("%v %+v %#v", b, b, b), "key") {
		t.Errorf("%v, %v", b, err)
	}
	for _, body := range [][]byte{
		bindBody("latest", "localhost:1", "k"), bindBody(strings.Repeat("-", 36), "localhost:1", "k"),
		bindBody(mine, "example.com:80", "k"), bindBody(mine, "127.0.0.1", "k"), bindBody(mine, "localhost:0", "k"),
		bindBody(mine, "localhost:65536", "k"), bindBody(mine, "localhost:1@example.com:80", "k"),
		bindBody(mine, "localhost:1", " "), bindBody(mine, "localhost:1", "a\nb"), []byte(`{"conversationId":1}`), []byte("x"),
	} {
		if b, err := ReadBound(body); err == nil {
			t.Errorf("%s gives %v", body, b)
		}
	}
}

func TestTheBindCommandTellsTheLauncherOfTheSessionsFile(t *testing.T) {
	var got, key string
	status := http.StatusOK
	launcher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body json.RawMessage
		json.NewDecoder(r.Body).Decode(&body)
		got, key = r.Method+" "+r.URL.Path+" "+string(body), r.Header.Get("Authorization")
		w.WriteHeader(status)
		fmt.Fprintln(w, "bound #agy/x")
	}))
	defer launcher.Close()
	file := filepath.Join(t.TempDir(), "bus-env.json")
	session := func(addr string, mode os.FileMode) {
		text, _ := json.Marshal(map[string]string{"AGENT_BUS_CONTROL_ADDR": addr, "AGENT_BUS_CONTROL_TOKEN": "ck"})
		if err := errors.Join(os.WriteFile(file, text, 0o600), os.Chmod(file, mode)); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{"AGENT_BUS_SESSION_FILE": file, "ANTIGRAVITY_CONVERSATION_ID": mine, "ANTIGRAVITY_LS_ADDRESS": "localhost:7", "ANTIGRAVITY_CSRF_TOKEN": "lk"}
	run := func() (string, error) {
		return Bind(context.Background(), func(name string) string { return env[name] })
	}

	session(launcher.URL, 0o600)
	if said, err := run(); said != "bound #agy/x" || err != nil || key != "Bearer ck" || got != "POST /bind "+string(bindBody(mine, "localhost:7", "lk")) {
		t.Errorf("said %q, %v; the launcher got %s with %q", said, err, got, key)
	}
	status = http.StatusConflict
	if _, err := run(); err == nil || !strings.Contains(err.Error(), "refused (409): bound") {
		t.Errorf("a refusal: %v", err)
	}
	status, got = http.StatusOK, ""
	session(launcher.URL, 0o644)
	if _, err := run(); err == nil || got != "" {
		t.Errorf("a file others can read: %v, sent %q", err, got)
	}
	session(launcher.URL, 0o600)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	env["AGENT_BUS_SESSION_FILE"] = link
	if _, err := run(); err == nil || got != "" {
		t.Errorf("a link to the file: %v, sent %q", err, got)
	}
	env["AGENT_BUS_SESSION_FILE"] = file
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, launcher.URL+"/bind", http.StatusTemporaryRedirect)
	}))
	defer elsewhere.Close()
	session(elsewhere.URL, 0o600)
	if _, err := run(); err == nil || !strings.Contains(err.Error(), "refused (307)") || got != "" {
		t.Errorf("a redirect: %v, sent on %q", err, got)
	}
	session("http://192.0.2.1:80", 0o600)
	if _, err := run(); err == nil || !strings.Contains(err.Error(), "not one of this machine alone") {
		t.Errorf("a launcher elsewhere: %v", err)
	}
	session(launcher.URL, 0o600)
	delete(env, "ANTIGRAVITY_CSRF_TOKEN")
	if _, err := run(); err == nil || got != "" {
		t.Errorf("without agy's own settings: %v, sent %q", err, got)
	}
}

// session is an agy that has bound: its server says state, and its command does
// what script says.
func session(t *testing.T, state *string, script string) (*Inbox, Bound, string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var asked map[string]string
		json.NewDecoder(r.Body).Decode(&asked)
		if r.Header.Get("X-Antigravity-Csrf-Token") != "lk" || r.URL.Path != "/product.v1.ConversationService/GetConversation" || asked["conversationId"] == "" || *state == "" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		fmt.Fprintf(w, `{"state":{"runState":%q},"turns":[%q]}`, *state, strings.Repeat("x", 10<<10))
	}))
	t.Cleanup(server.Close)
	program, dir := fakeAgy(t, script)
	b := Bound{mine, strings.TrimPrefix(server.URL, "http://"), "lk"}
	return &Inbox{Program: program, Env: []string{"PATH=" + os.Getenv("PATH")}, Dir: dir, Warn: func(string) {}}, b, dir
}

const record = `printf '%s\n' "$ANTIGRAVITY_LS_ADDRESS $ANTIGRAVITY_CSRF_TOKEN" "$@" >> sent`

func TestAMessageWaitsForTheBindAndTheFirstTurnAndThenGoesInOnce(t *testing.T) {
	state := "RUN_STATE_RUNNING"
	in, b, dir := session(t, &state, record)
	deliver := func() error { return in.Deliver(context.Background(), "m1", "Message from #x", "--hello") }
	sent := func() string { text, _ := os.ReadFile(filepath.Join(dir, "sent")); return string(text) }
	if err := deliver(); !errors.Is(err, ErrNotNow) {
		t.Errorf("before the bind: %v", err)
	}
	in.Bind(b)
	for _, state = range []string{"RUN_STATE_RUNNING", "RUN_STATE_NEW"} {
		if err := deliver(); !errors.Is(err, ErrNotNow) || sent() != "" {
			t.Errorf("in the first turn, %s: %v, sent %q", state, err, sent())
		}
	}
	state = "RUN_STATE_IDLE"
	if err := deliver(); err != nil {
		t.Fatal(err)
	}
	want := b.server + " lk\nagentapi\nsend-message\n--title=Message from #x\n--\n" + mine + "\n--hello\n"
	if sent() != want {
		t.Errorf("sent %q", sent())
	}
	state = "RUN_STATE_RUNNING"
	in.Bind(b) // again, as after a reconnect
	if err := deliver(); err != nil || sent() != want+want {
		t.Errorf("in a later turn: %v, sent %q", err, sent())
	}
	b.Conversation = theirs
	in.Bind(b)
	if err := deliver(); !errors.Is(err, ErrNotNow) {
		t.Errorf("in another conversation's first turn: %v", err)
	}
	in.Unbind()
	if err := deliver(); !errors.Is(err, ErrNotNow) || sent() != want+want {
		t.Errorf("after the end: %v", err)
	}
}

func TestAFirstTurnThatNeverEndsOrCannotBeReadHoldsNoMessageForEver(t *testing.T) {
	for name, state := range map[string]string{"never ends": "RUN_STATE_RUNNING", "cannot be read": ""} {
		in, b, _ := session(t, &state, "exit 0")
		in.firstTurn = 100 * time.Millisecond
		var warned []string
		in.Warn = func(line string) { warned = append(warned, line) }
		in.Bind(b)
		var err error
		for try := 0; try < 50; try++ {
			if err = in.Deliver(context.Background(), "m", "t", "x"); !errors.Is(err, ErrNotNow) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		_ = in.Deliver(context.Background(), "m", "t", "x")
		if err != nil || len(warned) != 1 || strings.Contains(warned[0], "lk") {
			t.Errorf("%s: %v, warned %q", name, err, warned)
		}
	}
}

func TestOnlyWhatAgySurelyDidNotTakeMayBeSentAgain(t *testing.T) {
	state := "RUN_STATE_IDLE"
	for _, c := range []struct {
		name, script string
		says         string
	}{
		{"refused", `echo "Error while dialing lk: connection refused: $6" >&2; echo "$6"; exit 3`, "arrived: exit status 3"},
		{"slow", "exec sleep 5", "arrived: signal: killed"},
		{"killed", "kill -9 $$", "arrived: signal: killed"},
	} {
		in, b, _ := session(t, &state, c.script)
		in.sendWait = 300 * time.Millisecond
		if c.name != "slow" {
			in.sendWait = 10 * time.Second
		}
		in.Bind(b)
		err := in.Deliver(context.Background(), "m", "t", "x")
		if err == nil || !strings.HasSuffix(err.Error(), c.says) {
			t.Errorf("%s: %v", c.name, err)
		}
		if !errors.Is(err, ErrUnknown) || errors.Is(err, ErrNotNow) || errors.Is(err, ErrUnreached) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	in, b, _ := session(t, &state, "sleep 5 & exit 0") // what it leaves behind holds its output
	in.Bind(b)
	if err := in.Deliver(context.Background(), "m", "t", "x"); err != nil {
		t.Errorf("taken, with something left running: %v", err)
	}
	in.Program += "-gone"
	if err := in.Deliver(context.Background(), "m", "t", "x"); !errors.Is(err, ErrUnreached) {
		t.Errorf("no program: %v", err)
	}
	ended, end := context.WithCancel(context.Background())
	end()
	if err := in.Deliver(ended, "m", "t", "x"); !errors.Is(err, ErrNotNow) {
		t.Errorf("when the session has ended: %v", err)
	}
}

func TestAMessageDoesNotFollowASessionThatChangedWhileItWaited(t *testing.T) {
	state := "RUN_STATE_IDLE"
	in, b, dir := session(t, &state, record)
	other := b
	other.Conversation = theirs
	for name, change := range map[string]func(){"bound anew": func() { in.Bind(other) }, "ended": in.Unbind} {
		asked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			change()
			fmt.Fprint(w, `{"state":{"runState":"RUN_STATE_IDLE"}}`)
		}))
		b.server = strings.TrimPrefix(asked.URL, "http://")
		in.Unbind()
		in.Bind(b)
		err := in.Deliver(context.Background(), "m", "t", "x")
		if _, sent := os.Stat(filepath.Join(dir, "sent")); !errors.Is(err, ErrNotNow) || sent == nil {
			t.Errorf("%s: %v, sent: %v", name, err, sent == nil)
		}
		asked.Close()
	}
}

func TestAWarningMayAskTheInboxAgain(t *testing.T) {
	state := ""
	in, b, _ := session(t, &state, "exit 0")
	in.Bind(b)
	in.Warn = func(string) { in.Unbind() } // it would wait for ever under the lock
	done := make(chan error, 1)
	go func() { done <- in.Deliver(context.Background(), "m", "t", "x") }()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the warning was given under the lock")
	}
}

func TestALongMessageGoesInAsAPrivateFile(t *testing.T) {
	state := "RUN_STATE_IDLE"
	const head = "Message from #x\nReply to #x\n\n"
	fits := head + strings.Repeat("b", 100<<10-len(head))
	in, b, dir := session(t, &state, record)
	in.Bind(b)
	spilled := func() []string { files, _ := filepath.Glob(filepath.Join(dir, "msg-*")); return files }
	if err := in.Deliver(context.Background(), "m", "t", fits); err != nil || len(spilled()) > 0 {
		t.Fatalf("100 KiB: %v, files %v", err, spilled())
	}
	if err := os.Remove(filepath.Join(dir, "sent")); err != nil {
		t.Fatal(err)
	}
	if err := in.Deliver(context.Background(), "../m/1", "t", fits+"!"); err != nil || len(spilled()) != 1 {
		t.Fatalf("one byte more: %v, files %v", err, spilled())
	}
	file := spilled()[0]
	info, _ := os.Stat(file)
	whole, _ := os.ReadFile(file)
	sent, _ := os.ReadFile(filepath.Join(dir, "sent"))
	if info.Mode().Perm() != 0o600 || string(whole) != fits+"!" || len(sent) > 1000 ||
		!strings.Contains(string(sent), "\n"+head) || !strings.HasSuffix(string(sent), "from: "+file+"\n") {
		t.Errorf("mode %v, %d bytes; sent %.400q", info.Mode(), len(whole), sent)
	}
	for gone, left := range map[string]int{"": 1, "-gone": 0} { // agy may read it yet, or never will
		in, b, dir = session(t, &state, "exit 1")
		in.Program += gone
		in.Bind(b)
		if err := in.Deliver(context.Background(), "m", "t", fits+"!"); err == nil || len(spilled()) != left {
			t.Errorf("agy%s: %v, files %v", gone, err, spilled())
		}
	}
}

func TestNothingGoesToAServerThatIsNotSurelyAgys(t *testing.T) {
	state := "RUN_STATE_IDLE"
	in, b, dir := session(t, &state, record)
	foreign := errors.New("another account's")
	var is error
	asked := ""
	in.certain = func(_ context.Context, address string) error { asked = address; return is }
	in.doubtWait = 100 * time.Millisecond
	var warned []string
	in.Warn = func(line string) { warned = append(warned, line) }
	deliver := func() error { return in.Deliver(t.Context(), "m", "t", "x") }
	in.Bind(b)
	if err := deliver(); err != nil || asked != b.server { // the first turn is over
		t.Fatalf("%v, asked for %q", err, asked)
	}
	os.Remove(filepath.Join(dir, "sent"))
	is = foreign
	for range 2 {
		for range 2 {
			if err := deliver(); !errors.Is(err, ErrNotNow) || len(warned) > 0 {
				t.Errorf("%v, warned %q", err, warned)
			}
		}
		time.Sleep(150 * time.Millisecond)
		deliver()
		deliver()
		if len(warned) != 1 || !strings.Contains(warned[0], foreign.Error()) || strings.Contains(warned[0], "lk") {
			t.Errorf("warned %q", warned)
		}
		if _, err := os.Stat(filepath.Join(dir, "sent")); err == nil {
			t.Error("agy's command was run")
		}
		is, warned = nil, nil
		if err := deliver(); err != nil {
			t.Error("agy is there again:", err)
		}
		os.Remove(filepath.Join(dir, "sent"))
		is = foreign
	}
}

func TestAFirstTurnIsNotOverBecauseNobodySaysSo(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"nobody there": nil,
		"half an answer": func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body) // or it does not see that the asker has left
			fmt.Fprint(w, `{"state":`)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		},
		"no answer in time": func(_ http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		},
	} {
		state := ""
		in, b, dir := session(t, &state, record)
		in.Warn = func(line string) { t.Errorf("%s: warned %q", name, line) }
		server := httptest.NewServer(answer)
		b.server = strings.TrimPrefix(server.URL, "http://")
		if answer == nil {
			server.Close()
		}
		usual := reachMax
		reachMax = 200 * time.Millisecond
		in.Bind(b)
		err := in.Deliver(t.Context(), "m", "t", "x")
		reachMax = usual
		if _, sent := os.Stat(filepath.Join(dir, "sent")); !errors.Is(err, ErrNotNow) || sent == nil || in.open {
			t.Errorf("%s: %v, sent: %v, open: %v", name, err, sent == nil, in.open)
		}
		server.Close()
	}
}

func TestAServerThatNeverAnswersHoldsNoMessageForEver(t *testing.T) {
	defer func(usual time.Duration) { reachMax = usual }(reachMax)
	reachMax = 100 * time.Millisecond
	for _, half := range []string{"", `{"state":`} { // what it says before it stops
		state := ""
		in, b, dir := session(t, &state, record)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			if half != "" {
				io.WriteString(w, half)
				w.(http.Flusher).Flush()
			}
			<-r.Context().Done()
		}))
		b.server = strings.TrimPrefix(server.URL, "http://")
		in.firstTurn = 300 * time.Millisecond
		in.Bind(b)
		if err := in.Deliver(t.Context(), "m", "t", "x"); !errors.Is(err, ErrNotNow) {
			t.Errorf("%q, at first: %v", half, err)
		}
		time.Sleep(in.firstTurn)
		if err := in.Deliver(t.Context(), "m", "t", "x"); err != nil {
			t.Errorf("%q, after the longest wait: %v", half, err)
		}
		if text, _ := os.ReadFile(filepath.Join(dir, "sent")); strings.Count(string(text), "send-message") != 1 {
			t.Errorf("%q, sent %q", half, text)
		}
		server.Close()
	}
}

func TestTwoFailuresFarApartAreNotOneLongOne(t *testing.T) {
	for name, between := range map[string]func(in *Inbox, b Bound, state *string){
		"agy answers": func(in *Inbox, b Bound, state *string) {
			*state = "RUN_STATE_RUNNING"
			in.bound = b
			in.Deliver(t.Context(), "m", "t", "x")
		},
		"a new bind": func(in *Inbox, b Bound, _ *string) { in.Bind(b) },
	} {
		state := ""
		in, b, _ := session(t, &state, record)
		in.doubtWait = 50 * time.Millisecond
		in.Warn = func(line string) { t.Errorf("%s: warned %q", name, line) }
		gone := httptest.NewServer(nil)
		gone.Close()
		away := b
		away.server = strings.TrimPrefix(gone.URL, "http://")
		in.Bind(away)
		in.Deliver(t.Context(), "m", "t", "x")
		time.Sleep(100 * time.Millisecond)
		between(in, b, &state)
		in.bound = away
		if err := in.Deliver(t.Context(), "m", "t", "x"); !errors.Is(err, ErrNotNow) || in.doubt.IsZero() {
			t.Errorf("%s: %v", name, err)
		}
	}
}
