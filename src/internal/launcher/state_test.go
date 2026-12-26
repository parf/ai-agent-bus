package launcher

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestWhatClaudesEventsMean(t *testing.T) {
	home := t.TempDir()
	projects := filepath.Join(home, "projects")
	last := `{"type":"assistant","message":{"content":[{"type":"text","text":"Done.\n` + stopMark + `"},{"type":"tool_use"}]}}` + "\n"
	user := `{"type":"user","message":{"content":"` + strings.Repeat("x", 1000) + `"}}` + "\n"
	for file, text := range map[string]string{
		"projects/-w/long.jsonl":  strings.Repeat(user, 10_000) + last + user,
		"projects/-w/short.jsonl": last,
		"projects/-w/text.jsonl":  `{"type":"assistant","message":{"content":"plain ` + stopMark + `"}}`,
		"projects/-w/other.jsonl": last + `{"type":"assistant","message":{"content":"it goes on"}}` + "\n{half",
		"projects/-w/far.jsonl":   last + strings.Repeat(user, 100),
		"outside.jsonl":           last,
		"projects-evil/s.jsonl":   last,
	} {
		os.MkdirAll(filepath.Dir(filepath.Join(home, file)), 0o700)
		write(t, filepath.Join(home, file), text)
	}
	if err := os.Symlink(filepath.Join(home, "outside.jsonl"), filepath.Join(projects, "link.jsonl")); err != nil {
		t.Fatal(err)
	}
	stop := func(file string) string {
		text, _ := json.Marshal(map[string]string{"hook_event_name": "Stop", "transcript_path": file})
		return string(text)
	}
	recorded := struct{ Claude []json.RawMessage }{}
	text, err := os.ReadFile("../../launchers/state-events.fixtures.json")
	if err != nil || json.Unmarshal(text, &recorded) != nil || len(recorded.Claude) != 3 {
		t.Fatal(err, len(recorded.Claude))
	}
	pipe := filepath.Join(projects, "pipe.jsonl")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	const nothing = "-"
	c := &Claude{home: home}
	for _, e := range []struct{ sent, want string }{
		{string(recorded.Claude[0]), MarkNone},
		{string(recorded.Claude[1]), nothing},
		{strings.Replace(string(recorded.Claude[1]), "StopFailure", "Stop", 1), MarkNone},
		{string(recorded.Claude[2]), nothing},
		{`{"hook_event_name":"Notification","notification_type":"permission_prompt"}`, MarkAsk},
		{`{"hook_event_name":"Notification","notification_type":"elicitation_dialog"}`, MarkAsk},
		{`{"hook_event_name":"Notification","notification_type":"idle_prompt"}`, nothing},
		{`{"hook_event_name":"PreToolUse"}`, MarkNone},
		{`{"hook_event_name":"Stop","last_assistant_message":"Waiting for you.\n` + stopMark + `\n"}`, MarkStop},
		{`{"hook_event_name":"Stop","last_assistant_message":"` + stopMark + ` then more"}`, MarkNone},
		{`{"hook_event_name":"Stop","last_assistant_message":"","transcript_path":"` + projects + `/-w/short.jsonl"}`, MarkNone},
		{stop(projects + "/-w/long.jsonl"), MarkStop},
		{stop(projects + "/-w/short.jsonl"), MarkStop},
		{stop(projects + "/-w/text.jsonl"), MarkStop},
		{stop(projects + "/-w/other.jsonl"), MarkNone},
		{stop(projects + "/-w/far.jsonl"), MarkNone}, // not looked for so far back
		{stop(projects + "/../outside.jsonl"), MarkNone},
		{stop(home + "/projects-evil/s.jsonl"), MarkNone},
		{stop(projects + "/link.jsonl"), MarkNone},
		{stop(projects + "/-w"), MarkNone},
		{stop(""), MarkNone},
		{stop(pipe), MarkNone}, // and nobody waits for a writer
		{`[]`, nothing}, {`no JSON`, nothing}, {``, nothing},
	} {
		var mark string
		var changes bool
		done := make(chan struct{})
		go func() { mark, changes = c.State([]byte(e.sent)); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%.120s: no end", e.sent)
		}
		if !changes {
			mark = nothing
		}
		if mark != e.want {
			t.Errorf("%.120s: %q, want %q", e.sent, mark, e.want)
		}
	}
}

