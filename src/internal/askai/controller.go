package askai

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"path/filepath"
	"sync"
	"time"
)

// A prerequisite carries a user-facing instruction with no process output or
// credential. Any unexpected startup error becomes a short generic refusal.
type Prerequisite struct {
	Hint    string
	Login   string
	Runtime string
}

func (e *Prerequisite) Error() string { return e.Hint }

// Controller starts one runtime for the owner's runner. The runner lifetime,
// rather than the request that first opened the panel, owns the process.
//
// The session lives on a lease of the web session's idle life: a panel
// request renews it, and a question in flight, a connected watch stream and an
// attached terminal hold it, each until it ends. A stop ends the session and
// reports a question in flight as interrupted.
type Controller struct {
	ctx    context.Context
	cancel context.CancelFunc
	idle   time.Duration
	start  func(context.Context, RuntimeChoice) (*Session, error)
	choose func(RuntimeChoice) (RuntimeChoice, error)
	jobs   *Jobs
	posts  *Posts
	work   sync.WaitGroup

	mu          sync.Mutex
	session     *Session
	generation  string
	active      bool
	activeJob   string
	watchers    int
	starting    bool
	closed      bool
	startCancel context.CancelFunc
	lastActive  time.Time
	last        Result
}

func NewController(ctx context.Context, idle time.Duration, start func(context.Context, RuntimeChoice) (*Session, error),
	jobs *Jobs, choose func(RuntimeChoice) (RuntimeChoice, error)) *Controller {
	ctx, cancel := context.WithCancel(ctx)
	c := &Controller{ctx: ctx, cancel: cancel, idle: idle, start: start, jobs: jobs, choose: choose}
	if jobs != nil {
		c.posts = OpenPosts(filepath.Dir(jobs.file))
	}
	go c.watchIdle()
	return c
}

func (c *Controller) Close() {
	c.cancel()
	c.mu.Lock()
	c.closed = true
	c.stop()
	c.mu.Unlock()
	c.work.Wait()
}

// stop ends the session and returns its stop error: the runtime may still
// be running, and its own record lets Reset retire it.
func (c *Controller) stop() error {
	if c.startCancel != nil {
		c.startCancel()
		c.startCancel = nil
	}
	var err error
	if c.session != nil {
		err = c.session.Close()
		c.session = nil
	}
	return err
}

const selectStart = " Select Start or Start again in the Ask AI panel."

// What a question that ended without an answer says besides its own reason.
const (
	sessionOpen  = " The session is still open, so you can ask again."
	stoppedByYou = "You stopped this question."
	askedClaude  = "Asked Claude to stop. It may still be finishing; the session is still open. An answer to this question will no longer appear as its answer here."
	endedByStop  = "This question was ended because the Ask AI session was stopped."
	stillWorking = "The AI is still working on a question. Select Stop this question first."
)

// stopFailed is what a person sees when the runtime did not stop; the
// runner logs the cause.
const stopFailed = " The session did not stop cleanly and may still be running: Start again retires it."

type resetting struct{}

// Resetting says a start is Reset's: it may retire a surviving session that
// an earlier start left behind, where Open refuses one.
func Resetting(ctx context.Context) bool { return ctx.Value(resetting{}) != nil }

// startSession runs under the controller lock, after the current session's
// busy and attach checks. Resolve the choice before retiring that session.
func (c *Controller) startSession(requested RuntimeChoice, reset bool) Result {
	runtime := Claude
	if c.choose != nil {
		var err error
		runtime, err = c.choose(requested)
		if err != nil {
			var hint *Prerequisite
			refusal := Failure("The Ask AI runtime choice could not be loaded.")
			if errors.As(err, &hint) {
				refusal = Failure(hint.Hint)
			}
			if c.session == nil {
				refusal.StartAgain = c.last.StartAgain
				c.last = refusal
			}
			return refusal
		}
	}
	c.stop()
	parent := c.ctx
	if reset {
		parent = context.WithValue(parent, resetting{}, true)
	}
	ctx, cancel := context.WithCancel(parent)
	// A start that waits on the person (a sign-in) says so while it runs.
	ctx = WithStartNote(ctx, func(p *Prerequisite) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.starting && ctx.Err() == nil {
			c.last = Result{State: Starting, Runtime: p.Runtime, Login: p.Login, Message: p.Hint}
		}
	})
	c.startCancel = cancel
	c.starting = true
	c.last = Result{State: Starting}
	go func() {
		session, err := c.start(ctx, runtime)
		c.mu.Lock()
		defer c.mu.Unlock()
		// A cancelled start is no longer the controller's: a later one may be running.
		if c.closed || ctx.Err() != nil {
			if session != nil {
				session.Close()
			}
			return
		}
		c.starting = false
		if err != nil {
			cancel()
			c.startCancel = nil
			var hint *Prerequisite
			if errors.As(err, &hint) {
				c.last = Result{State: Failed, Runtime: hint.Runtime, Login: hint.Login, Message: hint.Hint}
			} else {
				c.last = Failure("The Ask AI session could not start." + selectStart)
			}
			c.last.StartAgain = true
			return
		}
		c.session = session
		c.generation = rand.Text()
		c.last = Result{}
		if session.runtime.AcceptPost != nil {
			go c.servePosts(session)
		}
	}()
	return c.last
}

