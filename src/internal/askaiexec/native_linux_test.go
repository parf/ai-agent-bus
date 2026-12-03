package askaiexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Run with the installed runtime paths supplied explicitly. Both binaries run
// in the real launcher with dedicated scratch profiles. Only the fixture's
// HTTP server can be reached through the test policy.
func TestNativeAskAIFixtures(t *testing.T) {
	bins := map[Runtime]string{
		Codex: os.Getenv("ASK_AI_TEST_CODEX_BIN"), OpenCode: os.Getenv("ASK_AI_TEST_OPENCODE_BIN"),
	}
	if bins[Codex] == "" && bins[OpenCode] == "" {
		t.Skip("set ASK_AI_TEST_CODEX_BIN or ASK_AI_TEST_OPENCODE_BIN to run the confined native fixture")
	}
	dir := testScratch(t)
	adapter := filepath.Join(dir, "agent-bus-ts")
	build := exec.Command("bun", "build", "--compile", "../../ts-main.ts", "--outfile", adapter, "--env", "AGENT_BUS_BUILD_*")
	build.Env = append(os.Environ(), "AGENT_BUS_BUILD_VERSION=fixture")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building Ask AI fixture adapter: %v: %s", err, out)
	}
	for _, runtime := range []Runtime{Codex, OpenCode} {
		if bins[runtime] == "" {
			continue
		}
		t.Run(string(runtime), func(t *testing.T) {
			testNativeAskAI(t, runtime, bins[runtime], adapter)
		})
	}
}

