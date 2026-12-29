package abcodex

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher/asktest"
	"golang.org/x/net/websocket"
)

func TestAskCodex(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b := asktest.Start(t, "codex", exe)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Env = append(b.Env, "AB_CODEX_GO=1")
	cmd.Dir = b.Home
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cmd.Wait()
		}
	})
	b.Exchange(t, "tui", "how?", "the answer")
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

// The runner names this binary as Codex. Only its App Server gets the
// person's MCP. Neither child has a bus identity of its own.
func panelProgram(args []string) {
	for _, key := range []string{"AGENT_BUS_ASK_AI_BRIDGE", "AGENT_BUS_SESSION_FILE", "AGENT_BUS_TOKEN", "AGENT_BUS_NAME", "AGENT_BUS_ADMIN_TOKEN"} {
		if os.Getenv(key) != "" {
			panic(key)
		}
	}
	if slices.Equal(args, []string{"login", "status"}) {
		return
	}
	if args[0] != "app-server" {
		if !slices.Contains(args, "--remote") || slices.Contains(args, "resume") || strings.Contains(strings.Join(args, " "), "mcp_servers.") {
			panic("expected a new remote TUI")
		}
		os.WriteFile("opened", nil, 0600)
		for {
			if _, err := os.Stat("done"); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	line := strings.Join(args, " ")
	if !strings.Contains(line, "AGENT_BUS_MCP_PERSON=1") || !strings.Contains(line, "AGENT_BUS_ADDR="+os.Getenv("AGENT_BUS_ADDR")) || strings.Contains(line, "AGENT_BUS_TOKEN") {
		panic("expected the person's tools")
	}
	l, err := net.Listen("unix", strings.TrimPrefix(args[len(args)-1], "unix://"))
	if err != nil {
		panic(err)
	}
	http.Serve(l, websocket.Server{Handler: panelServer})
}

func panelServer(ws *websocket.Conn) {
	var client string
	for d := json.NewDecoder(ws); ; {
		var q struct {
			ID     int
			Method string
			Params struct {
				ThreadID, ClientUserMessageID, ItemsView string
				Input                                    []struct{ Text string }
				Capabilities                             struct{ OptOutNotificationMethods []string }
			}
		}
		if d.Decode(&q) != nil {
			return
		}
		p := q.Params
		if q.Method != "initialize" && q.Method != "initialized" && q.Method != "thread/loaded/list" && p.ThreadID != "tui" {
			panic("wrong thread")
		}
		var result any = struct{}{}
		switch q.Method {
		case "initialize":
			if slices.Contains(p.Capabilities.OptOutNotificationMethods, "item/started") {
				panic("missing client ID notifications")
			}
		case "initialized":
			continue
		case "thread/loaded/list":
			if _, err := os.Stat("opened"); err == nil {
				result = map[string]any{"data": []string{"tui"}}
			}
		case "thread/read":
			result = map[string]any{"thread": map[string]string{"id": "tui", "cwd": os.Getenv("HOME")}}
		case "turn/start":
			if client != "" || p.ClientUserMessageID != "agent-bus:ABCDEFGHIJKLMNOPQRSTUVWXYZ" || !strings.HasPrefix(p.Input[0].Text, "Ask AI instructions: ") || !strings.HasSuffix(p.Input[0].Text, "\n\nhow?") {
				panic("wrong question")
			}
			client = p.ClientUserMessageID
			result = map[string]any{"turn": map[string]string{"id": "first"}}
		case "thread/resume":
			if client == "" {
				panic("nothing to resume before the first question")
			}
		case "thread/turns/list":
			if p.ItemsView != "full" {
				panic("no history")
			}
			items := []any{map[string]string{"type": "userMessage", "clientId": client}, map[string]string{"type": "agentMessage", "id": "a", "text": "the answer"}}
			result = map[string]any{"data": []any{map[string]any{"id": "first", "status": "completed", "items": items}}}
		default:
			panic(q.Method)
		}
		websocket.JSON.Send(ws, map[string]any{"id": q.ID, "result": result})
	}
}
