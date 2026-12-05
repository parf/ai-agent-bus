package askai

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readClaudeConfig(t *testing.T, path string) map[string]any {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(body, &config); err != nil {
		t.Fatal(err)
	}
	return config
}

// The setup answers Claude's first-run questions for Ask AI's directory and
// keeps every other value, the file's mode and other projects' answers.
func TestPrepareClaudeConfigTrustsTheDirectoryAndKeepsEverythingElse(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude.json")
	work := filepath.Join(home, "work")
	original := `{"oauthAccount":{"emailAddress":"a@example.com","n":12345678901234567890},"theme":"light","projects":{"/elsewhere":{"hasTrustDialogAccepted":false,"allowedTools":["x"]},"` + work + `":{"lastCost":1.5}}}`
	if err := os.WriteFile(path, []byte(original), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := PrepareClaudeConfig([]string{"HOME=" + home}, work); err != nil {
		t.Fatal(err)
	}
	config := readClaudeConfig(t, path)
	projects := config["projects"].(map[string]any)
	own := projects[work].(map[string]any)
	if own["hasTrustDialogAccepted"] != true || own["lastCost"] != 1.5 || config["hasCompletedOnboarding"] != true {
		t.Fatalf("answers not set: %v", config)
	}
	if config["theme"] != "light" || projects["/elsewhere"].(map[string]any)["hasTrustDialogAccepted"] != false {
		t.Fatalf("another answer changed: %v", config)
	}
	body, _ := os.ReadFile(path)
	if !strings.Contains(string(body), "12345678901234567890") {
		t.Fatalf("a number lost its digits: %s", body)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v, %v", info.Mode(), err)
	}
	// A second start changes nothing and writes nothing.
	stamp, _ := os.Stat(path)
	if err := PrepareClaudeConfig([]string{"HOME=" + home}, work); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.Stat(path); !again.ModTime().Equal(stamp.ModTime()) {
		t.Fatal("an answered config was written again")
	}
	if leftovers, _ := filepath.Glob(filepath.Join(home, ".claude.json.ask-ai-*")); len(leftovers) != 0 {
		t.Fatalf("temporary files left: %v", leftovers)
	}
}

func TestPrepareClaudeConfigUsesClaudeConfigDirAndCreatesAMissingFile(t *testing.T) {
	config := t.TempDir()
	if err := PrepareClaudeConfig([]string{"HOME=/nonexistent", "CLAUDE_CONFIG_DIR=" + config}, "/w"); err != nil {
		t.Fatal(err)
	}
	got := readClaudeConfig(t, filepath.Join(config, ".claude.json"))
	if got["theme"] != "dark" || got["projects"].(map[string]any)["/w"].(map[string]any)["hasTrustDialogAccepted"] != true {
		t.Fatalf("new config = %v", got)
	}
	if info, _ := os.Stat(filepath.Join(config, ".claude.json")); info.Mode().Perm() != 0o600 {
		t.Fatalf("new config mode = %v", info.Mode())
	}
}

// Claude writes its own config while it runs: a change between the read and
// the swap is read again and kept, never overwritten.
func TestPrepareClaudeConfigRereadsAFileChangedUnderneath(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(path, []byte(`{"a":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	swaps := 0
	beforeClaudeConfigSwap = func() {
		swaps++
		if swaps == 1 {
			os.WriteFile(path, []byte(`{"a":1,"written":"by claude"}`), 0o600)
		}
	}
	defer func() { beforeClaudeConfigSwap = func() {} }()
	if err := PrepareClaudeConfig([]string{"HOME=" + home}, "/w"); err != nil {
		t.Fatal(err)
	}
	config := readClaudeConfig(t, path)
	if swaps != 2 || config["written"] != "by claude" || config["hasCompletedOnboarding"] != true {
		t.Fatalf("swaps=%d config=%v", swaps, config)
	}
}

func TestPrepareClaudeConfigNeverReplacesAFileItCannotRead(t *testing.T) {
	for _, body := range []string{`{"projects":`, `[1,2]`, `{"projects":[]}`, `{"projects":{"/w":"yes"}}`} {
		home := t.TempDir()
		path := filepath.Join(home, ".claude.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		err := PrepareClaudeConfig([]string{"HOME=" + home}, "/w")
		var refusal *Prerequisite
		if !errors.As(err, &refusal) || !strings.Contains(refusal.Hint, path) {
			t.Fatalf("%s: %v", body, err)
		}
		if now, _ := os.ReadFile(path); string(now) != body {
			t.Fatalf("%s was replaced with %s", body, now)
		}
	}
}
