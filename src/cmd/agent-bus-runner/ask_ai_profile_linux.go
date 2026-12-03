//go:build linux

package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

const (
	claudeHomeInside    = "/home/ask-ai"
	claudeProfileInside = claudeHomeInside + "/.claude"
	claudeChannelInside = "/opt/ask-ai/agent-bus-mcp"
	askAIPluginName     = "agent-bus@agent-bus-local"
	askAIPluginVersion  = "1.0.0"
)

//go:embed ask_ai_knowledge.md
var askAIKnowledge []byte

func mustOwnAskAIDir(path string, uid int, forbid fs.FileMode) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != uid || !info.IsDir() || info.Mode().Perm()&forbid != 0 {
		return fmt.Errorf("Ask AI needs a private directory owned by the runner user: %s", path)
	}
	return nil
}

func makeAskAIDir(path string, uid int, forbid fs.FileMode) error {
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return mustOwnAskAIDir(path, uid, forbid)
}

// Give Ask AI private state outside the normal Claude profile and Bus state.
func askAIStateDir(home string, uid int) (string, error) {
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil || resolved != home || !filepath.IsAbs(home) || home == "/" {
		return "", errors.New("Ask AI requires a real absolute home for the runner login.")
	}
	if err := mustOwnAskAIDir(home, uid, 0022); err != nil {
		return "", err
	}
	path := home
	for _, parent := range []string{".local", "state"} {
		path = filepath.Join(path, parent)
		if err := makeAskAIDir(path, uid, 0022); err != nil {
			return "", err
		}
	}
	path = filepath.Join(path, "agent-bus-ask-ai")
	if err := makeAskAIDir(path, uid, 0077); err != nil {
		return "", err
	}
	return path, nil
}

func askAIProfile(home string, uid int) (string, error) {
	state, err := askAIStateDir(home, uid)
	if err != nil {
		return "", err
	}
	profile := filepath.Join(state, "claude")
	if err := makeAskAIDir(profile, uid, 0077); err != nil {
		return "", err
	}
	return profile, nil
}

// Never make a socket, device or link to a host file part of the profile mount.
func checkAskAIProfile(profile string, uid int) error {
	return filepath.WalkDir(profile, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int(st.Uid) != uid || info.Mode().Perm()&0022 != 0 ||
			(!info.IsDir() && (!info.Mode().IsRegular() || st.Nlink != 1)) {
			return fmt.Errorf("Ask AI's profile contains an unsafe entry: %s", path)
		}
		return nil
	})
}

func provisionAskAIProfile(profile string) error {
	dir, err := os.OpenRoot(profile)
	if err != nil {
		return err
	}
	defer dir.Close()

	// Match the layout emitted by Claude's local-marketplace install. Use the
	// paths the sandbox sees. The dedicated settings belong to this runner;
	// login files and existing conversations are left to Claude.
	const market = "marketplace"
	const plugin = market + "/plugin"
	const installed = "plugins/cache/agent-bus-local/agent-bus/" + askAIPluginVersion
	marketPath := claudeProfileInside + "/" + market
	meta := map[string]any{"source": "directory", "path": marketPath}
	manifest := map[string]any{
		"name": "agent-bus", "version": askAIPluginVersion, "description": "Ask AI conversation and proposals",
		"mcpServers": map[string]any{"agent-bus": map[string]any{"command": claudeChannelInside, "args": []string{"channel"}}},
		"channels":   []map[string]string{{"server": "agent-bus"}},
	}
	files := []struct {
		path string
		data any
	}{
		{market + "/.claude-plugin/marketplace.json", map[string]any{
			"name": "agent-bus-local", "owner": map[string]string{"name": "AgentBus"},
			"plugins": []map[string]string{{"name": "agent-bus", "source": "./plugin", "description": "Ask AI conversation and proposals"}},
		}},
		{plugin + "/.claude-plugin/plugin.json", manifest},
		{installed + "/.claude-plugin/plugin.json", manifest},
		{"plugins/known_marketplaces.json", map[string]any{
			"agent-bus-local": map[string]any{"source": meta, "installLocation": marketPath},
		}},
		{"plugins/installed_plugins.json", map[string]any{
			"version": 2, "plugins": map[string]any{
				askAIPluginName: []map[string]string{{"scope": "user", "installPath": claudeProfileInside + "/" + installed, "version": askAIPluginVersion}},
			},
		}},
		{"settings.json", map[string]any{
			"extraKnownMarketplaces": map[string]any{"agent-bus-local": map[string]any{"source": meta}},
			"enabledPlugins":         map[string]bool{askAIPluginName: true},
			"permissions": map[string]any{"denyInsteadOfPrompting": true, "deny": []string{
				"Read(//home/ask-ai/.claude/.*)", "Read(//home/ask-ai/.claude/**/.credentials.json)", "Read(//home/ask-ai/.claude.json)",
			}},
		}},
	}
	for _, file := range files {
		if err := dir.MkdirAll(filepath.Dir(file.path), 0700); err != nil {
			return err
		}
		body, err := json.MarshalIndent(file.data, "", "  ")
		if err != nil {
			return err
		}
		if err := writeAskAIProfileFile(dir, file.path, append(body, '\n')); err != nil {
			return err
		}
	}
	return writeAskAIProfileFile(dir, "agent-bus-guide.md", askAIKnowledge)
}

func writeAskAIProfileFile(dir *os.Root, path string, data []byte) error {
	// Replace runner-owned artifacts atomically and never write through a link.
	tmp := path + ".staged"
	_ = dir.Remove(tmp)
	file, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	_, err = file.Write(data)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	return dir.Rename(tmp, path)
}

// Read only the boolean from the CLI status command. This probe has a private
// root and no network or inherited settings. It cannot start a login flow.
func askAIClaudeLoggedIn(ctx context.Context, claude, profile string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := []string{"--unshare-all", "--unshare-user", "--disable-userns", "--die-with-parent", "--clearenv",
		"--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp",
		"--ro-bind", "/usr/bin", "/usr/bin", "--ro-bind", "/bin", "/bin"}
	for _, path := range []string{"/usr/lib", "/usr/lib64", "/lib", "/lib64"} {
		args = append(args, "--ro-bind-try", path, path)
	}
	// The probe gets the session's view: state writable, sinks read-only.
	sinks, err := askaiexec.SinkBinds("", profile, claudeProfileInside)
	if err != nil {
		return false, err
	}
	args = append(append(args, "--bind", profile, claudeProfileInside), sinks...)
	args = append(args, "--ro-bind", claude, "/opt/ask-ai/claude",
		"--setenv", "HOME", claudeHomeInside, "--setenv", "CLAUDE_CONFIG_DIR", claudeProfileInside,
		"--setenv", "PATH", "/usr/bin", "--setenv", "DISABLE_TELEMETRY", "1", "--chdir", claudeHomeInside,
		"--", "/opt/ask-ai/claude", "auth", "status", "--json")
	cmd := exec.CommandContext(ctx, "/usr/bin/bwrap", args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	out, err := cmd.Output()
	var status struct{ LoggedIn *bool }
	if json.Unmarshal(out, &status) == nil && status.LoggedIn != nil {
		return *status.LoggedIn, nil
	}
	if err != nil {
		return false, errors.New("Ask AI could not check the dedicated Claude login in isolation.")
	}
	return false, errors.New("Claude did not report a login state in the dedicated profile.")
}