// The state's key opens nothing else, whatever is asked and however.
func TestTheStatesKeyIsForTheStateAlone(t *testing.T) {
	var got []string
	never := func() { t.Error("answered") }
	c, err := Serve(Answers{
		HandOver: func(string) (string, error) { never(); return "", nil }, Arm: func(string, string, string, int) (string, error) { never(); return "", nil },
		Commit: func(string) error { never(); return nil }, Deliver: func(Message) bool { never(); return false }, Warn: func(string) { never() },
		Label: func(*string) (Labels, error) { never(); return Labels{}, nil }, Bind: func([]byte) (string, error) { never(); return "", nil },
		State: func(sent []byte) { got = append(got, string(sent)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	name, key, _ := strings.Cut(c.StateEnv(), "=")
	if name != "AGENT_BUS_STATE_TOKEN" || len(key) < 26 || key == c.key {
		t.Fatal(name, len(key))
	}
	ask := func(method, path, key string) int {
		r, _ := http.NewRequest(method, c.addr+path, strings.NewReader(`{"name":"x","label":"x","message_id":"x","text":"x","commit":"x"}`))
		r.Header.Set("Authorization", "Bearer "+key)
		a, err := http.DefaultTransport.RoundTrip(r)
		if err != nil {
			t.Fatal(err)
		}
		a.Body.Close()
		return a.StatusCode
	}
	for _, path := range []string{"/take-over", "/deliver", "/bind", "/rename", "/fork", "/label", "/reset", "/", "/nothing", "/state/", "/state/../label", "//state", "/State"} {
		if status := ask("POST", path, key); status != 401 {
			t.Error(path, status)
		}
	}
	if status := ask("GET", "/state", key); status != 401 {
		t.Error("GET", status)
	}
	for _, wrong := range []string{"", key + "x", key[1:], strings.ToLower(key)} {
		if status := ask("POST", "/state", wrong); status != 401 {
			t.Errorf("a wrong key of %d signs: %d", len(wrong), status)
		}
	}
	if len(got) != 0 {
		t.Error("it heard", got)
	}
	for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
		if text := fmt.Sprintf(format, c); strings.Contains(text, key) || strings.Contains(text, c.key) || text != "control("+c.addr+")" {
			t.Error(format, "prints more than the address")
		}
	}
	r, _ := http.NewRequest("POST", c.addr+"/state", strings.NewReader(strings.Repeat("x", stateBody+1)))
	r.Header.Set("Authorization", "Bearer "+key)
	if a, err := http.DefaultTransport.RoundTrip(r); err != nil || a.StatusCode != 204 || len(got) != 0 {
		t.Error("an event without end:", err, len(got))
	}
	if ask("POST", "/state", key) != 204 || ask("POST", "/state?x=1", c.key) != 204 || len(got) != 2 {
		t.Error("the state is not taken:", got)
	}
}

// The person's hooks stay, a reset's Claude has them all again, and no key is on the
// command line.
func TestClaudesHooks(t *testing.T) {
	mine := `{"model":"x","hooks":{"Stop":[{"hooks":[{"type":"command","command":"mine"}]}],"Other":[1]}}`
	claim := &Claim{Cwd: "/w", Runtime: "claude"}
	c, err := NewClaude(claim, []string{"claude"}, []string{"--settings", mine}, nil, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	args := func(first bool) (settings string, all []string) {
		t.Helper()
		cmd, err := c.Command(Session{ID: "11111111-1111-4111-8111-111111111111"}, nil, first)
		if err != nil {
			t.Fatal(err)
		}
		for i, arg := range cmd.Args {
			if arg == "--settings" && i+1 < len(cmd.Args) && strings.HasPrefix(cmd.Args[i+1], "{") {
				settings = cmd.Args[i+1]
			}
		}
		return settings, cmd.Args
	}
	if text, _ := args(true); strings.Contains(text, "/state") {
		t.Error("hooks without a tab:", text)
	}
	c.Hook("http://127.0.0.1:7")
	for _, first := range []bool{true, false} {
		text, all := args(first)
		var got struct {
			Model string
			Hooks map[string][]struct {
				Hooks []struct {
					Type, URL, Command string
					Timeout            int
					Headers            map[string]string
					AllowedEnvVars     []string
				}
			}
		}
		if json.Unmarshal([]byte(text), &struct{ Model *string }{&got.Model}); got.Model != "x" {
			t.Error("the person's settings are gone:", text)
		}
		text = strings.Replace(text, `"Other":[1]`, `"Other":[]`, 1)
		if err := json.Unmarshal([]byte(text), &got); err != nil {
			t.Fatal(err, text)
		}
		for _, event := range []string{"Notification", "Stop", "UserPromptSubmit", "PreToolUse"} {
			list := got.Hooks[event]
			if event == "Stop" && (len(list) != 2 || list[0].Hooks[0].Command != "mine") || event != "Stop" && len(list) != 1 {
				t.Fatal(event, text)
			}
			h := list[len(list)-1].Hooks[0]
			if h.Type != "http" || h.URL != "http://127.0.0.1:7/state" || h.Timeout != 1 || h.Headers["Authorization"] != "Bearer $AGENT_BUS_STATE_TOKEN" || !slices.Equal(h.AllowedEnvVars, []string{"AGENT_BUS_STATE_TOKEN"}) {
				t.Errorf("%s: %+v", event, h)
			}
		}
		if n := strings.Count(strings.Join(all, " "), "/state"); n != 4 {
			t.Error("asked for", n, "times:", all)
		}
	}
	// A launcher in the session does not hand the outer one's key on.
	if env := ClaudeEnv([]string{"AGENT_BUS_STATE_TOKEN=outer", "A=b"}, nil); slices.ContainsFunc(env, func(set string) bool { return strings.HasPrefix(set, "AGENT_BUS_") }) {
		t.Error(env)
	}
}
