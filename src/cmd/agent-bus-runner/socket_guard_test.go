package main

import "github.com/parf/ai-agent-bus/internal/api"

func init() { api.BlockHostSocketsForTests() }

// Tests of other launch steps run as if the runtime trusts the work directory;
// the trust check's own tests put the real check back.
func init() {
	askAITrustCheck = func(string, []string, string) error { return nil }
	askAIClaudeReady = func([]string, string) error { return nil }
}
