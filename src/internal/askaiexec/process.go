// Package askaiexec owns the confined terminal process for an Ask AI session.
// The caller owns the Bus bridge and provisions the dedicated runtime profile.
package askaiexec

import "context"

type Runtime string

const (
	Codex    Runtime = "codex"
	OpenCode Runtime = "opencode"
)

type Options struct {
	// An empty runtime selects the existing Claude channel.
	Runtime         Runtime
	NativePath      string
	NativeProfile   string
	Knowledge       []byte
	ClaudePath      string
	ClaudeSessionID string
	ClaudeConfigDir string
	BridgeSocket    string
	TmuxSocket      string
	TmuxSession     string
	ChannelEntry    string

	// The unconfined macOS session: the tmux to run, the person's login and
	// home, and the empty directory the session starts in.
	TmuxPath string
	User     string
	Home     string
	WorkDir  string
}

type Process struct {
	done   chan struct{}
	cancel context.CancelFunc
	socket string // a launcher session's own tmux server socket

	err error
}

// Socket is a launcher session's own tmux server socket.
func (p *Process) Socket() string { return p.socket }

// Done closes after the session and its resources have been released.
func (p *Process) Done() <-chan struct{} { return p.done }

// Close stops this session and returns any session cleanup error.
func (p *Process) Close() error {
	p.cancel()
	<-p.done
	return p.err
}

func (p *Process) finish(err error) {
	p.err = err
	close(p.done)
}
