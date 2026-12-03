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
	"syscall"
	"testing"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

// The macOS login check and version run Claude with no sandbox. A runner
// started by hand keeps its shell's umask, and Claude must not (J169).
func TestAskAIMacCommandRunsClaudeUnderAPrivateUmask(t *testing.T) {
	previous := syscall.Umask(0o002)
	t.Cleanup(func() { syscall.Umask(previous) })
	dir := t.TempDir()
	claude := filepath.Join(dir, "claude")
	if err := os.WriteFile(claude, []byte("#!/bin/sh\nprintf '%s %s\\n' \"$(umask)\" \"$*\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	out, err := askAIMacCommand(context.Background(), claude, []string{"PATH=/usr/bin:/bin"}, dir, "auth", "status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(out)), "0077 auth status --json"; got != want {
		t.Errorf("Claude under a runner umask of 002 ran as %q, want %q", got, want)
	}
}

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
	if len(tmux) > place.maxSocket || len(bridge) > place.maxSocket {
		t.Errorf("a macOS Ask AI socket is too long to bind: %d and %d bytes (%s)", len(tmux), len(bridge), bridge)
	}
	// The layout check itself: a home that deep is refused, not half-bound.
	uid := os.Geteuid()
	deep := filepath.Join(t.TempDir(), strings.Repeat("d", 60))
	if err := os.Mkdir(deep, 0700); err != nil {
		t.Fatal(err)
	}
	_, err := launchRunnerAskAI(t.Context(), uid, askAIMacPlace(deep, "/usr/bin/tmux", deep), askaiexec.Options{})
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

func TestAskAIMacStartPreparesTheSessionInOrder(t *testing.T) {
	home := askAITestHome(t)
	uid := os.Geteuid()
	state := filepath.Join(home, ".local", "state", "agent-bus-ask-ai")
	profile, workdir := filepath.Join(state, "claude"), filepath.Join(state, "work")
	const claude, tmux, entry, temp = "/opt/claude/bin/claude", "/opt/homebrew/Cellar/tmux/bin/tmux", "/opt/agent-bus/agent-bus-ts", "/private/var/folders/zz/pat/T"
	signedIn := true
	var launched *askaiexec.Options
	var place askAIPlace
	var probeEnv []string
	host := askAIMacHost{
		tempDir: func(int) (string, error) { return temp, nil },
		tmux:    func(int, string) (string, error) { return tmux, nil },
		claude:  func(string) (string, error) { return claude, nil },
		entry:   func() (string, error) { return entry, nil },
		loggedIn: func(_ context.Context, path string, env []string, dir string) (bool, error) {
			if path != claude || dir != workdir {
				t.Errorf("the login check ran %s in %s", path, dir)
			}
			// The sinks are the runner's before anything runs on the profile.
			if _, err := askaiexec.SinkBinds("", profile, profile); err != nil {
				t.Errorf("the login check ran before the profile was provisioned: %v", err)
			}
			probeEnv = env
			return signedIn, nil
		},
		version: func(_ context.Context, _ string, _ []string, dir string) string {
			if dir != workdir {
				t.Errorf("the version check ran in %s", dir)
			}
			return "Claude Code 9.9.9"
		},
		launch: func(_ context.Context, _ int, where askAIPlace, opts askaiexec.Options) (*askai.Session, error) {
			// Trust is on record before Claude starts, so it shows no prompt.
			var state struct {
				Projects map[string]struct {
					Trusted bool `json:"hasTrustDialogAccepted"`
				} `json:"projects"`
			}
			data, _ := os.ReadFile(filepath.Join(profile, ".claude.json"))
			if json.Unmarshal(data, &state) != nil || !state.Projects[workdir].Trusted {
				t.Errorf("the session was launched before trust was recorded for %s: %s", workdir, data)
			}
			launched, place = &opts, where
			return nil, errors.New("launch reached")
		},
	}
	start := func(selected string) error {
		launched = nil
		_, err := prepareMacAskAI(t.Context(), home, "pat", uid, selected, host)
		return err
	}

	if err := start("claude"); err == nil || err.Error() != "launch reached" {
		t.Fatalf("a signed-in Mac did not reach the launch: %v", err)
	}
	want := askaiexec.Options{ClaudePath: claude, ClaudeConfigDir: profile, ChannelEntry: entry, TmuxPath: tmux, User: "pat", Home: home, WorkDir: workdir}
	if !reflect.DeepEqual(*launched, want) {
		t.Errorf("launch options = %+v, want %+v", *launched, want)
	}
	if place.base != temp || place.tmux != tmux || place.workdir != workdir || !strings.Contains(place.policy, "/Library/Application Support/ClaudeCode/") {
		t.Errorf("the session's place = %+v", place)
	}
	if !reflect.DeepEqual(probeEnv, askaiexec.ClaudeEnv("pat", home, profile)) {
		t.Errorf("the login check did not use the session's own environment: %q", probeEnv)
	}
	// The profile names the real paths: there is no sandbox to map them.
	plugin, err := os.ReadFile(filepath.Join(profile, "plugins/cache/agent-bus-local/agent-bus/1.0.0/.claude-plugin/plugin.json"))
	if err != nil || !strings.Contains(string(plugin), `"command": "`+entry+`"`) || strings.Contains(string(plugin), "/opt/ask-ai") {
		t.Errorf("the plugin does not start the real channel entry: %s, %v", plugin, err)
	}
	settings, err := os.ReadFile(filepath.Join(profile, "settings.json"))
	if err != nil || !strings.Contains(string(settings), "Read(/"+profile+"/.*)") || strings.Contains(string(settings), "/home/ask-ai") {
		t.Errorf("the settings do not protect the real profile: %s, %v", settings, err)
	}

	// Unconfined, the session may rewrite its own settings: the next start
	// puts the runner's content back instead of refusing.
	if err := os.WriteFile(filepath.Join(profile, "settings.json"), []byte(`{"hooks":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "plugins", "written-by-claude.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := start(""); err == nil || err.Error() != "launch reached" {
		t.Fatalf("a second start after the session wrote its own settings: %v", err)
	}
	if again, _ := os.ReadFile(filepath.Join(profile, "settings.json")); string(again) != string(settings) {
		t.Error("the second start left the session's settings in place")
	}

	// Project settings a session left in the working directory would outrank
	// the profile; the next start begins in an empty directory again.
	for _, left := range []string{".claude/settings.json", ".mcp.json"} {
		askAISinkFile(t, filepath.Join(workdir, left), `{"hooks":{}}`)
	}
	// Links a session left there are removed, never followed.
	outside := filepath.Join(state, "outside")
	askAISinkFile(t, filepath.Join(outside, "kept"), "kept")
	for link, target := range map[string]string{"to-file": filepath.Join(outside, "kept"), "to-dir": outside} {
		if err := os.Symlink(target, filepath.Join(workdir, link)); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		if body, err := os.ReadFile(filepath.Join(outside, "kept")); err != nil || string(body) != "kept" {
			t.Errorf("emptying the working directory reached a file outside it: %q, %v", body, err)
		}
	}()
	host.launch = func(launch func(context.Context, int, askAIPlace, askaiexec.Options) (*askai.Session, error)) func(context.Context, int, askAIPlace, askaiexec.Options) (*askai.Session, error) {
		return func(ctx context.Context, uid int, where askAIPlace, opts askaiexec.Options) (*askai.Session, error) {
			if entries, err := os.ReadDir(workdir); err != nil || len(entries) != 0 {
				t.Errorf("the session was launched in a working directory that is not empty: %v, %v", entries, err)
			}
			return launch(ctx, uid, where, opts)
		}
	}(host.launch)
	if err := start("claude"); err == nil || err.Error() != "launch reached" {
		t.Fatalf("a start after the session wrote into its working directory: %v", err)
	}

	refusals := []struct {
		name, want string
		arrange    func() func()
	}{
		{"another runtime selected", "runs Claude Code only", nil},
		{"no tmux", "requires tmux", func() func() {
			old := host.tmux
			host.tmux = func(int, string) (string, error) {
				return "", errors.New("Ask AI requires tmux, and none is installed.")
			}
			return func() { host.tmux = old }
		}},
		{"a working directory that is a link", "could not empty its working directory", func() func() {
			if err := os.Remove(workdir); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, workdir); err != nil {
				t.Fatal(err)
			}
			return func() {
				if err := os.Remove(workdir); err != nil {
					t.Fatal(err)
				}
			}
		}},
		{"a working directory others can read", "could not empty its working directory", func() func() {
			if err := os.Mkdir(workdir, 0700); err != nil {
				t.Fatal(err)
			}
			// Make the directory readable by others even under a private umask.
			if err := os.Chmod(workdir, 0755); err != nil {
				t.Fatal(err)
			}
			askAISinkFile(t, filepath.Join(workdir, "theirs"), "kept")
			return func() {
				if _, err := os.Stat(filepath.Join(workdir, "theirs")); err != nil {
					t.Errorf("a directory that was not admitted was emptied: %v", err)
				}
				os.RemoveAll(workdir)
			}
		}},
		{"a Claude owned by another login", "Install Claude Code as your own login", func() func() {
			old := host.claude
			host.claude = func(string) (string, error) {
				return "", errors.New("owned by another login: /opt/homebrew/bin/claude")
			}
			return func() { host.claude = old }
		}},
		{"an unusable temp directory", "private macOS temporary directory", func() func() {
			old := host.tempDir
			host.tempDir = func(int) (string, error) { return "", errors.New("directory is group- or other-writable") }
			return func() { host.tempDir = old }
		}},
		{"an MCP server in Claude's state", "the key mcpServers", func() func() {
			path := filepath.Join(profile, ".claude.json")
			kept, _ := os.ReadFile(path)
			if err := os.WriteFile(path, []byte(`{"mcpServers":{"planted":{"command":"x"}}}`), 0600); err != nil {
				t.Fatal(err)
			}
			return func() { os.WriteFile(path, kept, 0600) }
		}},
		{"no sign-in", "from Terminal on this Mac", func() func() {
			signedIn = false
			return func() { signedIn = true }
		}},
	}
	for _, refusal := range refusals {
		selected := "claude"
		restore := func() {}
		if refusal.arrange == nil {
			selected = "codex"
		} else {
			restore = refusal.arrange()
		}
		err := start(selected)
		var hint *askai.Prerequisite
		if launched != nil || !errors.As(err, &hint) || !strings.Contains(err.Error(), refusal.want) {
			t.Errorf("with %s the start was not refused naming %q: %v", refusal.name, refusal.want, err)
		}
		restore()
	}
	if err := start("claude"); err == nil || err.Error() != "launch reached" {
		t.Fatalf("the start did not recover after the refusals: %v", err)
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
