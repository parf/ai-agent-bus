package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/busclient"
)

func server(t *testing.T, o Options) *Server {
	t.Helper()
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func tool(name string, f func(context.Context, Args) (Result, error)) Options {
	return Options{Name: "#a@h", Tools: []Tool{{name, f}}}
}

// ask answers one request as decoded JSON, or nil.
func ask(t *testing.T, s *Server, line string) map[string]any {
	t.Helper()
	out := s.Respond(t.Context(), []byte(line))
	if out == nil {
		return nil
	}
	if strings.ContainsAny(string(out), "\n\r") {
		t.Fatalf("an answer is one line: %q", out)
	}
	var v map[string]any
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	return v
}

func TestTheHandshakeAgreesToNothingLaterThan20251125(t *testing.T) {
	s := server(t, Options{Name: "#a@h", TabLabel: "ab/x"})
	for asked, want := range map[string]string{"2026-07-28": "2025-11-25", "2025-11-25": "2025-11-25",
		"2025-06-18": "2025-06-18", "2024-10-07": "2024-10-07", "nonsense": "2025-11-25", "": "2025-11-25"} {
		got := ask(t, s, `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"`+asked+`"}}`)
		r := got["result"].(map[string]any)
		if r["protocolVersion"] != want {
			t.Errorf("asked for %q: agreed to %v, want %s", asked, r["protocolVersion"], want)
		}
		caps, _ := json.Marshal(r["capabilities"])
		if string(caps) != `{"experimental":{"claude/channel":{}},"tools":{}}` {
			t.Errorf("capabilities %s", caps)
		}
		text := r["instructions"].(string)
		if !strings.HasPrefix(text, "You are #a@h on the agent bus. ") || !strings.Contains(text, " Your terminal tab shows ab/x ") || strings.Contains(text, "{{") {
			t.Errorf("instructions %q", text)
		}
	}
}

// Without a channel none is announced, spoken of or written to.
func TestASessionWhoseLauncherHandsMessagesOn(t *testing.T) {
	const hello = `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`
	text := func(handed bool) string {
		return ask(t, server(t, Options{Name: "#a@h", TabLabel: "ab/x", Handed: handed}), hello)["result"].(map[string]any)["instructions"].(string)
	}
	if catalogue.Texts.Channel == "" || strings.Replace(text(false), " "+catalogue.Texts.Channel, "", 1) != text(true) || text(true) == text(false) {
		t.Errorf("it is told %q", text(true))
	}
	s := server(t, Options{Name: "#a@h", Handed: true})
	caps, _ := json.Marshal(ask(t, s, hello)["result"].(map[string]any)["capabilities"])
	if string(caps) != `{"tools":{}}` {
		t.Errorf("capabilities %s", caps)
	}
	if n := s.Notice("x"); n != nil {
		t.Errorf("a notice: %s", n)
	}
}

func TestOnlyToolsGivenAreListedAsTheCatalogueSaysThem(t *testing.T) {
	none := func(context.Context, Args) (Result, error) { return Say(""), nil }
	s := server(t, Options{Tools: []Tool{{"ab_kv_get", none}, {"ab_lock", none}}})
	got := ask(t, s, `{"jsonrpc":"2.0","id":"x","method":"tools/list"}`)
	list := got["result"].(map[string]any)["tools"].([]any)
	var file struct{ Tools []map[string]any }
	if err := json.Unmarshal(embedded, &file); err != nil {
		t.Fatal(err)
	}
	var want []any
	for _, x := range file.Tools {
		if x["name"] == "ab_lock" || x["name"] == "ab_kv_get" {
			want = append(want, x)
		}
	}
	if len(want) != 2 || !reflect.DeepEqual(list, want) {
		t.Errorf("listed %v", list)
	}
	for _, bad := range [][]Tool{{{"ab_nope", none}}, {{"ab_lock", none}, {"ab_lock", none}}, {{"ab_lock", nil}}} {
		if _, err := New(Options{Tools: bad}); err == nil {
			t.Errorf("%s: taken", bad[0].Name)
		}
	}
}

func TestMessagesThatAreNoCallsAreAnsweredAsMCPSays(t *testing.T) {
	s := server(t, Options{})
	for line, want := range map[string]string{
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`:           `{"id":1,"jsonrpc":"2.0","result":{}}`,
		`{"jsonrpc":"2.0","id":"<&>","method":"nope"}`:       `{"error":{"code":-32601,"message":"Method not found"},"id":"<&>","jsonrpc":"2.0"}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/list"}`: `{"error":{"code":-32601,"message":"Method not found"},"id":2,"jsonrpc":"2.0"}`,
		`{"jsonrpc":"2.0","id":3,"method":5}`:                `{"error":{"code":-32600,"message":"Invalid Request"},"id":3,"jsonrpc":"2.0"}`,
		`[{"jsonrpc":"2.0","id":3,"method":"ping"}]`:         `{"error":{"code":-32600,"message":"Invalid Request"},"id":null,"jsonrpc":"2.0"}`,
		`{"jsonrpc"`: `{"error":{"code":-32700,"message":"Parse error"},"id":null,"jsonrpc":"2.0"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`:                                            ``,
		`{"jsonrpc":"2.0","id":4,"result":{}}`:                                                              ``,
		`{"jsonrpc":"2.0","id":9007199254740993,"method":"tools/call","params":{"name":"no"}}`:              `{"id":9007199254740993,"jsonrpc":"2.0","result":{"content":[{"type":"text","text":"unknown tool no"}],"isError":true}}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":77,"reason":"unasked"}}`: ``,
	} {
		if got := string(s.Respond(t.Context(), []byte(line))); got != want {
			t.Errorf("%s\n got %s\nwant %s", line, got, want)
		}
	}
	for _, params := range []string{``, `,"params":{}`, `,"params":{"name":"x","arguments":[]}`, `,"params":{"name":"x","arguments":"y"}`} {
		got := ask(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call"`+params+`}`)
		if e, _ := got["error"].(map[string]any); e == nil || e["code"] != -32602.0 {
			t.Errorf("tools/call%s: %v", params, got)
		}
	}
}

func TestACancelledCallStopsAndGetsNoAnswer(t *testing.T) {
	started, stopped, acted := make(chan struct{}), make(chan struct{}), make(chan struct{}, 9)
	s := server(t, tool("ab_lock", func(ctx context.Context, a Args) (Result, error) {
		acted <- struct{}{}
		if a.True("try") {
			return Say("now"), nil
		}
		close(started)
		select {
		case <-ctx.Done():
			close(stopped)
		case <-time.After(5 * time.Second):
		}
		return Say("late"), ctx.Err()
	}))
	answer := make(chan []byte)
	go func() {
		answer <- s.Respond(t.Context(), []byte(`{"id":5,"method":"tools/call","params":{"name":"ab_lock","arguments":{}}}`))
	}()
	<-started
	if out := s.Respond(t.Context(), []byte(`{"method":"notifications/cancelled","params":{"requestId":5}}`)); out != nil {
		t.Errorf("a notification was answered: %s", out)
	}
	if out := <-answer; out != nil {
		t.Errorf("a cancelled call was answered: %s", out)
	}
	select {
	case <-stopped:
	default:
		t.Error("the tool was not told")
	}
	<-acted
	// The backend hands each request to its own goroutine, so a cancellation
	// can be read first.
	s.Respond(t.Context(), []byte(`{"method":"notifications/cancelled","params":{"requestId": "six" }}`))
	if out := s.Respond(t.Context(), []byte(`{"id":"six","method":"tools/call","params":{"name":"ab_lock","arguments":{"try":true}}}`)); out != nil || len(acted) != 0 {
		t.Errorf("a call cancelled before it began acted %d times and answered %s", len(acted), out)
	}
	if out := s.Respond(t.Context(), []byte(`{"id":"seven","method":"tools/call","params":{"name":"ab_lock","arguments":{"try":true}}}`)); !strings.Contains(string(out), "now") {
		t.Errorf("another call: %s", out)
	}
	for i := range 1000 {
		s.Respond(t.Context(), fmt.Appendf(nil, `{"method":"notifications/cancelled","params":{"requestId":%d}}`, i+100))
	}
	if len(s.ended) > earlyMost || len(s.calls) != 0 {
		t.Errorf("kept %d cancelled ids and %d calls", len(s.ended), len(s.calls))
	}
}

type faulty struct{}

func (faulty) List(context.Context) ([]any, error)       { panic("what a peer wrote") }
func (faulty) Templates(context.Context) ([]any, error)  { panic("what a peer wrote") }
func (faulty) Read(context.Context, string) (any, error) { panic("what a peer wrote") }

func TestAFaultInAResourceIsThatRequestsAnswer(t *testing.T) {
	var log string
	s := server(t, Options{Resources: faulty{}, Log: func(f string, a ...any) { log += fmt.Sprintf(f, a...) }})
	for _, method := range []string{"resources/list", "resources/templates/list", "resources/read"} {
		log = ""
		got := string(s.Respond(t.Context(), fmt.Appendf(nil, `{"id":1,"method":%q,"params":{"uri":"x://y"}}`, method)))
		if !strings.Contains(got, `"code":-32603`) || strings.Contains(got+log, "what a peer wrote") || !strings.Contains(log, "fault in "+method+": string") {
			t.Errorf("%s: answer %s\nlog %s", method, got, log)
		}
	}
}

func TestAFaultInAToolIsThatCallsAnswer(t *testing.T) {
	var log string
	o := tool("ab_lock", func(context.Context, Args) (Result, error) { panic("what a peer wrote") })
	o.Log = func(f string, a ...any) { log += fmt.Sprintf(f, a...) }
	got := string(server(t, o).Respond(t.Context(), []byte(`{"id":1,"method":"tools/call","params":{"name":"ab_lock"}}`)))
	if !strings.Contains(got, `"isError":true`) || strings.Contains(got+log, "what a peer wrote") || !strings.Contains(log, "fault in ab_lock: string") {
		t.Errorf("answer %s\nlog %s", got, log)
	}
}

func TestARefusedSessionUsesNoTool(t *testing.T) {
	acted, why := false, "the name is read elsewhere"
	o := tool("ab_lock", func(context.Context, Args) (Result, error) { acted = true; return Say("ok"), nil })
	o.Refuse = func() string { return why }
	s, line := server(t, o), []byte(`{"id":1,"method":"tools/call","params":{"name":"ab_lock"}}`)
	if got := string(s.Respond(t.Context(), line)); acted || !strings.Contains(got, `"Error: the name is read elsewhere"`) {
		t.Errorf("acted %v: %s", acted, got)
	}
	why = ""
	if got := string(s.Respond(t.Context(), line)); !acted || !strings.Contains(got, `"ok"`) {
		t.Errorf("acted %v: %s", acted, got)
	}
}

func TestErrorsAreToldAsTodaysFaceTellsThem(t *testing.T) {
	for want, err := range map[string]error{
		"name is required":               BadArgs{"name is required"},
		"bus said 403 (acl): no":         fmt.Errorf("x: %w", &busclient.Refusal{Status: 403, Kind: "acl", Text: "no"}),
		"bus said 404: none":             &busclient.Refusal{Status: 404, Text: "none"},
		"Error: the file does not exist": errors.New("the file does not exist"),
	} {
		if got := ErrorText(err); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestArguments(t *testing.T) {
	var a Args
	if err := json.Unmarshal([]byte(`{"s":"x","blank":" ","empty":"","n":5,"null":null,"yes":true,"no":"true"}`), &a); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		f    func(string) (string, error)
		key  string
		want string
	}{
		{a.Need, "s", "x"}, {a.Need, "blank", "!blank is required and must be a non-empty string"}, {a.Need, "n", "!n is required and must be a non-empty string"},
		{a.Need, "none", "!none is required and must be a non-empty string"},
		{a.Maybe, "s", "x"}, {a.Maybe, "blank", " "}, {a.Maybe, "empty", ""}, {a.Maybe, "null", ""}, {a.Maybe, "none", ""}, {a.Maybe, "n", "!n must be a string"},
		{a.NonEmpty, "s", "x"}, {a.NonEmpty, "none", ""}, {a.NonEmpty, "empty", "!empty must be a non-empty string when present"},
	} {
		got, err := c.f(c.key)
		if err != nil {
			got = "!" + err.Error()
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.key, got, c.want)
		}
	}
	if !a.True("yes") || a.True("no") || a.True("none") {
		t.Error("only true itself is true")
	}
}

func TestADaemonsAnswerIsSpelledAsJavaScriptSpellsIt(t *testing.T) {
	for raw, want := range map[string]string{
		``: "null", ` null `: "null", `true`: "true",
		"{ \"z\": 1,\n \"a\": [ 1, {}, [] ] }":                  `{"z":1,"a":[1,{},[]]}`,
		`{"n":9007199254740993,"f":1.50,"e":1e3,"z":-0}`:        `{"n":9007199254740993,"f":1.5,"e":1000,"z":0}`,
		`"\u003ca\u003e \u2028 \u0001 \b\f\n\r\t \" \\ \u00e9"`: "\"<a> \u2028 \\u0001 \\b\\f\\n\\r\\t \\\" \\\\ é\"",
	} {
		r, err := SayJSON(json.RawMessage(raw))
		if err != nil || string(r.Content[0].(Text)) != want {
			t.Errorf("%s: %v %v, want %s", raw, r.Content, err, want)
		}
	}
	if _, err := SayJSON(json.RawMessage(`{"a":`)); err == nil {
		t.Error("half an answer was passed on")
	}
}
