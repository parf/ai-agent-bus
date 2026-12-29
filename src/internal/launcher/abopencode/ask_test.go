package abopencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher"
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

// TestAskAIRapidRestarts starts and stops ten times in a row, with the name
// lock of the start before still held while the next one runs, the way a
// stopping launcher holds it; the holder frees it slowly, and every restart
// comes ready. Then a separate start meets a lock that stays held, and the
// panel hears the claim's refusal over the bridge instead of a session that
// merely closed.
func TestAskAIRapidRestarts(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const released = 250 * time.Millisecond
	hold := func(b *asktest.Bridge) (string, *launcher.Locks) {
		var name string
		for _, set := range b.Env {
			if v, ok := strings.CutPrefix(set, "AGENT_BUS_NAME="); ok {
				name = "bus:" + v
			}
		}
		bindings, err := launcher.OpenBindings(filepath.Join(b.Home, ".local/state/agent-bus/sessions"), "opencode")
		if err != nil {
			t.Fatal(err)
		}
		locks, err := launcher.OpenLocks(bindings)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := locks.Lock(name); err != nil {
			t.Fatal(err)
		} else if !ok {
			t.Fatal("the stand-in holder did not get the name lock")
		}
		t.Cleanup(func() { locks.Close() })
		return name, locks
	}
	start := func(b *asktest.Bridge) (*exec.Cmd, context.CancelFunc, net.Conn) {
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		cmd := exec.CommandContext(ctx, bin)
		cmd.Env, cmd.Dir = append(b.Env, "AB_OPENCODE_GO=ask"), b.Home
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		conn, err := b.AcceptRaw(time.Now().Add(20 * time.Second))
		if err != nil {
			cancel()
			cmd.Wait()
			t.Fatalf("no bridge connection: %v", err)
		}
		return cmd, cancel, conn
	}
	for i := range 10 {
		b := asktest.Start(t, "opencode", bin)
		name, locks := hold(b)
		go func() { time.Sleep(released); locks.Unlock(name) }()
		cmd, cancel, conn := start(b)
		var p struct{ Kind, ID, Text string }
		if err := json.NewDecoder(conn).Decode(&p); err != nil {
			conn.Close()
			cancel()
			cmd.Wait()
			t.Fatalf("restart %d: no packet over the bridge: %v", i+1, err)
		}
		if p.Kind != "ready" {
			conn.Close()
			cancel()
			cmd.Wait()
			t.Fatalf("restart %d: expected ready over the bridge, got %+v", i+1, p)
		}
		if err := os.WriteFile(filepath.Join(b.Home, "done"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		// A bridge that closes while the launcher ends can stop it: a
		// successful restart ends by itself or by that forced stop.
		if err := cmd.Wait(); err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 143 {
				t.Fatalf("restart %d: the launcher did not end cleanly: %v", i+1, err)
			}
		}
		cancel()
		conn.Close()
	}
	// A lock that stays held: the start refuses, and the bridge carries why.
	b := asktest.Start(t, "opencode", bin)
	hold(b)
	cmd, cancel, conn := start(b)
	var p struct{ Kind, ID, Text string }
	if err := json.NewDecoder(conn).Decode(&p); err != nil {
		conn.Close()
		cmd.Wait()
		cancel()
		t.Fatalf("held lock: no packet over the bridge: %v", err)
	}
	if p.Kind != "unavailable" || p.Text != "session bus identity is already launched" {
		conn.Close()
		cmd.Wait()
		cancel()
		t.Fatalf("held lock: expected the claim's refusal over the bridge, got %+v", p)
	}
	// The refusal process ends by itself; the cancel only tidies.
	waitErr := cmd.Wait()
	conn.Close()
	cancel()
	var exit *exec.ExitError
	if !errors.As(waitErr, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("held lock: the start did not refuse: %v", waitErr)
	}
}

// heldName is the bus name lock the holder of b's start holds.
func heldName(b *asktest.Bridge) string {
	for _, set := range b.Env {
		if v, ok := strings.CutPrefix(set, "AGENT_BUS_NAME="); ok {
			return "bus:" + v
		}
	}
	return ""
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