// Dispatch keeps readiness and status out of the model. Open starts a
// session when necessary. Status observes it. Renew extends a ready session.
func (c *Controller) Dispatch(ctx context.Context, req Request) Result {
	if c == nil {
		return Off()
	}
	if req.Action == History || req.Action == Watch {
		if c.jobs == nil {
			return Failure(jobsUnavailable)
		}
		if req.Action == History {
			return c.history()
		}
		c.hold(1)
		defer c.hold(-1)
		return c.jobs.watch(ctx, req.JobID, req.After)
	}
	if req.Action == Stop && req.JobID != "" {
		return c.stopQuestion(ctx, req.JobID)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.ctx.Err() != nil || ctx.Err() != nil {
		return Result{State: Failed, Away: true, Message: RunnerHelp("Your user-account runner is shutting down.",
			"Wait for it to come back, or start it on its host, then try again.")}
	}
	// Only a panel request renews the lease, so a lapse never ends the start
	// it asks for; status and history only observe it. A start never renews it. A
	// question holds it while it runs, and it runs again from the question's end.
	if req.Action != Status && req.Action != Stop && req.Action != Renew {
		c.lastActive = time.Now()
	}
	switch req.Action {
	case Open:
		if !c.starting && !c.active && (c.session == nil || c.session.state() == Failed) {
			return c.startSession(req.Runtime, false)
		}
		return c.observed(ctx)
	case Renew:
		if c.session != nil && c.session.state() == Ready {
			c.lastActive = time.Now()
		}
		return c.observed(ctx)
	case Status:
		return c.observed(ctx)
	case Reset, Compact:
		return c.control(ctx, req)
	case Stop:
		c.end("Ask AI stopped."+selectStart, endedByStop)
		return c.last
	case "prompt":
		return c.submit(req)
	default:
		return Failure("Unknown Ask AI action.")
	}
}

// submit runs under the controller lock. Save admission before handing the
// question to the session, and make the turn independent of the HTTP watcher.
func (c *Controller) submit(req Request) Result {
	if c.jobs == nil {
		return Failure(jobsUnavailable)
	}
	if !jobID.MatchString(req.JobID) {
		return Failure("Ask AI needs a job ID for this question.")
	}
	if old := c.jobs.find(req.JobID); old != nil {
		return Result{State: "job", Job: old}
	}
	session := c.session
	if session == nil || session.state() != Ready {
		return Failure("The question was not delivered." + selectStart)
	}
	if c.active || session.busy() {
		return Failure("The question was not delivered. The Ask AI session is answering another question.")
	}
	result := c.jobs.start(req.JobID, c.generation, req.Prompt)
	if result.Job == nil {
		return result
	}
	c.active, c.activeJob = true, req.JobID
	c.work.Go(func() {
		// The turn has no time limit: a person stops one that hangs.
		answer := session.deliver(c.ctx, req)
		c.mu.Lock()
		defer c.mu.Unlock()
		switch {
		case answer.State == Answer:
		case c.ctx.Err() != nil:
			answer = Result{State: Interrupted, Message: "The runner stopped before this question finished."}
		case c.session == session && session.state() == Ready && answer.Message != askedClaude:
			answer.Message += sessionOpen
		}
		// A job the session's end already reported keeps that report.
		c.jobs.update(req.JobID, answer.State, answer.Message)
		if c.activeJob == req.JobID {
			c.active, c.activeJob = false, ""
			c.lastActive = time.Now()
		}
	})
	return result
}

// stopWait bounds how long a stop waits for the runtime to confirm it, inside
// the Web Face's own 5 s for an answer.
var stopWait = 3 * time.Second

const notStopped = "The question could not be stopped: the AI did not confirm it and may still be working. Try again, or select Restart, which ends this conversation."

// stopQuestion stops one question and keeps the session. The request goes out
// under the controller lock, which admits a question too, so it never reaches a
// question other than the one it names. The reply is that question's ended job;
// one the runtime did not confirm in time stays active, and the reply says so.
func (c *Controller) stopQuestion(ctx context.Context, id string) Result {
	if c.jobs == nil {
		return Failure(jobsUnavailable)
	}
	c.mu.Lock()
	var err error
	if c.activeJob == id && c.session != nil {
		err = c.session.stopTurn(ctx)
	}
	job := c.jobs.find(id)
	c.mu.Unlock()
	if job == nil {
		return Failure("This question is no longer active.")
	}
	if err != nil {
		log.Printf("Ask AI: stopping a question: %v", err)
		return Failure(notStopped)
	}
	if !job.pending() {
		return Result{State: "job", Job: job}
	}
	ctx, cancel := context.WithTimeout(ctx, stopWait)
	defer cancel()
	if ended := c.jobs.watch(ctx, id, job.Sequence); ended.State != "watching" {
		return ended
	}
	// Whatever ends the question later, it was not this stop.
	c.mu.Lock()
	if c.activeJob == id && c.session != nil {
		c.session.forgetStop()
	}
	c.mu.Unlock()
	return Failure(notStopped)
}

// observed is the status with the newest post's time, by which a panel knows
// that there is one to read.
func (c *Controller) observed(ctx context.Context) Result {
	out := c.status(ctx)
	out.LatestPost = c.posts.latest()
	return out
}

// history carries the jobs, then as many of the newest posts as still fit one
// message: a post never costs an answer its place.
func (c *Controller) history() Result {
	out := c.jobs.history()
	if out.Jobs == nil {
		return out
	}
	c.mu.Lock()
	if c.session != nil {
		out.Session = c.generation
	}
	c.mu.Unlock()
	if posts := c.posts.newest(replyLimit - onWire(out)); len(posts) > 0 {
		out.Posts = &posts
	}
	return out
}

func (c *Controller) status(ctx context.Context) Result {
	if c.session == nil {
		if c.last.State != "" {
			return c.last
		}
		return Failure("The Ask AI session is stopped." + selectStart)
	}
	if c.session.state() == Failed {
		if reason := c.session.refusal.Load(); reason != nil {
			return Result{State: Failed, Runtime: c.session.runtimeName(), Message: reason.Hint, Login: reason.Login, StartAgain: true}
		}
		return Result{State: Failed, Message: "The Ask AI session closed." + selectStart, StartAgain: true}
	}
	out := Result{State: c.session.state(), Runtime: c.session.runtimeName()}
	if out.State == Ready {
		out.Login = "Signed in"
	}
	out.Attached = c.session.attached(ctx)
	if !out.Attached && c.watchers == 0 && !c.active {
		out.IdleUntil = c.lastActive.Add(c.idle).UnixMilli()
	}
	return out
}

func (c *Controller) control(ctx context.Context, req Request) Result {
	// Reset is the recovery from a start that failed, a refused one included.
	failed := c.session == nil && c.last.State == Failed || c.session != nil && c.session.state() == Failed
	if req.Action == Reset && !c.starting && !c.active && failed {
		return c.startSession(req.Runtime, true)
	}
	if c.starting || c.session == nil || c.session.state() != Ready {
		return Failure("The Ask AI session is not ready.")
	}
	if c.active || c.session.busy() {
		return Failure(stillWorking)
	}
	if c.session.attached(ctx) {
		return Failure("Detach the terminal before changing this conversation.")
	}
	if req.Action == Reset {
		return c.startSession(req.Runtime, true)
	}
	if err := c.session.compact(ctx); err != nil {
		if c.session.runtime.Name != "" || c.session.runtime.Compact == nil {
			return Failure(err.Error())
		}
		return Failure("The Ask AI session could not receive the compact request.")
	}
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

// expire ends a session whose lease lapsed. A question in flight, a connected
// watch stream and an attached terminal hold it, and the lease runs again from
// when they end.
func (c *Controller) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == nil && !c.starting {
		return
	}
	if c.active || c.watchers > 0 || c.session != nil && c.session.attached(c.ctx) {
		c.lastActive = time.Now()
		return
	}
	if time.Since(c.lastActive) < c.idle {
		return
	}
	c.end("The Ask AI session stopped after being idle."+selectStart, endedByStop)
}

// hold counts a watch stream that holds the lease; its end renews it.
func (c *Controller) hold(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.watchers += n
	c.lastActive = time.Now()
}

// end stops the session, a start in progress included. The reason stays the
// status, and a question in flight is reported as interrupted with its own.
func (c *Controller) end(reason, question string) {
	if c.activeJob != "" && c.jobs != nil {
		c.jobs.update(c.activeJob, Interrupted, question)
	}
	c.active, c.activeJob = false, ""
	err := c.stop()
	c.starting = false
	if err != nil {
		reason += stopFailed
	}
	c.last = Failure(reason)
	c.last.StartAgain = err != nil
}

type startNoteKey struct{}

// WithStartNote gives a start the way to say what it waits on.
func WithStartNote(ctx context.Context, note func(*Prerequisite)) context.Context {
	return context.WithValue(ctx, startNoteKey{}, note)
}

// StartNote shows a running start's state: what it waits on, while it waits.
func StartNote(ctx context.Context, p *Prerequisite) {
	if note, ok := ctx.Value(startNoteKey{}).(func(*Prerequisite)); ok {
		note(p)
	}
}
