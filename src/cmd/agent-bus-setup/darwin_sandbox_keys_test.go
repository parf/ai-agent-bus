package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T-100: a macOS user-install upgrade drops every sandbox key from its
// runner's agents.json, keeps every other key, and names what it changed.
func TestDarwinUpgradeDropsSandboxKeys(t *testing.T) {
	l := newUserDaemonFixture(t).layout
	if err := l.dropDarwinSandboxKeys(&bytes.Buffer{}); err != nil {
		t.Fatalf("no agents.json: %v", err)
	}
	if err := l.privateDir(l.selfRunnerState()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(l.selfRunnerState(), "agents.json")
	if err := l.writeUserDaemonFile(path, []byte(`{"say":{"enabled":true,"sandbox":"off"},"db":{"sandbox":"on","tags":["x"]},"ai":{"enabled":true}}`)); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := l.dropDarwinSandboxKeys(&out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["say"]["sandbox"]; ok || got["say"]["enabled"] != true || got["db"]["sandbox"] != nil || len(got["db"]["tags"].([]any)) != 1 || got["ai"]["enabled"] != true {
		t.Fatalf("agents.json after: %s", data)
	}
	if !strings.Contains(out.String(), "(db, say)") {
		t.Fatalf("output: %q", out.String())
	}
	out.Reset()
	if err := l.dropDarwinSandboxKeys(&out); err != nil || out.Len() != 0 {
		t.Fatalf("second run: %q, %v", out.String(), err)
	}
}
