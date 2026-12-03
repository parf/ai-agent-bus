//go:build linux || darwin

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

// The Linux profile is what the sandbox paths make it. The macOS session
// passes real paths through the same code; the Linux bytes must not move.
// Update the sum only with a deliberate change to the Linux profile.
func TestAskAILinuxProfileIsUnchangedByTheSharedProvisioning(t *testing.T) {
	profile := t.TempDir()
	if err := provisionAskAIProfile(profile, askAISandboxView); err != nil {
		t.Fatal(err)
	}
	sum := sha256.New()
	err := filepath.WalkDir(profile, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || entry.Name() == "agent-bus-guide.md" {
			return err
		}
		rel, _ := filepath.Rel(profile, path)
		data, err := os.ReadFile(path)
		sum.Write([]byte(rel + "\x00"))
		sum.Write(data)
		sum.Write([]byte{0})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	const want = "0d57f32820369c9c9810a36d49d5b4bbb409138ed78b8adf2e5febb5189b763b"
	if got := hex.EncodeToString(sum.Sum(nil)); got != want {
		t.Errorf("the provisioned Linux profile changed: %s, want %s", got, want)
	}
}

func TestAskAIMacSocketsFitTheSystemLimit(t *testing.T) {
	// The longest per-user directory macOS hands out, behind the /private alias.
	const base = "/private/var/folders/zz/zyxvpxvq6csfxvn_n0000000000000/T"
	place := askAIMacPlace(base, "/opt/homebrew/bin/tmux", "/Users/pat/work")
	tmux := askai.TmuxSocketIn(place.base)
	// os.MkdirTemp appends at most ten digits to the pattern.
	bridge := filepath.Join(filepath.Dir(tmux), place.job+"4294967295", place.bridge)
	if place.maxSocket != 103 {
		t.Fatalf("macOS binds at most 103 bytes of socket path, not %d", place.maxSocket)
	}
	own := filepath.Join(filepath.Dir(tmux), "tmux-00000000.sock")
	if len(tmux) > place.maxSocket || len(bridge) > place.maxSocket || len(own) > place.maxSocket {
		t.Errorf("a macOS Ask AI socket is too long to bind: %d, %d and %d bytes (%s)", len(tmux), len(bridge), len(own), bridge)
	}
	// The layout check itself: a home that deep is refused, not half-bound.
	uid := os.Geteuid()
	deep := filepath.Join(t.TempDir(), strings.Repeat("d", 60))
	if err := os.Mkdir(deep, 0700); err != nil {
		t.Fatal(err)
	}
	launch := func(context.Context, askaiexec.LauncherOptions) (askAIProcess, error) {
		t.Fatal("an unbindable layout reached the launch")
		return nil, nil
	}
	_, err := launchLauncherAskAI(t.Context(), uid, askAIMacPlace(deep, "/usr/bin/tmux", deep), "codex", askaiexec.LauncherOptions{}, "", launch, askAIPeerUID, askAIRunAs)
	if err == nil || !strings.Contains(err.Error(), "longer than this system allows") {
		t.Errorf("an unbindable socket path was not refused by name: %v", err)
	}
	if !askAISupported("linux") || !askAISupported("darwin") || askAISupported("windows") {
		t.Error("Ask AI answers on Linux and macOS, and nowhere else")
	}
}

func TestAskAIRecordsTrustForItsOwnDirectoryOnly(t *testing.T) {
	const workdir = "/Users/pat/.local/state/agent-bus-ask-ai/work"
	version := func() string { return "Claude Code 9.9.9" }
	profile := t.TempDir()
	path := filepath.Join(profile, ".claude.json")
	read := func() map[string]any {
		t.Helper()
		data, err := os.ReadFile(path)
		var state map[string]any
		if err != nil || json.Unmarshal(data, &state) != nil {
			t.Fatalf("the state file is unreadable after the trust record: %v", err)
		}
		return state
	}
	trusted := map[string]any{"hasTrustDialogAccepted": true}

	// A profile with no state yet, as before the first session.
	if err := recordAskAITrust(profile, workdir, version); err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"projects": map[string]any{workdir: trusted}}; !reflect.DeepEqual(read(), want) {
		t.Errorf("the first trust record = %v, want %v", read(), want)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Errorf("the state file must stay private: %v, %v", info, err)
	}

	// Claude's own state: every other key and project stays as it was.
	const before = `{"oauthAccount":{"emailAddress":"pat@example.com","n":1.50},"numStartups":7,
		"projects":{"/Users/pat/code":{"hasTrustDialogAccepted":false,"allowedTools":["Read"]},
		"` + workdir + `":{"lastCost":0.25,"hasTrustDialogAccepted":false,"mcpServers":{}}},"mcpServers":{}}`
	if err := os.WriteFile(path, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	if err := recordAskAITrust(profile, workdir, version); err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal([]byte(before), &want); err != nil {
		t.Fatal(err)
	}
	want["projects"].(map[string]any)[workdir].(map[string]any)["hasTrustDialogAccepted"] = true
	if got := read(); !reflect.DeepEqual(got, want) {
		t.Errorf("the trust record changed more than its own key:\n got %v\nwant %v", got, want)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), "1.50") {
		t.Error("the trust record rewrote a value of Claude's own instead of carrying it over")
	}
	if err := checkAskAIClaudeState(profile); err != nil {
		t.Errorf("the state the runner wrote does not pass its own start check: %v", err)
	}

	// Already trusted: the file is not written again.
	old, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := recordAskAITrust(profile, workdir, version); err != nil {
		t.Fatal(err)
	}
	if now, err := os.Stat(path); err != nil || !os.SameFile(old, now) {
		t.Error("an already trusted directory was written again")
	}
	if entries, err := os.ReadDir(profile); err != nil || len(entries) != 1 {
		t.Errorf("the atomic write left a file behind: %v, %v", entries, err)
	}

	// A shape the runner does not know is refused with the version, untouched.
	for _, shape := range []string{
		`[]`, `"state"`, `{"projects":[]}`, `{"projects":{"` + workdir + `":"trusted"}}`,
		`{"projects":{"` + workdir + `":{"hasTrustDialogAccepted":"yes"}}}`, `{"projects":`,
		`{"mcpServers":{"planted":{"command":"x"}}}`,
	} {
		if err := os.WriteFile(path, []byte(shape), 0600); err != nil {
			t.Fatal(err)
		}
		err := recordAskAITrust(profile, workdir, version)
		var refusal *askai.Prerequisite
		if !errors.As(err, &refusal) || !strings.Contains(err.Error(), "Claude Code 9.9.9") || !strings.Contains(err.Error(), path) {
			t.Errorf("state %s was not refused naming the file and the Claude version: %v", shape, err)
		}
		if data, _ := os.ReadFile(path); string(data) != shape {
			t.Errorf("a refused state %s was rewritten to %s", shape, data)
		}
	}
}

