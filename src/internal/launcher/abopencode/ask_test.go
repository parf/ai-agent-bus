package abopencode

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher/asktest"
)

func TestAskAI(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b := asktest.Start(t, "opencode", bin)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin)
	cmd.Env, cmd.Dir = append(b.Env, "AB_OPENCODE_GO=ask"), b.Home
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	b.Exchange(t, "ses_panel", "how?", "the answer")
}

// This test program stands in for OpenCode at login, serve and the terminal.
func standIn(args []string) int {
	for _, key := range []string{"AGENT_BUS_TOKEN", "AGENT_BUS_NAME", "AGENT_BUS_SESSION_FILE", "AGENT_BUS_ADMIN_TOKEN", "AGENT_BUS_ASK_AI_BRIDGE"} {
		if os.Getenv(key) != "" {
			return 2
		}
	}
	switch args[0] {
	case "auth":
		fmt.Println(`[{"connections":[{"type":"credential"}]}]`)
		return 0
	case "--server":
		if len(args) != 4 || args[2] != "--session" || args[3] != "ses_panel" || os.Getenv("OPENCODE_CONFIG_CONTENT") != "" {
			return 3
		}
		for {
			if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), "done")); err == nil {
				return 0
			}
			time.Sleep(10 * time.Millisecond)
		}
	case "serve":
		var config struct {
			MCP struct{ Servers map[string]any }
		}
		if json.Unmarshal([]byte(os.Getenv("OPENCODE_CONFIG_CONTENT")), &config) != nil ||
			len(config.MCP.Servers) != 1 || config.MCP.Servers["agent-bus-ask-ai-client"] == nil {
			return 4
		}
		servePanel()
	}
	return 5
}

func servePanel() {
	questions := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pass, ok := r.BasicAuth(); !ok || pass != os.Getenv("OPENCODE_SERVER_PASSWORD") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /api/config", "GET /api/session/ses_panel/message?limit=100":
			fmt.Fprint(w, `{"data":[]}`)
		case "POST /api/session":
			fmt.Fprint(w, `{"data":{"id":"ses_panel"}}`)
		case "POST /api/session/ses_panel/prompt":
			var body struct {
				Delivery, Text string
				Metadata       map[string]string
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Delivery != "queue" || body.Metadata["source"] != "agent-bus" ||
				!strings.HasPrefix(body.Text, "Ask AI instructions: ") || !strings.HasSuffix(body.Text, "\n\nhow?") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			questions <- body.Metadata["message_id"]
			w.WriteHeader(http.StatusNoContent)
		case "GET /api/event":
			w.(http.Flusher).Flush()
			select {
			case id := <-questions:
				fmt.Fprintf(w, `data: {"type":"session.inbox.enqueued","data":{"sessionID":"ses_panel","inboxID":"i","item":{"payload":{"metadata":{"source":"agent-bus","message_id":%q}}}}}

data: {"type":"session.inbox.delivered","data":{"sessionID":"ses_panel","inboxID":"i"}}

data: {"type":"session.text.ended","data":{"sessionID":"ses_panel","assistantMessageID":"m","ordinal":0,"text":"the answer"}}

data: {"type":"session.execution.succeeded","data":{"sessionID":"ses_panel"}}

`, id)
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
			}
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	fmt.Println("server listening on", server.URL)
	select {}
}
