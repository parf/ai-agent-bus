package askai

import (
	"context"
	"errors"
	"sync"
	"time"
)

const DefaultIdle = 15 * time.Minute

// A prerequisite carries a user-facing instruction with no process output or
// credential. Any unexpected startup error becomes a short generic refusal.
type Prerequisite struct {
	Hint  string
	Login string
}

func (e *Prerequisite) Error() string { return e.Hint }

// Controller starts one runtime for the owner's runner. The runner lifetime,
// rather than the request that first opened the panel, owns the process.
type Controller struct {
	ctx    context.Context
	cancel context.CancelFunc
	idle   time.Duration
	start  func(context.Context) (*Session, error)

	mu          sync.Mutex
	session     *Session
	starting    bool
	closed      bool
	startCancel context.CancelFunc
	lastActive  time.Time
	last        Result
}

func NewController(ctx context.Context, idle time.Duration, start func(context.Context) (*Session, error)) *Controller {
	ctx, cancel := context.WithCancel(ctx)
	c := &Controller{ctx: ctx, cancel: cancel, idle: idle, start: start}
	go c.watchIdle()
	return c
}

func (c *Controller) Close() {
	c.cancel()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.stop()
}

func (c *Controller) stop() {
	if c.startCancel != nil {
		c.startCancel()
		c.startCancel = nil
	}
	if c.session != nil {
		c.session.Close()
		c.session = nil
	}
}

func (c *Controller) launch() {
	ctx, cancel := context.WithCancel(c.ctx)
	c.startCancel = cancel
	c.starting = true
	c.last = Result{State: Starting, Runtime: "Claude Code"}
	go func() {
		session, err := c.start(ctx)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.starting = false
		if c.closed || ctx.Err() != nil {
			if session != nil {
				session.Close()
			}
			return
		}
		if err != nil {
			cancel()
			c.startCancel = nil
			var hint *Prerequisite
			if errors.As(err, &hint) {
				c.last = Result{State: Failed, Runtime: "Claude Code", Login: hint.Login, Message: hint.Hint}
			} else {
				c.last = Failure("The confined Claude session could not start.")
			}
			return
		}
		c.session = session
		c.lastActive = time.Now()
		c.last = Result{}
	}()
}

// Dispatch keeps readiness and status out of the model. Open starts a
// session when necessary. Status observes one without extending its life.
func (c *Controller) Dispatch(ctx context.Context, req Request) Result {
	if c == nil {
		return Off()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.ctx.Err() != nil || ctx.Err() != nil {
		return Failure("The user-account runner is shutting down.")
	}
	switch req.Action {
	case Open:
		if !c.starting && (c.session == nil || c.session.state() == Failed) {
			c.stop()
			c.launch()
		}
		return c.status(ctx)
	case Status:
		return c.status(ctx)
	case TakeProposal, DismissProposal:
		if c.session == nil || !proposalID.MatchString(req.ProposalID) {
			return Failure("This Ask AI proposal is no longer available.")
		}
		p := c.session.currentProposal(req.ProposalID, true)
		if p == nil {
			return Failure("This Ask AI proposal is no longer available.")
		}
		if req.Action == DismissProposal {
			return Result{State: "dismissed"}
		}
		return Result{State: "taken", Proposal: p}
	case Reset, Compact:
		return c.control(ctx, req.Action)
	case "prompt":
		session := c.session
		if session == nil {
			return Failure("The question was not delivered. Open Ask AI to start a Claude session.")
		}
		c.lastActive = time.Now()
		c.mu.Unlock()
		wait, cancel := context.WithTimeout(ctx, 90*time.Second)
		answer := session.deliver(wait, req)
		cancel()
		c.mu.Lock()
		if c.session == session {
			c.lastActive = time.Now()
		}
		return answer
	default:
		return Failure("Unknown Ask AI action.")
	}
}

func (c *Controller) status(ctx context.Context) Result {
	if c.session == nil {
		if c.last.State != "" {
			return c.last
		}
		return Failure("The Claude session is stopped. Open Ask AI to start it.")
	}
	if c.session.state() == Failed {
		return Failure("The Claude session closed. Open Ask AI to start a new session.")
	}
	out := Result{State: c.session.state(), Runtime: "Claude Code", Login: "Signed in"}
	out.Proposal = c.session.currentProposal("", false)
	out.Attached = c.session.attached(ctx)
	if !out.Attached && !c.session.busy() {
		out.IdleUntil = c.lastActive.Add(c.idle).UnixMilli()
	}
	return out
}

func (c *Controller) control(ctx context.Context, action string) Result {
	if c.starting || c.session == nil || c.session.state() != Ready {
		return Failure("The Claude session is not ready.")
	}
	if c.session.busy() || c.session.attached(ctx) {
		return Failure("Finish the current question and detach the terminal before changing this conversation.")
	}
	if action == Reset {
		c.stop()
		c.launch()
		return c.last
	}
	if c.session.runtime.Compact == nil {
		return Failure("Compaction is unavailable.")
	}
	if err := c.session.runtime.Compact(ctx); err != nil {
		return Failure("The Claude session could not receive the compact request.")
	}
	c.lastActive = time.Now()
	out := c.status(ctx)
	out.Message = "Compact requested."
	return out
}

func (c *Controller) watchIdle() {
	tick := time.NewTicker(max(time.Millisecond, min(c.idle/2, 10*time.Second)))
	defer tick.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-tick.C:
			c.expire()
		}
	}
}

func (c *Controller) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == nil || c.session.busy() || time.Since(c.lastActive) < c.idle {
		return
	}
	if c.session.attached(c.ctx) {
		c.lastActive = time.Now()
		return
	}
	c.stop()
	c.last = Failure("The Claude session stopped after being idle. Open Ask AI to start it again.")
}
