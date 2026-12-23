package askai

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Install writes the guides, an upgrade refreshes them, and a guide the
// person wrote (no marker) is never touched.
func TestGuidesAreWrittenRefreshedAndNeverClobberThePersonsOwn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	old := filepath.Join(t.TempDir(), "releases", "1.0.1")
	if err := os.MkdirAll(filepath.Join(old, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(old, "docs", "00-overview.md"), nil, 0o644)
	os.WriteFile(filepath.Join(old, "INSTALL.md"), nil, 0o644)
	if err := PrepareWorkDir(home, old); err != nil {
		t.Fatal(err)
	}
	work := WorkDir(home)
	if work != filepath.Join(home, ".local/state/agent-bus/ask-ai/work") {
		t.Fatalf("work = %s", work)
	}
	for _, name := range GuideFiles {
		body, err := os.ReadFile(filepath.Join(work, name))
		if err != nil || !bytes.HasPrefix(body, []byte(GuideMarker)) || !strings.Contains(string(body), filepath.Join(old, "docs")) || !strings.Contains(string(body), filepath.Join(old, "INSTALL.md")) || !strings.Contains(string(body), "`post_to_panel` tool of the `agent-bus-ask-ai-client` MCP server") {
			t.Fatalf("%s at install: %v\n%s", name, err, body)
		}
	}
	var claude struct {
		Projects map[string]map[string]any `json:"projects"`
	}
	body, _ := os.ReadFile(filepath.Join(home, ".claude.json"))
	if json.Unmarshal(body, &claude) != nil || claude.Projects[work]["hasTrustDialogAccepted"] != true {
		t.Fatalf("install did not trust the folder in Claude: %s", body)
	}
	// The person takes AGENTS.md over; an upgrade refreshes only CLAUDE.md.
	own := []byte("# my own notes\n")
	if err := os.WriteFile(filepath.Join(work, "AGENTS.md"), own, 0o600); err != nil {
		t.Fatal(err)
	}
	upgraded := filepath.Join(filepath.Dir(old), "1.0.2")
	if err := os.MkdirAll(upgraded, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := PrepareWorkDir(home, upgraded); err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(filepath.Join(work, "CLAUDE.md")); strings.Contains(string(body), old) || !strings.Contains(string(body), onlineDocs) {
		t.Fatalf("CLAUDE.md not refreshed at upgrade:\n%s", body)
	}
	if body, _ := os.ReadFile(filepath.Join(work, "AGENTS.md")); !bytes.Equal(body, own) {
		t.Fatalf("the person's AGENTS.md was replaced:\n%s", body)
	}
	if info, _ := os.Stat(work); info.Mode().Perm() != 0o700 {
		t.Fatalf("work mode = %v", info.Mode())
	}
}
