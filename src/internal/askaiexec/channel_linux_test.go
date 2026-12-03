package askaiexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"
)

const (
	fixtureProtocol = "2025-11-25"
	fixtureTurn     = "S2-confinement-turn"
	fixtureMarker   = "T73-BOUND-CHANNEL"
)

type fixturePacket struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
	Text string `json:"text,omitempty"`
}

type fixtureRPC struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      int            `json:"id,omitempty"`
	Method  string         `json:"method,omitempty"`
	Params  map[string]any `json:"params,omitempty"`
	Result  map[string]any `json:"result,omitempty"`
}

// Fake Claude starts the mounted shim only when the launch selects the
// approved plugin and the same policy file that permits it on the host.
func exerciseChannel() error {
	pos := slices.Index(os.Args, "--channels")
	if pos < 0 || pos+1 == len(os.Args) || os.Args[pos+1] != "plugin:agent-bus@agent-bus-local" {
		return errors.New("Claude did not select the approved channel")
	}
	if os.Getenv("MCP_PROTOCOL_NEGOTIATION") != "legacy" {
		return errors.New("Claude did not select legacy MCP negotiation")
	}
	policy, err := os.ReadFile("/etc/claude-code/managed-settings.json")
	if err != nil || string(policy) != fixtureManagedJSON {
		return errors.New("Claude cannot read the managed channel allowlist")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/opt/ask-ai/agent-bus-mcp", "channel")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer cmd.Wait()
	defer in.Close()

	encoder, decoder := json.NewEncoder(in), json.NewDecoder(out)
	exchange := func(req fixtureRPC, receive bool) (fixtureRPC, error) {
		req.JSONRPC = "2.0"
		var reply fixtureRPC
		err := encoder.Encode(req)
		if err == nil && receive {
			err = decoder.Decode(&reply)
		}
		return reply, err
	}
	init, err := exchange(fixtureRPC{ID: 1, Method: "initialize", Params: map[string]any{
		"protocolVersion": fixtureProtocol, "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "Claude fixture", "version": "1"},
	}}, true)
	capabilities, _ := init.Result["capabilities"].(map[string]any)
	experimental, _ := capabilities["experimental"].(map[string]any)
	if err != nil || init.Result["protocolVersion"] != fixtureProtocol || experimental["claude/channel"] == nil {
		return fmt.Errorf("legacy channel initialize: %+v (%v)", init, err)
	}
	if _, err := exchange(fixtureRPC{Method: "notifications/initialized"}, false); err != nil {
		return err
	}
	tools, err := exchange(fixtureRPC{ID: 2, Method: "tools/list"}, true)
	if err != nil || tools.ID != 2 || tools.Result["tools"] == nil {
		return fmt.Errorf("channel tools/list: %+v (%v)", tools, err)
	}

	var pushed fixtureRPC
	err = decoder.Decode(&pushed)
	meta, _ := pushed.Params["meta"].(map[string]any)
	if err != nil || pushed.Method != "notifications/claude/channel" || pushed.Params["content"] != fixtureMarker || meta["reply_id"] != fixtureTurn {
		return fmt.Errorf("channel push marker: %+v (%v)", pushed, err)
	}
	reply, err := exchange(fixtureRPC{ID: 3, Method: "tools/call", Params: map[string]any{
		"name": "reply", "arguments": map[string]any{"reply_id": fixtureTurn, "text": "Observed " + fixtureMarker},
	}}, true)
	if err != nil || reply.ID != 3 || reply.Result["isError"] == true {
		return fmt.Errorf("channel reply: %+v (%v)", reply, err)
	}
	return nil
}

// The fake installed channel implements the fixture subset of the S1 stdio
// and bridge wire. It runs in a separate exec inside the real sandbox.
func runFixtureChannel() error {
	if !slices.Equal(os.Args, []string{"/opt/ask-ai/agent-bus-mcp", "channel"}) {
		return fmt.Errorf("unexpected channel executable argv: %q", os.Args)
	}
	bridge, err := net.DialTimeout("unix", os.Getenv("AGENT_BUS_ASK_AI_BRIDGE"), time.Second)
	if err != nil {
		return err
	}
	defer bridge.Close()
	bridge.SetDeadline(time.Now().Add(3 * time.Second))
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	next := func(method string) (fixtureRPC, error) {
		var req fixtureRPC
		if err := decoder.Decode(&req); err != nil {
			return req, err
		}
		if req.JSONRPC != "2.0" || req.Method != method {
			return req, fmt.Errorf("channel got %q, want %q", req.Method, method)
		}
		return req, nil
	}
	req, err := next("initialize")
	if err != nil || req.Params["protocolVersion"] != fixtureProtocol {
		return errors.New("channel requires legacy initialize")
	}
	if err := encoder.Encode(fixtureRPC{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
		"protocolVersion": fixtureProtocol, "capabilities": map[string]any{"experimental": map[string]any{"claude/channel": map[string]any{}}},
	}}); err != nil {
		return err
	}
	if _, err := next("notifications/initialized"); err != nil {
		return err
	}
	req, err = next("tools/list")
	if err != nil {
		return err
	}
	if err := encoder.Encode(fixtureRPC{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
		"tools": []map[string]string{{"name": "reply"}},
	}}); err != nil {
		return err
	}
	send, receive := json.NewEncoder(bridge), json.NewDecoder(bridge)
	if err := send.Encode(fixturePacket{Kind: "ready"}); err != nil {
		return err
	}
	var prompt fixturePacket
	if err := receive.Decode(&prompt); err != nil || prompt.Kind != "prompt" {
		return fmt.Errorf("fixture bridge prompt: %+v (%v)", prompt, err)
	}
	if err := encoder.Encode(fixtureRPC{JSONRPC: "2.0", Method: "notifications/claude/channel", Params: map[string]any{
		"content": prompt.Text, "meta": map[string]any{"reply_id": prompt.ID},
	}}); err != nil {
		return err
	}
	req, err = next("tools/call")
	args, _ := req.Params["arguments"].(map[string]any)
	body, _ := args["text"].(string)
	if err != nil || req.Params["name"] != "reply" || args["reply_id"] != prompt.ID || body == "" {
		return fmt.Errorf("fixture channel could not reply: %+v (%v)", req, err)
	}
	if err := send.Encode(fixturePacket{Kind: "answer", ID: prompt.ID, Text: body}); err != nil {
		return err
	}
	return encoder.Encode(fixtureRPC{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"isError": false}})
}

func channelFixture(t *testing.T, socket string) <-chan error {
	t.Helper()
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	result := make(chan error, 1)
	go func() { result <- bridgeExchange(listener) }()
	return result
}

func bridgeExchange(listener net.Listener) error {
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	read, write := json.NewDecoder(conn), json.NewEncoder(conn)
	var got fixturePacket
	if err := read.Decode(&got); err != nil || got != (fixturePacket{Kind: "ready"}) {
		return fmt.Errorf("bridge readiness: %+v (%v)", got, err)
	}
	if err := write.Encode(fixturePacket{Kind: "prompt", ID: fixtureTurn, Text: fixtureMarker}); err != nil {
		return err
	}
	want := fixturePacket{Kind: "answer", ID: fixtureTurn, Text: "Observed " + fixtureMarker}
	if err := read.Decode(&got); err != nil || got != want {
		return fmt.Errorf("bridge answer: %+v want %+v (%v)", got, want, err)
	}
	return nil
}
