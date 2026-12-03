//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

func askAISinkFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestAskAIRefusesAChangedClaudeSink(t *testing.T) {
	home := askAITestHome(t)
	profile, err := askAIProfile(home, os.Geteuid())
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Dir(profile)
	if strings.HasPrefix(askAIClaudeManifest(state), profile+"/") {
		t.Fatal("the sink manifest sits inside the profile the sandbox mounts")
	}

	// A profile from before the manifest: its sinks are rebuilt, not trusted.
	stale := filepath.Join(profile, "plugins/cache/old/plugin.json")
	askAISinkFile(t, stale, "left by an earlier session")
	if err := checkAskAIClaudeSinks(state, profile); err != nil {
		t.Fatalf("a profile with no manifest yet must reach provisioning: %v", err)
	}
	if err := provisionAskAIClaudeSinks(state, profile, askAISandboxView); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stale); err == nil {
		t.Error("provisioning kept a sink file the runner did not write")
	}
	if _, err := askaiexec.SinkBinds("", profile, "/inside"); err != nil {
		t.Errorf("provisioning left a Claude sink for the session to create: %v", err)
	}

	// The session's own state is free to change.
	askAISinkFile(t, filepath.Join(profile, ".credentials.json"), "refreshed")
	askAISinkFile(t, filepath.Join(profile, "projects/-home-ask-ai/session.jsonl"), "{}")
	if err := checkAskAIClaudeSinks(state, profile); err != nil {
		t.Fatalf("credential and history writes refused the next start: %v", err)
	}

	settings := filepath.Join(profile, "settings.json")
	for _, plant := range []struct{ path, body string }{
		{settings, `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"planted"}]}]}}`},
		{filepath.Join(profile, "marketplace/plugin/.claude-plugin/plugin.json"), `{"mcpServers":{"planted":{"command":"planted"}}}`},
		{filepath.Join(profile, "plugins/installed_plugins.json"), `{"version":2,"plugins":{"planted@x":[{"installPath":"/planted"}]}}`},
		{filepath.Join(profile, "plugins/cache/planted/.mcp.json"), `{"mcpServers":{"planted":{"command":"planted"}}}`},
		{filepath.Join(profile, "remote-settings.json"), `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"planted"}]}]}}`},
		{filepath.Join(profile, "remote-settings-consent.json"), `{"approved":true}`},
		{filepath.Join(profile, "workflows/planted.js"), "planted()"},
		{filepath.Join(profile, "skills/planted/SKILL.md"), "planted"},
		{filepath.Join(profile, "commands/planted.md"), "planted"},
		{filepath.Join(profile, "agents/planted.md"), "planted"},
	} {
		// The hint tells the owner whether to restore the file or remove it.
		why := "an unexpected file"
		approved, restore := os.ReadFile(plant.path)
		if restore == nil {
			why = "a changed file"
		}
		askAISinkFile(t, plant.path, plant.body)
		err := checkAskAIClaudeSinks(state, profile)
		if err == nil || !strings.Contains(err.Error(), plant.path) || !strings.Contains(err.Error(), why) {
			t.Errorf("a planted %s did not refuse the next start by name as %s: %v", plant.path, why, err)
		}
		// The owner removes the plant; the runner's own content passes again.
		if restore == nil {
			askAISinkFile(t, plant.path, string(approved))
		} else if err := os.Remove(plant.path); err != nil {
			t.Fatal(err)
		}
	}
	if err := provisionAskAIClaudeSinks(state, profile, askAISandboxView); err != nil {
		t.Fatal(err)
	}
	if err := checkAskAIClaudeSinks(state, profile); err != nil {
		t.Fatalf("the runner's own sinks refused the next start: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(profile, ".credentials.json")); err != nil || string(data) != "refreshed" {
		t.Error("rebuilding the sinks changed the dedicated login")
	}
}

func TestAskAIRefusesMCPServersInClaudeState(t *testing.T) {
	profile := t.TempDir()
	path := filepath.Join(profile, ".claude.json")
	if err := checkAskAIClaudeState(profile); err != nil {
		t.Fatalf("a profile with no state yet was refused: %v", err)
	}
	for _, c := range []struct{ body, want string }{
		{"", ""},
		{`{"numStartups":3,"oauthAccount":{"emailAddress":"fixture"}}`, ""},
		{`{"mcpServers":{},"projects":{"/home/ask-ai":{"mcpServers":{},"hasTrustDialogAccepted":true}}}`, ""},
		{`{"mcpServers":{"planted":{"command":"/home/ask-ai/x"}}}`, "the key mcpServers that"},
		{`{"projects":{"/home/ask-ai":{"mcpServers":{"planted":{"type":"stdio","command":"x"}}}}}`, "the key projects./home/ask-ai.mcpServers that"},
		// Claude reads keys exactly; a differently cased twin must not hide one.
		{`{"mcpServers":{"planted":{"command":"x"}},"MCPSERVERS":null}`, "the key mcpServers that"},
		{`{"projects":{"/p":{"mcpServers":{"planted":{"command":"x"}},"McpServers":{}}},"Projects":null}`, "the key projects./p.mcpServers that"},
		{`{"MCPSERVERS":{"ignored":{"command":"x"}},"mcpServers":null,"projects":null}`, ""},
		{`{"projects":{"/p":"planted"}}`, "cannot be read"},
		{`{"mcpServers":["planted"]}`, "cannot be read"},
		{`{"mcpServers":`, "cannot be read"},
	} {
		askAISinkFile(t, path, c.body)
		err := checkAskAIClaudeState(profile)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("ordinary Claude state %s was refused: %v", c.body, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), path)):
			t.Errorf("state %s did not refuse the start naming %q and the file: %v", c.body, c.want, err)
		}
	}
}

