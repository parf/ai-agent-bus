package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/parf/ai-agent-bus/internal/askai"
)

// A runtime that does not trust Ask AI's work directory stops at its trust
// prompt inside the hidden terminal, where nobody can answer it. After the
// setup has answered it, the runner reads Claude's record of that answer
// again before a start, and refuses with how to answer it by hand.

// askAITrustCheck is the check a start runs, and askAIClaudeReady the setup
// before it; tests of other steps replace both.
var (
	askAITrustCheck  = askAIRuntimeTrusts
	askAIClaudeReady = askai.PrepareClaudeConfig
)

func askAIRuntimeTrusts(runtime string, env []string, dir string) error {
	var trusted bool
	var tool string
	switch runtime {
	case "claude":
		tool, trusted = "claude", claudeTrusts(env, dir, os.ReadFile)
	case "codex":
		// The launcher tells Codex per run to trust Ask AI's work directory.
		return nil
	default:
		return nil
	}
	if trusted {
		return nil
	}
	return &askai.Prerequisite{
		Hint:    "Ask AI needs " + tool + " to trust " + dir + " once: run `" + tool + "` in " + dir + " and accept, then retry.",
		Runtime: askAILauncherName(runtime),
	}
}

func envValue(env []string, key string) string {
	value := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			value = v
		}
	}
	return value
}

// claudeTrusts reads Claude Code's own config, $CLAUDE_CONFIG_DIR/.claude.json
// or ~/.claude.json: the directory, or one above it, has its trust accepted.
func claudeTrusts(env []string, dir string, read func(string) ([]byte, error)) bool {
	path := filepath.Join(envValue(env, "HOME"), ".claude.json")
	if config := envValue(env, "CLAUDE_CONFIG_DIR"); config != "" {
		path = filepath.Join(config, ".claude.json")
	}
	body, err := read(path)
	if err != nil {
		return false
	}
	var config struct {
		Projects map[string]struct {
			HasTrustDialogAccepted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	if json.Unmarshal(body, &config) != nil {
		return false
	}
	for at := filepath.Clean(dir); ; at = filepath.Dir(at) {
		if config.Projects[at].HasTrustDialogAccepted {
			return true
		}
		if at == filepath.Dir(at) {
			return false
		}
	}
}
