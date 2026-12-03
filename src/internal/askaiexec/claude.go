package askaiexec

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	// Channel selector: https://code.claude.com/docs/en/mcp#push-messages-with-channels
	claudeChannel = "plugin:agent-bus@agent-bus-local"
	// Tool selection and permission: https://code.claude.com/docs/en/cli-reference#cli-flags
	claudeBuiltInTools = "WebSearch,WebFetch,Read,Glob,Grep"
	claudeAllowedTools = claudeBuiltInTools + ",mcp__plugin_agent-bus_agent-bus__reply,mcp__plugin_agent-bus_agent-bus__propose"
)

const startupWait = 12 * time.Second

// Every Ask AI Claude session gets these, confined or not.
// https://code.claude.com/docs/en/env-vars#variables
var claudeSwitches = [][2]string{
	// T-72 requires the legacy handshake for Claude channels.
	{"MCP_PROTOCOL_NEGOTIATION", "legacy"},
	{"DISABLE_TELEMETRY", "1"},
	{"DISABLE_AUTOUPDATER", "1"},
	{"DISABLE_ERROR_REPORTING", "1"},
	{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1"},
	{"ENABLE_CLAUDEAI_MCP_SERVERS", "false"},
}

// The one command line of an Ask AI Claude session: its channel and its tools.
func claudeArgv(claude, session string) []string {
	return []string{claude, "--session-id", session, "--channels", claudeChannel,
		"--tools", claudeBuiltInTools, "--allowedTools", claudeAllowedTools}
}

var claudeSessionID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

var sessionName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var tmuxID = regexp.MustCompile(`^\$[0-9]+$`)

type tmuxSession struct {
	program string
	socket  string
	work    string
	id      string
}

// Pass the program and its arguments as separate argv to tmux. tmux uses
// direct execution for multiple arguments, without evaluating a shell line.
func (s tmuxSession) run(ctx context.Context, args ...string) ([]byte, error) {
	return s.runEnv(ctx, []string{"PATH=/usr/bin:/bin", "HOME=" + s.work, "TERM=xterm-256color", "LANG=C.UTF-8"}, args...)
}

// runEnv gives tmux env; a server this call starts keeps it as its own.
func (s tmuxSession) runEnv(ctx context.Context, env []string, args ...string) ([]byte, error) {
	argv := append([]string{"-f", "/dev/null", "-S", s.socket}, args...)
	cmd := exec.CommandContext(ctx, s.program, argv...)
	cmd.Dir = s.work
	cmd.Env = env
	return cmd.CombinedOutput()
}

func (s tmuxSession) waitReady(ctx context.Context) error {
	deadline := time.NewTicker(25 * time.Millisecond)
	defer deadline.Stop()
	for {
		data, err := os.ReadFile(filepath.Join(s.work, "startup"))
		if err == nil {
			switch string(data) {
			case "ready\n":
				return nil
			default:
				return fmt.Errorf("Ask AI sandbox startup refused: %s", strings.TrimSpace(string(data)))
			}
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("reading Ask AI sandbox readiness: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("Ask AI sandbox did not become ready: %w", ctx.Err())
		case <-deadline.C:
		}
	}
}

func (s tmuxSession) wait(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			check, cancel := context.WithTimeout(ctx, time.Second)
			_, err := s.run(check, "has-session", "-t", s.id)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func (s tmuxSession) close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := s.run(ctx, "kill-session", "-t", s.id)
	if err == nil || strings.Contains(string(out), "can't find session") ||
		strings.Contains(string(out), "no server running") || strings.Contains(string(out), "failed to connect to server") {
		return nil
	}
	return fmt.Errorf("stopping Ask AI tmux session %s: %w (%s)", s.id, err, strings.TrimSpace(string(out)))
}
