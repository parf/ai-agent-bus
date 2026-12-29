package codex

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher"
	"golang.org/x/net/websocket"
)

func testPanel(t *testing.T, says func(ws *websocket.Conn, id int, method string)) *panel {
	t.Helper()
	p := &panel{Runtime: NewRuntime("", "", Args{}, nil, nil, nil)}
	p.mark = func(string) {}
	p.keep("tui")
	var err error
	p.client, err = dial(t.Context(), answering(t, says), p.toldPanel, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}

func reply(ws *websocket.Conn, id int, result string) {
	ws.Write(fmt.Appendf(nil, `{"id":%d,"result":%s}`, id, result))
}

func TestPanelCatchUp(t *testing.T) {
	for _, when := range []string{"finished", "ending", "running"} {
		t.Run(when, func(t *testing.T) {
			starts := 0
			p := testPanel(t, func(ws *websocket.Conn, id int, method string) {
				emit := func(method, data string) {
					ws.Write(fmt.Appendf(nil, `{"method":"%s","params":{"threadId":"tui","turnId":"one",%s}}`, method, data))
				}
				end := func() {
					emit("item/started", `"item":{"type":"agentMessage","id":"a"}`)
					emit("item/completed", `"item":{"type":"agentMessage","id":"a","text":"first"}`)
					emit("turn/completed", `"turn":{"id":"one","status":"completed"}`)
				}
				switch method {
				case "turn/start":
					starts++
					if starts == 1 {
						reply(ws, id, `{"turn":{"id":"one"}}`)
						return
					}
					reply(ws, id, `{"turn":{"id":"two"}}`)
					ws.Write([]byte(`{"method":"item/started","params":{"threadId":"tui","turnId":"two","item":{"type":"userMessage","clientId":"agent-bus:next"}}}`))
					ws.Write([]byte(`{"method":"item/started","params":{"threadId":"tui","turnId":"two","item":{"type":"agentMessage","id":"b"}}}`))
					ws.Write([]byte(`{"method":"item/completed","params":{"threadId":"tui","turnId":"two","item":{"type":"agentMessage","id":"b","text":"second"}}}`))
					ws.Write([]byte(`{"method":"turn/completed","params":{"threadId":"tui","turn":{"id":"two","status":"completed"}}}`))
				case "thread/resume":
					emit("turn/started", `"turn":{"id":"one"}`)
					ws.Write(yes(id))
				case "thread/turns/list":
					if when == "finished" {
						reply(ws, id, `{"data":[{"id":"other","status":"completed","items":[{"type":"userMessage","clientId":"else"},{"type":"agentMessage","id":"a","text":"wrong"}]},{"id":"one","status":"completed","items":[{"type":"userMessage","clientId":"agent-bus:q"},{"type":"agentMessage","id":"a","text":"draft"},{"type":"agentMessage","id":"f","phase":"final_answer","text":"first"}]}]}`)
						return
					}
					if when == "ending" {
						end()
					}
					reply(ws, id, `{"data":[{"id":"one","status":"inProgress","items":[{"type":"userMessage","clientId":"agent-bus:q"}]}]}`)
				case "initialize", "thread/compact/start":
					ws.Write(yes(id))
				case "initialized":
				default:
					t.Errorf("unexpected %s", method)
					ws.Close()
				}
			})
			for _, q := range []struct{ id, want string }{{"q", "first"}, {"next", "second"}} {
				answers := make(chan string, 2)
				err := p.Ask(t.Context(), launcher.Message{ID: q.id}, func(text string, err error) {
					if err != nil {
						text = err.Error()
					}
					answers <- text
				})
				if err != nil {
					t.Fatal(err)
				}
				if when == "running" && q.id == "q" {
					if p.Compact(t.Context()) == nil {
						t.Fatal("compacted an active turn")
					}
					p.toldPanel("item/started", []byte(`{"threadId":"tui","turnId":"one","item":{"type":"agentMessage","id":"a"}}`))
					p.toldPanel("item/completed", []byte(`{"threadId":"tui","turnId":"one","item":{"type":"agentMessage","id":"a","text":"first"}}`))
					p.toldPanel("turn/completed", []byte(`{"threadId":"tui","turn":{"id":"one","status":"completed"}}`))
				}
				select {
				case got := <-answers:
					if got != q.want {
						t.Fatalf("got %q, want %q", got, q.want)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("no answer")
				}
			}
			if err := p.Compact(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPanelBoundaries(t *testing.T) {
	for _, other := range []bool{false, true} {
		p := &panel{Runtime: NewRuntime("", "", Args{}, nil, nil, nil)}
		p.mark = func(string) {}
		p.keep("tui")
		done := make(chan string, 1)
		p.pending = &prompt{client: "ours", turn: "one", finish: func(text string, err error) {
			if errors.Is(err, launcher.ErrUnknown) {
				text = "unknown"
			}
			done <- text
		}}
		emit := func(method, item string) {
			p.toldPanel(method, fmt.Appendf(nil, `{"threadId":"tui","turnId":"one","item":%s}`, item))
		}
		p.toldPanel("item/started", []byte(`{"threadId":"else","turnId":"one","item":{"type":"userMessage","clientId":"ours"}}`))
		emit("item/started", `{"type":"userMessage","clientId":"previous"}`)
		emit("item/started", `{"type":"agentMessage","id":"old"}`)
		emit("item/started", `{"type":"userMessage","clientId":"ours"}`)
		emit("item/completed", `{"type":"agentMessage","id":"old","text":"wrong"}`)
		emit("item/started", `{"type":"agentMessage","id":"a"}`)
		emit("item/started", `{"type":"agentMessage","id":"b"}`)
		emit("item/agentMessage/delta", `{"type":"agentMessage","id":"a","text":"preview"}`)
		emit("item/completed", `{"type":"agentMessage","id":"b","text":"last"}`)
		emit("item/completed", `{"type":"agentMessage","id":"a","text":"first"}`)
		p.toldPanel("turn/completed", []byte(`{"threadId":"tui","turn":{"id":"another","status":"completed"}}`))
		if p.pending == nil {
			t.Fatal("partial answer")
		}
		want := "first\n\nlast"
		if other {
			emit("item/started", `{"type":"userMessage","clientId":"person"}`)
			want = "unknown"
		}
		for range 2 {
			p.toldPanel("turn/completed", []byte(`{"threadId":"tui","turn":{"id":"one","status":"completed"}}`))
		}
		select {
		case got := <-done:
			if got != want {
				t.Fatalf("got %q want %q", got, want)
			}
		case <-time.After(time.Second):
			t.Fatal("no completion")
		}
	}
}

func TestPanelStop(t *testing.T) {
	for _, mode := range []string{"idle", "refused", "still active", "unrelated"} {
		t.Run(mode, func(t *testing.T) {
			interrupts := make(chan int, 5)
			p := testPanel(t, func(ws *websocket.Conn, id int, method string) {
				idle := mode == "idle" && len(interrupts) > 0
				switch method {
				case "initialize":
					ws.Write(yes(id))
				case "initialized":
				case "turn/start":
					reply(ws, id, `{"turn":{"id":"running"}}`)
				case "thread/read":
					if idle {
						reply(ws, id, `{"thread":{"status":{"type":"idle"}}}`)
					} else {
						reply(ws, id, `{"thread":{"status":{"type":"active"}}}`)
					}
				case "thread/turns/list":
					switch {
					case idle:
						reply(ws, id, `{"data":[]}`)
					case mode == "unrelated":
						reply(ws, id, `{"data":[{"id":"other","status":"inProgress"}]}`)
					default:
						reply(ws, id, `{"data":[{"id":"running","status":"inProgress"}]}`)
					}
				case "turn/interrupt":
					interrupts <- id
					if mode == "refused" {
						ws.Write(fmt.Appendf(nil, `{"id":%d,"error":{"code":-32600,"message":"refused"}}`, id))
					} else {
						ws.Write(yes(id))
					}
				default:
					t.Errorf("unexpected %s", method)
					ws.Close()
				}
			})
			p.watched = true
			if err := p.Ask(t.Context(), launcher.Message{ID: "q"}, func(string, error) {}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 450*time.Millisecond)
			defer cancel()
			if p.Stop(ctx, "old") == nil {
				t.Fatal("accepted stale stop")
			}
			err := p.Stop(ctx, "q")
			if (err == nil) != (mode == "idle") {
				t.Fatalf("stop: %v", err)
			}
			if mode == "refused" && !errors.As(err, new(*Refused)) {
				t.Fatalf("lost refusal: %v", err)
			}
			want := 1
			if mode == "unrelated" {
				want = 0
			}
			if len(interrupts) != want {
				t.Errorf("sent %d interrupts, want %d", len(interrupts), want)
			}
		})
	}
}

func TestPanelApprovals(t *testing.T) {
	for _, c := range []struct{ server, tool, want string }{
		{"agent-bus", "ab_reply", "accept"},
		{"agent-bus", "ab_bigfile_get", "decline"},
		{"agent-bus", "ab_bigfile_put", "decline"},
		{"else", "ab_reply", "decline"},
		{"agent-bus", "", "decline"},
	} {
		params := fmt.Appendf(nil, `{"serverName":%q,"_meta":{"codex_approval_kind":"mcp_tool_call","tool_name":%q}}`, c.server, c.tool)
		got := panelResponse(nil, "mcpServer/elicitation/request", params)
		if got["result"].(map[string]any)["action"] != c.want {
			t.Errorf("%s %s: %v", c.server, c.tool, got)
		}
	}
	if panelResponse(nil, "item/tool/requestUserInput", nil)["error"] == nil {
		t.Fatal("took a question for the person")
	}
}
