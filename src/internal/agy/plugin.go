package agy

import (
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// mcpEntry is what serves the bus tools to an ab-agy session, and none to a
// plain agy one. It is ab-agy's own, MCP_ENTRY_SOURCE in
// launchers/agy-plugin.ts; a test holds the two together.
//
//go:embed mcp-entry.ts
var mcpEntry string

// Install writes the agent-bus plugin into agy's home, for every agy session
// there. One started with AGENT_BUS_FACE=light-agy, as the Go ab-agy does, gets the
// light client, and any other what ab-agy's own plugin gives it. ab-agy's bind
// script in the same directory is left alone. It says whether anything changed.
func Install(home string) (changed bool, err error) {
	dir := filepath.Join(home, ".gemini/config/plugins/agent-bus")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	entry := filepath.Join(dir, "mcp-entry.ts")
	// Not "light": a plain agy in the shell of a light Claude session inherits that,
	// and would take Claude's bus tools. AGENT_BUS_RUNTIME cannot tell them apart,
	// as "env" below sets it for both.
	server := map[string]any{
		"command": "sh",
		"args":    []string{"-c", `if [ "$AGENT_BUS_FACE" = light-agy ]; then exec agent-bus connector; fi; exec bun "$0"`, entry},
		"env":     map[string]string{"AGENT_BUS_PUSH": "off", "AGENT_BUS_RUNTIME": "agy"},
	}
	var config strings.Builder
	text := json.NewEncoder(&config)
	text.SetEscapeHTML(false) // ab-agy, which writes the same text, does not
	text.SetIndent("", "  ")
	if err := text.Encode(map[string]any{"mcpServers": map[string]any{"agent-bus": server}}); err != nil {
		return false, err
	}
	for _, file := range []struct{ path, text string }{
		{entry, mcpEntry},
		{filepath.Join(dir, "mcp_config.json"), config.String()},
		{filepath.Join(dir, "plugin.json"), "{\n  \"name\": \"agent-bus\"\n}\n"},
	} {
		wrote, writeErr := write(file.path, file.text)
		changed, err = changed || wrote, errors.Join(err, writeErr)
	}
	return changed, errors.Join(err, os.Chmod(dir, 0o700))
}

// write puts text into a file of the person's alone, whole or not at all: a
// running agy may read it at any moment.
func write(path, text string) (bool, error) {
	if have, err := os.ReadFile(path); err == nil && string(have) == text {
		return false, os.Chmod(path, 0o600)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*") // 0600
	if err != nil {
		return false, err
	}
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		return false, errors.Join(err, os.Remove(f.Name()))
	}
	return true, nil
}