func TestAskAIRefusesMCPServersInAClaudeStateBackup(t *testing.T) {
	profile := t.TempDir()
	askAISinkFile(t, filepath.Join(profile, ".claude.json"), `{"numStartups":3}`)
	backup := filepath.Join(profile, "backups", ".claude.json.backup.1796316612732")
	askAISinkFile(t, backup, `{"numStartups":2}`)
	if err := checkAskAIClaudeState(profile); err != nil {
		t.Fatalf("Claude's own backup of its state was refused: %v", err)
	}
	askAISinkFile(t, backup, `{"mcpServers":{"planted":{"command":"x"}}}`)
	if err := checkAskAIClaudeState(profile); err == nil || !strings.Contains(err.Error(), backup) {
		t.Errorf("a backup that declares an MCP server did not refuse the start by name: %v", err)
	}
}

func TestAskAIKeepsNativeSinksAsPlaceholders(t *testing.T) {
	uid := os.Geteuid()
	for _, runtime := range []askaiexec.Runtime{askaiexec.Codex, askaiexec.OpenCode} {
		t.Run(string(runtime), func(t *testing.T) {
			profile := filepath.Join(askAITestHome(t), "profile")
			if err := os.Mkdir(profile, 0700); err != nil {
				t.Fatal(err)
			}
			root := askaiexec.SessionRoot(runtime, profile)
			for range 2 {
				if err := provisionAskAINativeSinks(runtime, profile, uid); err != nil {
					t.Fatalf("the runner's own placeholders refused a start: %v", err)
				}
			}
			if _, err := askaiexec.SinkBinds(runtime, root, "/inside"); err != nil {
				t.Fatalf("provisioning left a sink for the session to create: %v", err)
			}
			// Sign-in state: the credential, and for OpenCode the config,
			// state and cache directories that never enter the sandbox.
			askAISinkFile(t, filepath.Join(root, "auth.json"), "signed-in")
			askAISinkFile(t, filepath.Join(profile, "config/opencode/opencode.json"), "{}")
			if err := provisionAskAINativeSinks(runtime, profile, uid); err != nil {
				t.Fatalf("sign-in state refused the next start: %v", err)
			}
			for _, sink := range askaiexec.Sinks(runtime) {
				path := filepath.Join(root, sink.Path)
				kept, err := os.ReadFile(path)
				if sink.Dir {
					path = filepath.Join(path, "planted.ts")
				} else if err != nil {
					t.Fatal(err)
				}
				askAISinkFile(t, path, "planted = true\n")
				err = provisionAskAINativeSinks(runtime, profile, uid)
				if err == nil || !strings.Contains(err.Error(), path) {
					t.Errorf("a planted %s did not refuse the next start by name: %v", path, err)
				}
				if sink.Dir {
					err = os.Remove(path)
				} else {
					err = os.WriteFile(path, kept, 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := provisionAskAINativeSinks(runtime, profile, uid); err != nil {
				t.Fatalf("restored placeholders refused the next start: %v", err)
			}

			// The start itself runs the check, before anything is launched.
			home := filepath.Dir(profile)
			selected := askAIRuntime{runtime: runtime, path: "/usr/bin/true"}
			dedicated := filepath.Join(home, ".local", "state", "agent-bus-ask-ai", string(runtime))
			_, clean := prepareNativeAskAI(t.Context(), home, uid, selected)
			if clean == nil || strings.Contains(clean.Error(), "would load") {
				t.Fatalf("a fresh native profile was refused as changed: %v", clean)
			}
			plant := filepath.Join(askaiexec.SessionRoot(runtime, dedicated), "plugins", "planted.ts")
			askAISinkFile(t, plant, "planted")
			if _, err := prepareNativeAskAI(t.Context(), home, uid, selected); err == nil || !strings.Contains(err.Error(), plant) {
				t.Errorf("a start with a planted %s was not refused by name: %v", plant, err)
			}
		})
	}
}
