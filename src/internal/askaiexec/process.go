// Package askaiexec owns the terminal process of an Ask AI session: the
// person's own launcher in tmux. The caller owns the Bus bridge.
package askaiexec

import "context"

type Process struct {
	done   chan struct{}
	cancel context.CancelFunc
	socket string       // a launcher session's own tmux server socket
	kept   func() error // ends a server kept after its launcher exited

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
	if p.kept != nil {
		kept := p.kept
		p.kept = nil
		return kept()
	}
	return p.err
}

func (p *Process) finish(err error) {
	p.err = err
	close(p.done)
}
