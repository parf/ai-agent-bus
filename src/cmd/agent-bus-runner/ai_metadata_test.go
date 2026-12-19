package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/agentmeta"
)

// #ai declares no required host key: an instance with Configuration region serves
// Bedrock and needs no OpenRouter key, and the runner checks env.dist before it
// reads Configuration. An OpenRouter instance without the key refuses at start
// itself, saying OPENROUTER_API_KEY is not set (ai.py main).
func TestAIRequiresNoHostKeyBecauseBedrockNeedsNone(t *testing.T) {
	vars, err := readEnv(filepath.Join("..", "..", "agents", "ai", "env.dist"))
	if err != nil {
		t.Fatal(err)
	}
	if _, missing := layered(vars); len(missing) != 0 {
		t.Fatalf("#ai must start on Bedrock without an OpenRouter key, but env.dist requires %v", missing)
	}
	declared := map[string]bool{}
	for _, v := range vars {
		declared[v.Key] = true
	}
	for _, key := range []string{"OPENROUTER_API_KEY", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"} {
		if !declared[key] {
			t.Fatalf("env.dist must still declare %s for the host file", key)
		}
	}
}

func TestAIHostKeyDeclarationReportsMissingKey(t *testing.T) {
	for _, provider := range []struct{ name, key string }{{"voyage", "VOYAGE_API_KEY"}, {"qdrant", "QDRANT_API_KEY"}, {"tts", "DEEPGRAM_API_KEY"}, {"transcribe", "DEEPGRAM_API_KEY"}} {
		t.Run(provider.name, func(t *testing.T) {
			dir := filepath.Join("..", "..", "agents", provider.name)
			vars, err := readEnv(filepath.Join(dir, "env.dist"))
			if err != nil {
				t.Fatal(err)
			}
			_, missing := layered(vars)
			if len(missing) != 1 || missing[0] != provider.key {
				t.Fatalf("AI must report exactly the missing provider key: %v", missing)
			}
			manifest, err := agentmeta.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, ask := range []string{"help", "help-config", "help-secret", "help-json"} {
				body, err := manifest.Answer(dir, ask, []string{"owner"}, false)
				if err != nil || body == "" {
					t.Fatalf("%s must render package help without a value: %q %v", ask, body, err)
				}
				if ask == "help-secret" && !strings.Contains(body, provider.key) {
					t.Fatalf("key missing from secret help: %s", body)
				}
			}

		})
	}
}
