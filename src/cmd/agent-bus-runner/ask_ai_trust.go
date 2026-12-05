package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/parf/ai-agent-bus/internal/askai"
)

// A runtime that does not trust Ask AI's work directory stops at its trust
// prompt inside the hidden terminal, where nobody can answer it. The runner
// reads each runtime's own record of that answer, read-only, before a start.
// It never writes it: those files belong to the running tools.

// askAITrustCheck is the check a start runs; tests of other steps replace it.
var askAITrustCheck = askAIRuntimeTrusts

func askAIRuntimeTrusts(runtime string, env []string, dir string) error {
	var trusted bool
	var tool string
	switch runtime {
	case "claude":
		tool, trusted = "claude", claudeTrusts(env, dir, os.ReadFile)
	case "codex":
		tool, trusted = "codex", codexTrusts(env, dir, os.ReadFile)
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

// codexTrusts reads Codex's own config, $CODEX_HOME/config.toml or
// ~/.codex/config.toml: the directory's [projects."<dir>"] table says
// trust_level = "trusted".
func codexTrusts(env []string, dir string, read func(string) ([]byte, error)) bool {
	home := envValue(env, "CODEX_HOME")
	if home == "" {
		home = filepath.Join(envValue(env, "HOME"), ".codex")
	}
	body, err := read(filepath.Join(home, "config.toml"))
	if err != nil {
		return false
	}
	want := filepath.Clean(dir)
	inside := false
	lines := bufio.NewScanner(strings.NewReader(string(body)))
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if strings.HasPrefix(line, "[") {
			inside = tomlProjectTable(line) == want
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if inside && ok && strings.TrimSpace(key) == "trust_level" {
			if v, err := tomlString(strings.TrimSpace(value)); err == nil && v == "trusted" {
				return true
			}
		}
	}
	return false
}

// tomlProjectTable is the directory a [projects."<dir>"] header names, or "".
func tomlProjectTable(line string) string {
	inner, ok := strings.CutPrefix(line, "[projects.")
	if !ok || !strings.HasSuffix(inner, "]") {
		return ""
	}
	name, err := tomlString(strings.TrimSpace(strings.TrimSuffix(inner, "]")))
	if err != nil {
		return ""
	}
	return filepath.Clean(name)
}

// tomlString reads a basic ("…") or literal ('…') TOML string, ignoring a
// trailing comment.
func tomlString(s string) (string, error) {
	if strings.HasPrefix(s, "'") {
		if end := strings.Index(s[1:], "'"); end >= 0 {
			return s[1 : 1+end], nil
		}
		return "", errors.New("unterminated string")
	}
	if strings.HasPrefix(s, `"`) {
		for i := 1; i < len(s); i++ {
			if s[i] == '\\' {
				i++
				continue
			}
			if s[i] == '"' {
				return strconv.Unquote(s[:i+1])
			}
		}
	}
	return "", errors.New("not a string")
}