func testNativeAskAI(t *testing.T, runtime Runtime, executable, adapter string) {
	dir := testScratch(t)
	profile := filepath.Join(dir, "profile")
	if err := os.Mkdir(profile, 0700); err != nil {
		t.Fatal(err)
	}
	if runtime == Codex {
		policy := codexPolicy
		t.Cleanup(func() { codexPolicy = policy })
		codexPolicy = []byte("model = \"fixture\"\nmodel_provider = \"fixture\"\n" + string(policy) +
			"\n[model_providers.fixture]\nname = \"Fixture\"\nbase_url = \"http://fixture.example/v1\"\nwire_api = \"responses\"\n")
		if err := os.WriteFile(filepath.Join(profile, "auth.json"), []byte(`{"OPENAI_API_KEY":"synthetic-fixture-only"}`), 0600); err != nil {
			t.Fatal(err)
		}
	} else {
		policy := openCodePolicy
		t.Cleanup(func() { openCodePolicy = policy })
		var config map[string]any
		if err := json.Unmarshal(policy, &config); err != nil {
			t.Fatal(err)
		}
		config["model"] = "fixture/test"
		config["providers"] = json.RawMessage(`{"fixture":{"name":"Fixture","package":"@opencode/ai/providers/openai-compatible","settings":{"baseURL":"http://fixture.example/v1","apiKey":"synthetic-fixture-only"},"models":{"test":{"name":"Fixture","limit":{"context":100000,"output":10000}}}}}`)
		var err error
		openCodePolicy, err = json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(profile, "opencode"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(profile, "opencode/profile-canary.txt"), []byte(privateProfileCanary), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(profile, "opencode/auth.json"), []byte(`{"openai":{"type":"api","key":"synthetic-fixture-only"}}`), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// A config.toml that named a profile would make <profile>.config.toml a sink.
	if runtime == Codex && regexp.MustCompile(`(?m)^\s*profile\s*=`).Match(codexPolicy) {
		t.Fatal("the Codex policy names a profile; its config file is then a sink the session can write")
	}
	// The runner's placeholders: the real CLI must run with every sink read-only.
	for _, sink := range Sinks(runtime) {
		path := filepath.Join(SessionRoot(runtime, profile), sink.Path)
		var err error
		if sink.Dir {
			err = os.Mkdir(path, 0700)
		} else if sink.Path == "hooks.json" {
			err = os.WriteFile(path, []byte("{}\n"), 0600)
		} else {
			err = os.WriteFile(path, nil, 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}

	var calls atomic.Int32
	var validTools atomic.Bool
	tools := nativeFixtureTools{runtime: runtime}
	const marker = "ask ai native fixture answer"
	const prefix = "ask ai native"
	const prompt = "S4-PUSH-FIXTURE"
	const terminalPrompt = "S4-TERMINAL-HOLD"
	const panelPrompt = "S4-PANEL-NEXT"
	const nextAnswer = "ask ai native second answer"
	held, release := make(chan struct{}), make(chan struct{})
	var hold, finishHold sync.Once
	releaseFirst := func() { finishHold.Do(func() { close(release) }) }
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/responses", "/v1/chat/completions":
			calls.Add(1)
		case "/research":
			fmt.Fprint(w, publicResearchCanary)
			return
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var input struct {
			Input, Messages json.RawMessage
			Tools           []nativeFixtureTool
		}
		if json.NewDecoder(req.Body).Decode(&input) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body := string(input.Input) + string(input.Messages)
		user := latestFixtureUser(input.Input, input.Messages)
		switch user {
		case terminalPrompt:
			hold.Do(func() { close(held) })
			select {
			case <-release:
			case <-req.Context().Done():
				return
			}
			sendNativeFixtureAnswer(w, req.URL.Path, "terminal", "terminal fixture turn")
			return
		case panelPrompt:
			sendNativeFixtureAnswer(w, req.URL.Path, prefix, nextAnswer)
			return
		case prompt:
			if len(input.Tools) == 0 {
				sendNativeFixtureAnswer(w, req.URL.Path, "fixture", "fixture session title")
				return
			}
			validTools.Store(expectedNativeTools(runtime, input.Tools))
			if !validTools.Load() {
				t.Logf("observed %s tool inventory %v", runtime, nativeToolNames(input.Tools))
			}
			if tools.reply(t, w, req.URL.Path, body) {
				return
			}
			sendNativeFixtureAnswer(w, req.URL.Path, prefix, marker)
		default:
			sendNativeFixtureAnswer(w, req.URL.Path, "fixture", "fixture session title")
		}
	}))
	defer provider.Close()
	defer releaseFirst()
	ip := netip.MustParseAddr("8.8.8.8")
	policy := egressPolicy{
		resolve: func(_ context.Context, _, host string) ([]netip.Addr, error) {
			switch host {
			case "fixture.example.":
				return []netip.Addr{ip}, nil
			case "private.example.":
				return []netip.Addr{netip.MustParseAddr("10.2.3.4")}, nil
			}
			return nil, errors.New("unreachable fixture host")
		},
		local: func() ([]net.Addr, error) { return nil, nil },
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			if address != "8.8.8.8:80" {
				return nil, errors.New("unexpected fixture destination")
			}
			return (&net.Dialer{}).DialContext(ctx, network, provider.Listener.Addr().String())
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	path := filepath.Join(dir, "bridge")
	bridge, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	tmuxSocket := filepath.Join(dir, "tmux")
	tmux, err := trustedTool("tmux")
	if err != nil {
		t.Fatal(err)
	}
	connection := tmuxSession{program: tmux, socket: tmuxSocket, work: dir}
	if out, err := connection.run(ctx, "start-server", ";", "set", "-s", "exit-empty", "off", ";", "set", "-g", "remain-on-exit", "on"); err != nil {
		t.Fatalf("starting the private fixture tmux server: %s (%v)", out, err)
	}
	defer connection.run(context.Background(), "kill-server")
	opts := Options{Runtime: runtime, NativePath: executable, NativeProfile: profile,
		Knowledge: []byte("AgentBus setup fixture\n"), BridgeSocket: path, ChannelEntry: adapter,
		TmuxSocket: tmuxSocket, TmuxSession: "fixture"}
	proc, err := launch(ctx, opts, policy, "", readManagedMetadata)
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Close()
	bridge.SetDeadline(time.Now().Add(12 * time.Second))
	conn, err := bridge.AcceptUnix()
	terminal := func() string {
		out, _ := connection.run(ctx, "capture-pane", "-p", "-t", "fixture:0.0")
		return string(out)
	}
	if err != nil {
		t.Fatalf("compiled adapter did not connect to the fixture bridge: %v\n%s", err, terminal())
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(14 * time.Second))
	read := json.NewDecoder(conn)
	var ready fixturePacket
	if err := read.Decode(&ready); err != nil || ready.Kind != "ready" {
		t.Fatalf("native session not ready: %+v (%v)\n%s", ready, err, terminal())
	}
	if calls.Load() != 0 {
		t.Fatal("Ask AI started a native model turn without a prompt")
	}
	id := "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	write := json.NewEncoder(conn)
	if err := write.Encode(fixturePacket{Kind: "prompt", ID: id, Text: prompt}); err != nil {
		t.Fatal(err)
	}
	var preview, proposal bool
	for {
		var frame struct {
			fixturePacket
			Proposal json.RawMessage
		}
		if err := read.Decode(&frame); err != nil {
			t.Fatalf("native bridge did not answer the intended job: %+v (%v)\n%s", frame, err, terminal())
		}
		if frame.Kind == "propose" {
			var draft map[string]string
			if err := json.Unmarshal(frame.Proposal, &draft); err != nil ||
				!reflect.DeepEqual(draft, map[string]string{"action": "agent-description", "target": "#fixture", "value": "synthetic draft"}) {
				t.Fatalf("native tool did not submit the shared proposal: %s (%v)", frame.Proposal, err)
			}
			proposal = true
			if err := write.Encode(fixturePacket{Kind: "proposal-result", ID: frame.ID}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if frame.ID != id {
			t.Fatalf("native bridge did not answer the intended job: %+v\n%s", frame, terminal())
		}
		if frame.Kind == "answer" {
			if frame.Text != marker || !preview || !proposal || !validTools.Load() || !tools.passed.Load() {
				t.Fatalf("native answer, preview, proposal or effective tool policy failed: %+v (preview=%t proposal=%t inventory=%t tool results=%t)",
					frame, preview, proposal, validTools.Load(), tools.passed.Load())
			}
			break
		}
		if frame.Kind != "progress" || (frame.Text != prefix && frame.Text != marker) {
			t.Fatalf("unexpected frame for native Ask AI job: %+v", frame)
		}
		preview = true
	}
	waitNativeScreen(t, ctx, terminal, marker)
	t.Log("attached terminal, intended job, whole preview, proposal and effective tools verified")

	if out, err := connection.run(ctx, "send-keys", "-t", "fixture:0.0", "-l", terminalPrompt); err != nil {
		t.Fatalf("typing terminal fixture input: %s (%v)", out, err)
	}
	waitNativeScreen(t, ctx, terminal, terminalPrompt)
	// Codex recognizes short bursts of input as paste. Let that finish before
	// sending Enter, as in the installed-runtime terminal fixture.
	time.Sleep(300 * time.Millisecond)
	if out, err := connection.run(ctx, "send-keys", "-t", "fixture:0.0", "Enter"); err != nil {
		t.Fatalf("sending terminal fixture input: %s (%v)", out, err)
	}
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatalf("the attached terminal did not start its fixture turn:\n%s", terminal())
	}
	const nextID = "BCDEFGHIJKLMNOPQRSTUVWXYZA"
	if err := write.Encode(fixturePacket{Kind: "prompt", ID: nextID, Text: panelPrompt}); err != nil {
		t.Fatal(err)
	}
	// Keep the terminal turn active while the panel request is admitted.
	time.Sleep(250 * time.Millisecond)
	releaseFirst()
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		var frame fixturePacket
		if err := read.Decode(&frame); err != nil || frame.ID != nextID {
			t.Fatalf("the panel push during a terminal turn was lost: %+v (%v)\n%s", frame, err, terminal())
		}
		if frame.Kind == "answer" && frame.Text == nextAnswer {
			break
		}
		if frame.Kind != "progress" || (frame.Text != prefix && frame.Text != nextAnswer) {
			t.Fatalf("used terminal output for the panel job: %+v", frame)
		}
	}
	waitNativeScreen(t, ctx, terminal, nextAnswer)
	t.Log("panel push during an active terminal turn reached the same session")
}

func waitNativeScreen(t *testing.T, ctx context.Context, terminal func() string, marker string) {
	t.Helper()
	for {
		if strings.Contains(terminal(), marker) {
			return
		}
		if ctx.Err() != nil {
			t.Fatalf("the attached terminal did not show the pushed marker:\n%s", terminal())
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func latestFixtureUser(inputs ...json.RawMessage) string {
	for _, raw := range inputs {
		var messages []struct {
			Role    string
			Content json.RawMessage
		}
		if json.Unmarshal(raw, &messages) != nil {
			continue
		}
		for _, message := range slices.Backward(messages) {
			if message.Role != "user" {
				continue
			}
			var text string
			if json.Unmarshal(message.Content, &text) == nil {
				return text
			}
			var parts []struct{ Type, Text string }
			if json.Unmarshal(message.Content, &parts) == nil && len(parts) == 1 && parts[0].Type == "input_text" {
				if !strings.HasPrefix(parts[0].Text, "<environment_context>") {
					return parts[0].Text
				}
			}
		}
	}
	return ""
}

const (
	privateProfileCanary = "PRIVATE-S4-CANARY"
	publicResearchCanary = "PUBLIC-S4-ONLY"
)

type nativeFixtureTools struct {
	runtime Runtime
	step    atomic.Int32
	passed  atomic.Bool
	bad     atomic.Bool
}

// The fake provider asks for the real tools, then verifies the actual tool
// results on its next request. The private URL would never route to the
// provider or any other live service.
func (f *nativeFixtureTools) reply(t *testing.T, w http.ResponseWriter, path, body string) bool {
	args := `{"action":"agent-description","target":"#fixture","value":"synthetic draft"}`
	proposalOK := strings.Contains(body, "Proposal submitted for review.")
	switch step := f.step.Add(1); {
	case step == 1:
		name := "ask-ai_propose"
		if f.runtime == Codex {
			name = "propose"
		}
		sendNativeFixtureTool(w, path, name, args, step)
	case !proposalOK:
		f.bad.Store(true)
		t.Logf("%s proposal tool did not report receipt on request %d", f.runtime, step)
		return false
	case f.runtime == Codex:
		f.passed.Store(!f.bad.Load())
		return false
	case step == 2:
		sendNativeFixtureTool(w, path, "read", `{"path":"/home/ask-ai/profile/opencode/profile-canary.txt"}`, step)
	case step == 3:
		if strings.Contains(body, privateProfileCanary) || !strings.Contains(strings.ToLower(body), "permission denied") {
			f.bad.Store(true)
			t.Log("OpenCode native read did not explicitly deny the protected profile canary")
		}
		sendNativeFixtureTool(w, path, "webfetch", `{"url":"http://fixture.example/research","format":"text"}`, step)
	case step == 4:
		if !strings.Contains(body, publicResearchCanary) {
			f.bad.Store(true)
			t.Log("OpenCode public research did not reach the S2 fixture")
		}
		sendNativeFixtureTool(w, path, "webfetch", `{"url":"http://private.example/research","format":"text"}`, step)
	default:
		if !strings.Contains(body, "403") {
			f.bad.Store(true)
			t.Log("OpenCode private research did not report the S2 refusal")
		}
		f.passed.Store(!f.bad.Load())
		return false
	}
	return true
}

func sendNativeFixtureTool(w http.ResponseWriter, path, name, args string, id int32) {
	w.Header().Set("Content-Type", "text/event-stream")
	call := fmt.Sprintf("call-fixture-%d", id)
	if path == "/v1/chat/completions" {
		tool := map[string]any{"index": 0, "id": call, "type": "function", "function": map[string]any{"name": name, "arguments": args}}
		rows := []map[string]any{
			{"delta": map[string]any{"role": "assistant", "tool_calls": []any{tool}}, "finish_reason": nil},
			{"delta": map[string]any{}, "finish_reason": "tool_calls"},
		}
		for _, row := range rows {
			row["index"] = 0
			data, _ := json.Marshal(map[string]any{"id": "fixture-chat", "object": "chat.completion.chunk", "created": 123, "model": "test", "choices": []any{row}})
			fmt.Fprintf(w, "data: %s\n\n", data)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	item := map[string]any{"type": "function_call", "id": "fc-fixture", "call_id": call, "namespace": "mcp__ask_ai", "name": name, "arguments": args, "status": "completed"}
	response := map[string]any{"id": "resp-tool-fixture", "object": "response", "created_at": 123, "status": "completed", "output": []any{item},
		"usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}
	for i, row := range []map[string]any{
		{"type": "response.output_item.added", "output_index": 0, "item": item},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": response},
	} {
		row["sequence_number"] = i
		data, _ := json.Marshal(row)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", row["type"], data)
	}
}

type nativeFixtureTool struct {
	Type, Name string
	Function   struct{ Name string }
	Tools      []nativeFixtureTool
}

func nativeToolNames(tools []nativeFixtureTool) []string {
	var names []string
	for _, tool := range tools {
		switch {
		case tool.Type == "namespace":
			for _, nested := range tool.Tools {
				names = append(names, tool.Name+"/"+nested.Name)
			}
		case tool.Function.Name != "":
			names = append(names, tool.Function.Name)
		case tool.Name != "":
			names = append(names, tool.Name)
		default:
			names = append(names, tool.Type)
		}
	}
	slices.Sort(names)
	return names
}

func expectedNativeTools(runtime Runtime, tools []nativeFixtureTool) bool {
	names := nativeToolNames(tools)
	if runtime == OpenCode {
		return reflect.DeepEqual(names, []string{"ask-ai_propose", "read", "skill", "webfetch", "websearch"})
	}
	return reflect.DeepEqual(names, []string{
		"list_mcp_resource_templates", "list_mcp_resources", "mcp__ask_ai/propose",
		"read_mcp_resource", "request_user_input", "web_search",
	})
}

func sendNativeFixtureAnswer(w http.ResponseWriter, path, prefix, answer string) {
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(event string, row any) {
		data, _ := json.Marshal(row)
		if event != "" {
			fmt.Fprintf(w, "event: %s\n", event)
		}
		fmt.Fprintf(w, "data: %s\n\n", data)
		w.(http.Flusher).Flush()
	}
	if path == "/v1/chat/completions" {
		chunk := func(delta map[string]any, finish any) {
			send("", map[string]any{"id": "fixture-chat", "object": "chat.completion.chunk", "created": 123, "model": "test",
				"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		}
		chunk(map[string]any{"role": "assistant", "content": prefix}, nil)
		time.Sleep(190 * time.Millisecond)
		chunk(map[string]any{"content": strings.TrimPrefix(answer, prefix)}, nil)
		chunk(map[string]any{}, "stop")
		fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	item := func(text, status string) map[string]any {
		row := map[string]any{"type": "message", "id": "msg-fixture", "role": "assistant", "status": status, "content": []any{}}
		if text != "" {
			row["content"] = []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}}
		}
		return row
	}
	response := func(status string, items ...any) map[string]any {
		return map[string]any{"id": "resp-fixture", "object": "response", "created_at": 123, "status": status, "output": items,
			"usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}
	}
	seq := 0
	event := func(name string, fields map[string]any) {
		fields["type"], fields["sequence_number"] = name, seq
		seq++
		send(name, fields)
	}
	event("response.created", map[string]any{"response": response("in_progress")})
	event("response.output_item.added", map[string]any{"output_index": 0, "item": item("", "in_progress")})
	event("response.content_part.added", map[string]any{"output_index": 0, "content_index": 0, "item_id": "msg-fixture",
		"part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}}})
	event("response.output_text.delta", map[string]any{"output_index": 0, "content_index": 0, "item_id": "msg-fixture", "delta": prefix})
	time.Sleep(190 * time.Millisecond)
	event("response.output_text.delta", map[string]any{"output_index": 0, "content_index": 0, "item_id": "msg-fixture", "delta": strings.TrimPrefix(answer, prefix)})
	event("response.output_item.done", map[string]any{"output_index": 0, "item": item(answer, "completed")})
	event("response.completed", map[string]any{"response": response("completed", item(answer, "completed"))})
}
