//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

func TestAskAIDetectsTheOwnerCLIWithoutFallingBackFromARefusal(t *testing.T) {
	home := askAITestHome(t)
	t.Setenv("PATH", t.TempDir())
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	add := func(name string, mode os.FileMode) string {
		path := filepath.Join(bin, name)
		if err := os.WriteFile(path, []byte("\x7fELF"), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}

	codex := add("codex", 0700)
	if got, err := selectAskAIRuntime(home, ""); err != nil || got != (askAIRuntime{askaiexec.Codex, codex}) {
		t.Fatalf("the only detected CLI was not selected: %+v (%v)", got, err)
	}
	openCode := add("opencode", 0700)
	if _, err := selectAskAIRuntime(home, ""); err == nil || !strings.Contains(err.Error(), "choose one") {
		t.Fatalf("ambiguous selection did not request a choice: %v", err)
	}
	if got, err := selectAskAIRuntime(home, "opencode"); err != nil || got != (askAIRuntime{askaiexec.OpenCode, openCode}) {
		t.Fatalf("the explicit OpenCode selection was not honored: %+v (%v)", got, err)
	}
	claude := add("claude", 0700)
	if got, err := selectAskAIRuntime(home, ""); err != nil || got != (askAIRuntime{path: claude}) {
		t.Fatalf("Claude stopped being the automatic default: %+v (%v)", got, err)
	}
	if err := os.Chmod(openCode, 0720); err != nil {
		t.Fatal(err)
	}
	if got, err := selectAskAIRuntime(home, "opencode"); err == nil || got.path != "" || !strings.Contains(err.Error(), "trusted native") {
		t.Fatalf("an unsafe OpenCode selection fell back to another CLI: %+v (%v)", got, err)
	}
	if err := os.WriteFile(codex, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := selectAskAIRuntime(home, "codex"); err == nil || got.path != "" {
		t.Fatalf("a Codex shell wrapper was accepted: %+v (%v)", got, err)
	}
}
