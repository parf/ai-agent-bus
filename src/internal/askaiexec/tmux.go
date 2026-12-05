package askaiexec

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// How long a launcher start has to bring its tmux session up.
const startupWait = 12 * time.Second

var claudeSessionID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// An Ask AI session is named by its bus name (askai.SessionName); no colon, which a target would split at.
var sessionName = regexp.MustCompile(`^[#A-Za-z0-9_./@-]{1,128}$`)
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

// wait returns when the session ends: true when its launcher exited and
// left its pane (remain-on-exit), false when the session itself is gone.
func (s tmuxSession) wait(ctx context.Context) bool {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
			check, cancel := context.WithTimeout(ctx, time.Second)
			out, err := s.run(check, "display-message", "-p", "-t", s.id, "#{pane_dead}")
			cancel()
			if err != nil {
				return false
			}
			if strings.TrimSpace(string(out)) == "1" {
				return true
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