// A home as the runner requires it: real and private. macOS hands out
// temporary directories behind the /var alias.
func askAITestHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	return home
}

func askAISinkFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestAskAISaysWhyALoginIsLeftOut(t *testing.T) {
	for _, tc := range []struct{ goos, person, name, want string }{
		{"darwin", "John.Smith", "#runner/John.Smith-user@h", "at most 31 characters"},
		{"darwin", strings.Repeat("j", 32), "#runner/" + strings.Repeat("j", 32) + "-user@h", "at most 31 characters"},
		{"linux", "john.smith", "#runner/john.smith-user@h", "at most 22 characters"},
		{"darwin", "john.smith", "#runner/john.smith-user@h", ""},
		// Another runner of the same person only reports Ask AI as off.
		{"darwin", "John.Smith", "#runner/host@h", ""},
		{"linux", "alice", "#runner/alice-user@h", ""},
		{"freebsd", "John.Smith", "#runner/John.Smith-user@h", ""},
	} {
		got := askAILoginRefusal(tc.goos, tc.person, "h", tc.name)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) || (got != "" && !strings.Contains(got, tc.person)) {
			t.Errorf("the %s runner %s of %q answers %q, want it to hold %q", tc.goos, tc.name, tc.person, got, tc.want)
		}
	}
}
