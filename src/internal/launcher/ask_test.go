package launcher

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAskAIProtectsCredentials(t *testing.T) {
	const secret = "test-person-token"
	for _, k := range []string{"AGENT_BUS_TOKEN", "AGENT_BUS_ADMIN_TOKEN", "AGENT_BUS_SESSION_FILE", "OPENAI_API_KEY", "OPENCODE_SERVER_PASSWORD", "TMPDIR_UNUSED", "LC_ALL"} {
		t.Setenv(k, secret)
	}
	t.Setenv("AGENT_BUS_ADDR", "/account")
	t.Setenv("AGENT_BUS_ASK_AI_POSTS", "/posts")
	client := personCommand("/program", "mcp")
	if !slices.Equal(client[:2], []string{"/usr/bin/env", "-i"}) || !slices.Contains(client, "AGENT_BUS_MCP_PERSON=1") || !slices.Contains(client, "AGENT_BUS_ADDR=/account") || !slices.Contains(client, "AGENT_BUS_ASK_AI_POSTS=/posts") {
		t.Fatal("person MCP lost the runner's socket or environment isolation")
	}
	a := AskConfig{client: client, hasAdmin: true, ServerEnv: []string{adminKey + "=" + secret}, Warn: func(s string) { t.Fatal(s) }}
	a.nativeTools()
	flags, file, err := a.claudeFlags(filepath.Join(t.TempDir(), "ask-ai"))
	if err != nil {
		t.Fatal(err)
	}
	settings, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("settings must be private")
	}
	for name, text := range map[string]string{"Claude": strings.Join(flags, " "), "Codex": strings.Join(a.CodexArgs, " "), "OpenCode": encoded(a.OpenCodeMCP)} {
		if strings.Contains(text, secret) || strings.Contains(string(settings), secret) {
			t.Fatalf("%s exposes a secret in arguments or settings", name)
		}
		if !strings.Contains(text, adminKey) {
			t.Fatalf("%s lost the admin token reference", name)
		}
	}
	if !strings.Contains(string(settings), "mcp__agent-bus-ask-ai-client__ab_send") || !strings.Contains(string(settings), "Bash(agent-bus --addr:*)") {
		t.Error("missing Ask AI permissions")
	}
}

func TestAskAIAdminListenerIsOwnedByTheUnitAlone(t *testing.T) {
	const good = "0: 0100007F:1A7E - 0A - - - 42\n"
	const other = "1: 00000000:1A7E - 0A - - - 43\n"
	if !adminOwned(good, "42") || adminOwned(good+other, "42") || adminOwned(other, "42") || adminOwned("", "42") {
		t.Fatal("only the service UID may listen on the loopback port")
	}
}

func TestAskAIClaudeKeepsPermissionsWithTerminalHooksWithoutAFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	a := AskConfig{client: []string{"client"}, Warn: func(s string) { t.Log(s) }}
	flags, settings, err := a.claudeFlags(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := Claude{settings: settings}
	c.Hook("http://localhost")
	args, err := c.hooked(flags)
	if err != nil {
		t.Fatal(err)
	}
	got := args[slices.Index(args, "--settings")+1]
	if !strings.Contains(got, "skipAutoPermissionPrompt") || !strings.Contains(got, "hooks") {
		t.Fatal("permissions or terminal hooks missing")
	}
}

func TestAskAISignInRequiresAnExplicitAnswer(t *testing.T) {
	expired, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	for _, kind := range []string{"opencode", "codex"} {
		a := AskConfig{Env: []string{}, Program: []string{"/bin/sh", "-c", "exit 1"}}
		if a.signInRequired(expired, kind) || a.signInRequired(t.Context(), kind) {
			t.Errorf("%s timeout or failed check prompted for sign-in", kind)
		}
	}
	for _, tc := range []struct {
		kind, check string
		prompt      bool
	}{
		{"codex", "echo 'Not logged in' >&2; exit 1", true},
		{"codex", "echo 'Error reading credentials' >&2; exit 1", false},
		{"opencode", "echo '[]'", true},
		{"opencode", `echo '[{"connections":[{"type":"credential"}]}]'`, false},
		{"opencode", "echo 'invalid'", false},
		{"opencode", "echo '[{}]'", false},
	} {
		a := AskConfig{Env: []string{}, Program: []string{"/bin/sh", "-c", tc.check}}
		if got := a.signInRequired(t.Context(), tc.kind); got != tc.prompt {
			t.Errorf("%s %q: sign-in prompt = %t, want %t", tc.kind, tc.check, got, tc.prompt)
		}
	}
}
