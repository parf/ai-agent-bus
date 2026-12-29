package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
)

func channelInstructions() string {
	docs := "The AgentBus documentation is at https://github.com/parf/ai-agent-bus/tree/main/docs: docs/user/ask-ai.md is the Ask AI guide and docs/00-overview.md the map."
	if d := os.Getenv("AGENT_BUS_ASK_AI_DOCS"); filepath.IsAbs(d) && d == filepath.Clean(d) {
		docs = "The AgentBus documentation is installed at " + d + ": " + d + "/user/ask-ai.md is the Ask AI guide and " + d + "/00-overview.md the map. Read them before answering how AgentBus works."
	}
	return askInstructions + " " + docs + " For each Ask AI channel question, send your complete answer to the panel using the reply tool with its reply_id. " + postHint
}

// AskChannel serves Claude's plugin on stdio. The channel knows only the
// bridge socket. Losing either side ends the connection.
func AskChannel(path string, in io.Reader, out io.Writer) error {
	if !filepath.IsAbs(path) {
		return errors.New("Ask AI requires its private channel bridge")
	}
	conn, err := net.Dial("unix", path)
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	toRunner := json.NewEncoder(conn)
	toClaude := json.NewEncoder(out)
	pending := ""
	server := mcp.ReplyChannel(channelInstructions(), func(a mcp.Args) mcp.Result {
		id, _ := a.Need("reply_id")
		text, err := a.Need("text")
		if pending == "" || pending != id || err != nil || len(text) > 16000 {
			return mcp.Fail("Reply to the current Ask AI question, with its reply ID and at most 16000 bytes of text.")
		}
		pending = ""
		if toRunner.Encode(askai.Packet{Kind: "answer", ID: id, Text: text}) != nil {
			conn.Close()
			return mcp.Fail("The runner connection is gone.")
		}
		return mcp.Say("Answer sent to the runner.")
	})
	requests := messages[json.RawMessage](ctx, in)
	prompts := messages[askai.Packet](ctx, conn)
	initialized, ready := false, false
	for {
		select {
		case req, ok := <-requests:
			if !ok {
				return nil
			}
			var q struct {
				Method string
				ID     json.RawMessage
			}
			json.Unmarshal(req, &q)
			if q.Method == "notifications/initialized" {
				initialized = true
			}
			if reply := server.Respond(ctx, req); reply != nil {
				if err := toClaude.Encode(json.RawMessage(reply)); err != nil {
					return err
				}
				if initialized && !ready && q.Method == "tools/list" && len(q.ID) > 0 {
					if err := toRunner.Encode(askai.Packet{Kind: "ready"}); err != nil {
						return err
					}
					ready = true
				}
			}
		case p, ok := <-prompts:
			if !ok {
				return nil
			}
			if !ready || p.Kind != "prompt" || strings.TrimSpace(p.ID) == "" {
				return errors.New("unexpected question on the Ask AI bridge")
			}
			pending = p.ID
			notice := map[string]any{"jsonrpc": "2.0", "method": "notifications/claude/channel", "params": map[string]any{"content": p.Text, "meta": map[string]string{"from": "ask-ai", "reply_id": p.ID}}}
			if err := toClaude.Encode(notice); err != nil {
				return err
			}
		}
	}
}

func messages[T any](ctx context.Context, r io.Reader) <-chan T {
	ch := make(chan T)
	go func() {
		defer close(ch)
		dec := json.NewDecoder(r)
		for {
			var v T
			if dec.Decode(&v) != nil {
				return
			}
			select {
			case ch <- v:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch
}
