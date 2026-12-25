package launcher

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

const (
	stopMark       = "🟥🟥🟥"    // ends an answer after which the session waits
	transcriptTail = 64 << 10 // of a conversation's file, however long that is
	stateToken     = "AGENT_BUS_STATE_TOKEN"
)

// Hooked is a Runtime whose program reports what it does by requests to /state.
type Hooked interface {
	// Hook has every later Command report to that address, with the key that its
	// environment has as AGENT_BUS_STATE_TOKEN and that is good for nothing else.
	Hook(addr string)
	// State is the marker after what was sent, or false when that changes nothing.
	State(sent []byte) (mark string, changes bool)
}

// EndsWithStop says whether an answer ends with the stop marker.
func EndsWithStop(text string) bool {
	return strings.HasSuffix(strings.TrimRightFunc(text, unicode.IsSpace), stopMark)
}

// Hook asks for the events that move the marker. Each is a request and no program,
// waits one second at most, and its empty answer decides nothing for Claude.
func (c *Claude) Hook(addr string) {
	hook := map[string]any{"type": "http", "url": addr + "/state", "timeout": 1,
		"headers": map[string]string{"Authorization": "Bearer $" + stateToken}, "allowedEnvVars": []string{stateToken}}
	events := map[string]any{}
	for _, event := range []string{"Notification", "Stop", "UserPromptSubmit", "PreToolUse"} {
		events[event] = []any{map[string]any{"hooks": []any{hook}}}
	}
	c.hooks, _ = json.Marshal(map[string]any{"hooks": events})
}

// hooked adds them to the settings among args.
func (c *Claude) hooked(args []string) ([]string, error) {
	if c.hooks == nil {
		return args, nil
	}
	given, err := readSettings(c.settings)
	if err != nil {
		return nil, err
	}
	ours, err := readSettings(string(c.hooks))
	if err != nil {
		return nil, err
	}
	all, err := given.with(ours)
	if err != nil {
		return nil, err
	}
	text, err := json.Marshal(all)
	out := make([]string, len(args))
	for i, arg := range args {
		if out[i] = arg; i > 0 && args[i-1] == "--settings" && arg == c.settings {
			out[i] = string(text)
		}
	}
	return out, err
}

// State reads a hook's event.
func (c *Claude) State(sent []byte) (mark string, changes bool) {
	var event struct {
		Name       string  `json:"hook_event_name"`
		Kind       string  `json:"notification_type"`
		Answer     *string `json:"last_assistant_message"`
		Transcript string  `json:"transcript_path"`
	}
	if json.Unmarshal(sent, &event) != nil {
		return "", false
	}
	switch event.Name {
	case "Notification":
		return MarkAsk, event.Kind == "permission_prompt" || event.Kind == "elicitation_dialog"
	case "Stop":
		answer := ""
		if event.Answer != nil {
			answer = *event.Answer
		} else {
			answer = lastAnswer(event.Transcript, filepath.Join(c.home, "projects"))
		}
		if EndsWithStop(answer) {
			return MarkStop, true
		}
		return MarkNone, true
	case "UserPromptSubmit", "PreToolUse":
		return MarkNone, true
	}
	return "", false
}

// lastAnswer is the last one near the end of a conversation's file, which has to be
// under projects: the event names it, and an event can say anything.
func lastAnswer(file, projects string) string {
	real, err := filepath.EvalSymlinks(file)
	root, err2 := filepath.EvalSymlinks(projects)
	if err != nil || err2 != nil || !strings.HasPrefix(real, root+string(filepath.Separator)) {
		return ""
	}
	if st, err := os.Stat(real); err != nil || !st.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(real)
	if err != nil {
		return ""
	}
	defer f.Close()
	size, err := f.Seek(0, io.SeekEnd)
	from := max(0, size-transcriptTail)
	text := make([]byte, size-from)
	if n, _ := f.ReadAt(text, from); err != nil || n < len(text) {
		return ""
	}
	lines := strings.Split(string(text), "\n")
	if from > 0 {
		lines = lines[1:] // cut in two
	}
	for i := len(lines) - 1; i >= 0; i-- {
		var row struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(lines[i]), &row) != nil || row.Type != "assistant" {
			continue
		}
		var whole string
		if json.Unmarshal(row.Message.Content, &whole) == nil {
			return whole
		}
		var parts []struct{ Type, Text string }
		_ = json.Unmarshal(row.Message.Content, &parts)
		for _, part := range parts {
			if part.Type == "text" {
				whole += part.Text
			}
		}
		return whole
	}
	return ""
}
