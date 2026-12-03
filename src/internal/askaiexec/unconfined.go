package askaiexec

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// On macOS an Ask AI session is the person's ordinary process: Claude under
// tmux with the dedicated profile, no sandbox and the person's own network
// (RD194). This file builds on every OS so Linux tests can run it.

// ManagedSettingsMac is where Claude on macOS reads the channel policy itself.
const ManagedSettingsMac = "/Library/Application Support/ClaudeCode/managed-settings.json"

// ClaudeEnv is the whole environment of an unconfined Claude process against
// the dedicated profile, for the session and for the runner's login check.
// Nothing of the runner's own environment is passed on.
func ClaudeEnv(user, home, profile string) []string {
	env := []string{
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin",
		"HOME=" + home, "USER=" + user, "LOGNAME=" + user,
		"CLAUDE_CONFIG_DIR=" + profile,
		"TERM=xterm-256color", "LANG=C.UTF-8",
	}
	for _, variable := range claudeSwitches {
		env = append(env, variable[0]+"="+variable[1])
	}
	return env
}

func unconfinedCommand(opts Options) []string {
	argv := append([]string{"/usr/bin/env", "-i"}, ClaudeEnv(opts.User, opts.Home, opts.ClaudeConfigDir)...)
	argv = append(argv, "AGENT_BUS_ASK_AI_BRIDGE="+opts.BridgeSocket)
	// The pane's command sets the umask itself: the tmux server that starts
	// it may be older than this launch.
	return PrivateUmask(append(argv, claudeArgv(opts.ClaudePath, opts.ClaudeSessionID)...)...)
}

func checkUnconfined(opts Options) error {
	if opts.Runtime != "" {
		return errors.New("Ask AI on macOS runs Claude Code only")
	}
	if !claudeSessionID.MatchString(opts.ClaudeSessionID) {
		return errors.New("invalid Ask AI Claude session ID")
	}
	if !sessionName.MatchString(opts.TmuxSession) {
		return errors.New("invalid Ask AI tmux session name")
	}
	for _, value := range []struct{ label, path string }{
		{"Claude executable", opts.ClaudePath}, {"Claude profile", opts.ClaudeConfigDir}, {"tmux executable", opts.TmuxPath},
		{"bridge socket", opts.BridgeSocket}, {"tmux socket", opts.TmuxSocket},
		{"home", opts.Home}, {"working directory", opts.WorkDir},
	} {
		if !filepath.IsAbs(value.path) || filepath.Clean(value.path) != value.path || strings.ContainsAny(value.path, "\r\n\x00=") {
			return fmt.Errorf("Ask AI %s requires an absolute, clean path", value.label)
		}
	}
	if opts.User == "" || strings.ContainsAny(opts.User, "\r\n\x00=") {
		return errors.New("Ask AI requires the login name of the session's owner")
	}
	if err := userDirectory("Claude profile", opts.ClaudeConfigDir, 0077); err != nil {
		return err
	}
	if err := userDirectory("tmux socket directory", filepath.Dir(opts.TmuxSocket), 0022); err != nil {
		return err
	}
	// Started in the home, Claude would load the person's own project
	// settings and hooks above the dedicated profile.
	if within(opts.WorkDir, opts.Home) || within(opts.WorkDir, opts.ClaudeConfigDir) || within(opts.ClaudeConfigDir, opts.WorkDir) {
		return errors.New("Ask AI requires a working directory of its own, apart from the home and the Claude profile")
	}
	if err := userDirectory("working directory", opts.WorkDir, 0077); err != nil {
		return err
	}
	if entries, err := os.ReadDir(opts.WorkDir); err != nil || len(entries) != 0 {
		return fmt.Errorf("Ask AI requires an empty working directory: %s", opts.WorkDir)
	}
	if opts.TmuxSocket == opts.BridgeSocket {
		return errors.New("Ask AI tmux and bridge sockets must differ")
	}
	if info, err := os.Lstat(opts.BridgeSocket); err != nil || info.Mode()&os.ModeSocket == 0 {
		return errors.New("Ask AI bridge path must name an existing Unix socket")
	}
	return nil
}

func launchUnconfined(ctx context.Context, opts Options) (*Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkUnconfined(opts); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	connection := tmuxSession{program: opts.TmuxPath, socket: opts.TmuxSocket, work: opts.WorkDir}
	start, stop := context.WithTimeout(ctx, startupWait)
	defer stop()
	argv := append([]string{"new-session", "-d", "-P", "-F", "#{session_id}", "-s", opts.TmuxSession, "-c", opts.WorkDir},
		unconfinedCommand(opts)...)
	out, err := connection.run(start, argv...)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("starting the detached Ask AI tmux session: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	connection.id = strings.TrimSpace(string(out))
	if !tmuxID.MatchString(connection.id) {
		cancel()
		return nil, errors.New("tmux did not return a valid Ask AI session ID")
	}
	process := &Process{done: make(chan struct{}), cancel: cancel}
	go func() {
		connection.wait(ctx)
		process.finish(connection.close())
	}()
	return process, nil
}

func within(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimRight(dir, "/")+"/")
}

func userDirectory(label, path string, deny fs.FileMode) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("reading Ask AI %s: %w", label, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || info.Mode().Perm()&deny != 0 || !ok || int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("Ask AI %s must be a real private directory owned by the runner user: %s", label, path)
	}
	return nil
}
