package opencode

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher"
	"github.com/parf/ai-agent-bus/internal/runtimeserver"
)

func TestPanelQuestion(t *testing.T) {
	f := &fake{}
	a := &askRuntime{Runtime: &Runtime{client: client(t, f)}, session: "ses_1"}
	ctx := t.Context()
	var answers []string
	ask := func() error {
		return a.Ask(ctx, launcher.Message{ID: "job", Text: "how?"}, func(text string, err error) {
			if err != nil {
				t.Error(err)
			}
			answers = append(answers, text)
		})
	}
	emit := func(kind string, seq int, fields string) {
		t.Helper()
		var e event
		if err := json.Unmarshal([]byte(fmt.Sprintf(`{"type":"session.%s","durable":{"seq":%d},"data":{%s}}`, kind, seq, fields)), &e); err != nil {
			t.Fatal(err)
		}
		a.observe(e)
	}
	if ask() != launcher.ErrReconnecting || len(f.prompts) != 0 {
		t.Fatal("posted before the stream was ready")
	}
	a.connected = true
	if err := ask(); err != nil {
		t.Fatal(err)
	}
	const own = `"sessionID":"ses_1","inboxID":"i"`
	const item = `"sessionID":"ses_1","assistantMessageID":"m","ordinal":0`
	const enqueued = own + `,"item":{"payload":{"metadata":{"source":"agent-bus","message_id":"job"}}}`
	emit("inbox.enqueued", 1, enqueued)
	emit("inbox.delivered", 2, `"sessionID":"ses_1","inboxID":"other"`)
	emit("text.ended", 3, item+`,"text":"earlier"`)
	if a.Stop(ctx, "job") == nil || len(f.asked) != 1 {
		t.Fatal("interrupted the terminal's turn")
	}
	emit("inbox.delivered", 4, own)
	emit("text.started", 5, item)
	emit("text.delta", 6, item+`,"delta":"preview"`)
	emit("execution.succeeded", 50, `"sessionID":"other"`)
	emit("text.ended", 7, item+`,"text":"whole"`)
	emit("text.ended", 7, item+`,"text":"duplicate"`)
	if len(answers) != 0 {
		t.Fatal("answer before the turn ended")
	}
	emit("execution.succeeded", 8, own)
	emit("execution.succeeded", 9, own)
	if !slices.Equal(answers, []string{"whole"}) {
		t.Fatalf("answers %q", answers)
	}
	if err := ask(); err != nil {
		t.Fatal(err)
	}
	emit("inbox.enqueued", 10, enqueued)
	emit("inbox.delivered", 11, own)
	if a.Stop(ctx, "previous") == nil || len(f.asked) != 2 {
		t.Fatal("a late stop interrupted another question")
	}
	if err := a.Stop(ctx, "job"); err != nil {
		t.Fatal(err)
	}
	if err := a.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.asked[2:], []string{"POST /api/session/ses_1/interrupt?resume=false", "POST /api/experimental/session/ses_1/wait", "POST /api/session/ses_1/compact"}) {
		t.Errorf("asked %v", f.asked)
	}
}

// The stream ends after the prompt. On reconnect the terminal has
// already asked and received an answer of its own.
func TestPanelCatchUp(t *testing.T) {
	posted := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /api/event":
			w.(http.Flusher).Flush()
			select {
			case <-posted:
			case <-r.Context().Done():
			}
		case "POST /api/session/ses_1/prompt":
			close(posted)
		case "GET /api/session/ses_1/message?limit=100":
			select {
			case <-posted:
				fmt.Fprint(w, `{"data":[
					{"type":"idle","outcome":"succeeded"},
					{"type":"assistant","id":"b","time":{"completed":1},"content":[{"type":"text","text":"other answer"}],"finish":"stop"},
					{"type":"user","metadata":{"source":"agent-bus","message_id":"other"}},
					{"type":"assistant","id":"a","time":{"completed":1},"content":[{"type":"text","text":"recovered"}],"finish":"stop"},
					{"type":"user","metadata":{"source":"agent-bus","message_id":"job"}},
					{"type":"assistant","id":"old","time":{"completed":1},"content":[{"type":"text","text":"previous"}],"finish":"stop"}
				]}`)
			default:
				fmt.Fprint(w, `{"data":[]}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	a := &askRuntime{Runtime: &Runtime{client: New(server.URL, password, func() error { return nil }), state: func(string) {}}, session: "ses_1", ready: make(chan struct{})}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go a.watch(ctx)
	if _, err := a.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	answer := make(chan string, 1)
	if err := a.Ask(ctx, launcher.Message{ID: "job"}, func(text string, err error) { answer <- text }); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-answer:
		if got != "recovered" {
			t.Errorf("got %q", got)
		}
	case <-ctx.Done():
		t.Fatal("lost answer")
	}
}

func TestPanelServerOnly(t *testing.T) {
	const secret = "fixture-only"
	c := launcher.AskConfig{
		Program:   []string{"/interpreter", "/opencode"},
		Env:       []string{"HOME=/home/me"},
		ServerEnv: []string{"HOME=/home/me", "AGENT_BUS_ADMIN_TOKEN=" + secret},
	}
	a := NewAskRuntime(c).(*askRuntime)
	a.server = &runtimeserver.Server{URL: "http://127.0.0.1:4096"}
	cmd, err := a.Command(launcher.Session{ID: "ses_1"}, []string{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cmd.Args[:2], c.Program) {
		t.Fatal("lost the checked interpreter")
	}
	for _, values := range [][]string{cmd.Args, cmd.Env, Serve(a.program)} {
		if strings.Contains(strings.Join(values, " "), secret) {
			t.Fatal("server-only setting reached the terminal or a command line")
		}
	}
}
