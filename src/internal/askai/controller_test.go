package askai

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// testLease stands for the runner's lease, the web session's idle life.
const testLease = 30 * time.Minute

func testController(ctx context.Context, idle time.Duration, start func(context.Context) (*Session, error), jobs *Jobs) *Controller {
	return NewController(ctx, idle, func(ctx context.Context, _ RuntimeChoice) (*Session, error) {
		return start(ctx)
	}, jobs, nil)
}

func awaitAskAIState(t *testing.T, ctx context.Context, controller *Controller, state string) Result {
	t.Helper()
	for {
		got := controller.Dispatch(ctx, Request{Action: Status})
		if got.State == state {
			return got
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for Ask AI %s, last result %+v", state, got)
		case <-time.After(time.Millisecond):
		}
	}
}

func TestAskAILifetimeSurvivesOpenAndResetStopsOnlyItsSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	type peer struct {
		conn     net.Conn
		lifetime context.Context
	}
	peers := make(chan peer, 2)
	var stopped, compacted atomic.Int32
	var attached atomic.Bool
	controller := testController(ctx, testLease, func(lifetime context.Context) (*Session, error) {
		conn, other := net.Pipe()
		peers <- peer{other, lifetime}
		return NewSession(conn, Runtime{
			Stop:     func() error { stopped.Add(1); return nil },
			Attached: func(context.Context) bool { return attached.Load() },
			Compact:  func(context.Context) error { compacted.Add(1); return nil },
		}), nil
	}, nil)
	defer controller.Close()
	request, answered := context.WithCancel(ctx)
	if got := controller.Dispatch(request, Request{Action: Open}); got.State != Starting {
		t.Fatalf("open did not start its session: %+v", got)
	}
	answered()
	takePeer := func() peer {
		t.Helper()
		select {
		case p := <-peers:
			t.Cleanup(func() { _ = p.conn.Close() })
			_ = p.conn.SetDeadline(time.Now().Add(time.Second))
			if err := json.NewEncoder(p.conn).Encode(packet{Kind: Ready}); err != nil {
				t.Fatal(err)
			}
			return p
		case <-ctx.Done():
			t.Fatal("the runtime never started")
			return peer{}
		}
	}
	first := takePeer()
	ready := awaitAskAIState(t, ctx, controller, Ready)
	if first.lifetime.Err() != nil || ready.Login != "Signed in" || ready.IdleUntil == 0 {
		t.Fatalf("request cancellation ended the session, or its health was incomplete: %+v", ready)
	}
	if got := controller.Dispatch(ctx, Request{Action: Status}); got.IdleUntil != ready.IdleUntil {
		t.Fatalf("a passive status check moved the idle deadline: %+v", got)
	}

	attached.Store(true)
	if got := controller.Dispatch(ctx, Request{Action: Compact}); got.State != Failed || compacted.Load() != 0 {
		t.Fatalf("compacted while a terminal was attached: %+v", got)
	}
	attached.Store(false)
	if got := controller.Dispatch(ctx, Request{Action: Compact}); got.State != Ready || compacted.Load() != 1 {
		t.Fatalf("compact did not reach the bound runtime: %+v", got)
	}
	if got := controller.Dispatch(ctx, Request{Action: Reset}); got.State != Starting {
		t.Fatalf("reset did not start a new session: %+v", got)
	}
	second := takePeer()
	awaitAskAIState(t, ctx, controller, Ready)
	if stopped.Load() != 1 || first.lifetime.Err() == nil || second.lifetime.Err() != nil {
		t.Fatalf("reset did not replace only its session: stops=%d", stopped.Load())
	}
}

func TestAskAIRenewAfterStopNeverStarts(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	runner, peer := net.Pipe()
	defer runner.Close()
	defer peer.Close()
	if err := peer.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	choices := 0
	controller := NewController(ctx, testLease, func(context.Context, RuntimeChoice) (*Session, error) {
		return NewSession(runner, Runtime{}), nil
	}, nil, func(RuntimeChoice) (RuntimeChoice, error) {
		choices++
		return Claude, nil
	})
	defer controller.Close()
	controller.Dispatch(ctx, Request{Action: Open})
	if err := json.NewEncoder(peer).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	awaitAskAIState(t, ctx, controller, Ready)
	controller.mu.Lock()
	controller.lastActive = time.Now().Add(-time.Minute)
	controller.mu.Unlock()
	ready := controller.Dispatch(ctx, Request{Action: Status})
	if renewed := controller.Dispatch(ctx, Request{Action: Renew}); renewed.State != Ready || renewed.IdleUntil <= ready.IdleUntil {
		t.Fatalf("ready session did not renew its lease: before %+v, after %+v", ready, renewed)
	}

	// The status reached the browser before Stop, but the renewal came after it.
	awaitAskAIState(t, ctx, controller, Ready)
	stopped := controller.Dispatch(ctx, Request{Action: Stop})
	if got := controller.Dispatch(ctx, Request{Action: Renew}); got != stopped || choices != 1 {
		t.Fatalf("renew after stop must return the stopped state without starting: got %+v, choices %d", got, choices)
	}
}

// A start refused because an earlier session survives is recovered by Reset,
// whose start alone may retire that session; Open never does.
func TestAskAIResetAfterAFailedStartRetiresWhereOpenDoesNot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	starts := make(chan bool, 4)
	controller := testController(ctx, testLease, func(start context.Context) (*Session, error) {
		starts <- Resetting(start)
		return nil, &Prerequisite{Hint: "an Ask AI session is already running; Start again ends it"}
	}, nil)
	defer controller.Close()
	if got := controller.Dispatch(ctx, Request{Action: Reset}); got.State != Failed || len(starts) != 0 {
		t.Fatalf("reset with no session to recover started one: %+v", got)
	}
	for i, c := range []struct {
		action string
		retire bool
	}{{Open, false}, {Reset, true}, {Open, false}} {
		if got := controller.Dispatch(ctx, Request{Action: c.action}); got.State != Starting {
			t.Fatalf("%d %s did not start: %+v", i, c.action, got)
		}
		select {
		case retire := <-starts:
			if retire != c.retire {
				t.Fatalf("%d %s started with Resetting = %v", i, c.action, retire)
			}
		case <-ctx.Done():
			t.Fatalf("%d %s never started", i, c.action)
		}
		if got := awaitAskAIState(t, ctx, controller, Failed); !got.StartAgain || !strings.Contains(got.Message, "Start again ends it") {
			t.Fatalf("%d %s failed with %+v", i, c.action, got)
		}
	}
}

// A question in flight holds the lease with the panel closed, and the lease
// runs again from the question's end.
func TestAskAILeaseHoldsWhileAQuestionRunsAndRestartsAtItsEnd(t *testing.T) {
	q := newQuestion(t, "")
	q.lapse()
	if q.stopped.Load() {
		t.Fatal("the lease lapsed while a question was in flight")
	}
	if status := q.controller.Dispatch(q.ctx, Request{Action: Status}); status.IdleUntil != 0 {
		t.Fatalf("a running question shows an idle end: %+v", status)
	}
	// Only the question's own end may start the lease again.
	q.controller.mu.Lock()
	q.controller.lastActive = time.Now().Add(-testLease - time.Second)
	q.controller.mu.Unlock()
	q.send(packet{Kind: Answer, ID: q.turn, Text: "fixture result"})
	if job := q.ended(); job.State != Answer {
		t.Fatalf("the question ended as %+v", job)
	}
	q.controller.expire()
	if q.stopped.Load() {
		t.Fatal("the lease did not start again at the question's end")
	}
	if status := q.controller.Dispatch(q.ctx, Request{Action: Status}); status.IdleUntil == 0 {
		t.Fatalf("an idle session shows no idle end: %+v", status)
	}
	q.lapse()
	if !q.stopped.Load() {
		t.Fatal("a lapsed lease left an idle session running")
	}
}

// question is a ready session with one question in flight; the test is its
// runtime. An empty name is Claude.
type question struct {
	t          *testing.T
	ctx        context.Context
	controller *Controller
	peer       net.Conn
	read       *json.Decoder
	turn       string // the turn's id on the bridge
	stopped    atomic.Bool
	escapes    atomic.Int32
	escape     error
}

func newQuestion(t *testing.T, name string) *question {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	runner, peer := net.Pipe()
	t.Cleanup(func() { peer.Close() })
	_ = peer.SetDeadline(time.Now().Add(4 * time.Second))
	q := &question{t: t, ctx: ctx, peer: peer, read: json.NewDecoder(peer)}
	q.controller = testController(ctx, testLease, func(context.Context) (*Session, error) {
		return NewSession(runner, Runtime{
			Name:      name,
			Stop:      func() error { q.stopped.Store(true); return nil },
			Compact:   func(context.Context) error { return nil },
			Interrupt: func(context.Context) error { q.escapes.Add(1); return q.escape },
		}), nil
	}, testJobs(t))
	t.Cleanup(func() { q.controller.Close() })
	q.controller.Dispatch(ctx, Request{Action: Open})
	q.send(packet{Kind: Ready})
	awaitAskAIState(t, ctx, q.controller, Ready)
	q.turn = q.ask(testJobID)
	return q
}

func (q *question) send(msg packet) {
	q.t.Helper()
	if err := json.NewEncoder(q.peer).Encode(msg); err != nil {
		q.t.Fatal(err)
	}
}

func (q *question) receive() packet {
	q.t.Helper()
	var msg packet
	if err := q.read.Decode(&msg); err != nil {
		q.t.Fatal(err)
	}
	return msg
}

func (q *question) ask(id string) string {
	q.t.Helper()
	if got := q.controller.Dispatch(q.ctx, Request{Action: "prompt", JobID: id, Prompt: "fixture turn"}); got.Job == nil || got.Job.State != Accepted {
		q.t.Fatalf("question was not admitted: %+v", got)
	}
	return q.receive().ID
}

func (q *question) lapse() {
	q.controller.mu.Lock()
	q.controller.lastActive = time.Now().Add(-testLease - time.Second)
	q.controller.mu.Unlock()
	q.controller.expire()
}

func (q *question) job(id string) *Job {
	q.controller.mu.Lock()
	defer q.controller.mu.Unlock()
	return q.controller.jobs.find(id)
}

func (q *question) endedJob(id string) *Job {
	q.t.Helper()
	for {
		q.controller.mu.Lock()
		job, active := q.controller.jobs.find(id), q.controller.activeJob == id
		q.controller.mu.Unlock()
		if job != nil && !job.pending() && !active {
			return job
		}
		if q.ctx.Err() != nil {
			q.t.Fatalf("the question never ended: %+v", job)
		}
		time.Sleep(time.Millisecond)
	}
}

func (q *question) ended() *Job { q.t.Helper(); return q.endedJob(testJobID) }

const secondJobID = "72300000-0000-4000-8000-000000000002"

// The turn has no time limit: its context carries no deadline.
func TestAskAIQuestionHasNoTimeLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		runner, peer := net.Pipe()
		defer peer.Close()
		controller := testController(ctx, testLease, func(context.Context) (*Session, error) {
			return NewSession(runner, Runtime{}), nil
		}, testJobs(t))
		defer controller.Close()
		controller.Dispatch(ctx, Request{Action: Open})
		if err := json.NewEncoder(peer).Encode(packet{Kind: Ready}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		controller.Dispatch(ctx, Request{Action: "prompt", JobID: testJobID, Prompt: "fixture turn"})
		var msg packet
		if err := json.NewDecoder(peer).Decode(&msg); err != nil {
			t.Fatal(err)
		}
		// Longer than the old limit and than the whole lease, with the panel closed.
		time.Sleep(3 * testLease)
		synctest.Wait()
		if job := controller.jobs.find(testJobID); job == nil || job.State != Accepted {
			t.Fatalf("a long question did not stay active: %+v", job)
		}
		if err := json.NewEncoder(peer).Encode(packet{Kind: Answer, ID: msg.ID, Text: "late but whole"}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if job := controller.jobs.find(testJobID); job.State != Answer || job.Message != "late but whole" {
			t.Fatalf("the long question's answer = %+v", job)
		}
	})
}

// Claude confirms no stop: the panel says it was asked, the question ends, its
// late answer is dropped, and the next question gets its own.
func TestAskAIStopsAClaudeQuestionWithOneEscapeAndDropsItsLateAnswer(t *testing.T) {
	q := newQuestion(t, "")
	got := q.controller.Dispatch(q.ctx, Request{Action: Stop, JobID: testJobID})
	if got.Job == nil || got.Job.State != Interrupted || got.Job.Message != askedClaude {
		t.Fatalf("stopping a Claude question = %+v, job %+v", got, got.Job)
	}
	q.ended()
	// A second stop, and one for a question nobody knows, press nothing.
	if again := q.controller.Dispatch(q.ctx, Request{Action: Stop, JobID: testJobID}); again.Job == nil || again.Job.State != Interrupted {
		t.Fatalf("a second stop = %+v", again)
	}
	next := q.ask(secondJobID)
	q.controller.Dispatch(q.ctx, Request{Action: Stop, JobID: testJobID})
	if got := q.controller.Dispatch(q.ctx, Request{Action: Stop, JobID: "72300000-0000-4000-8000-000000000009"}); got.State != Failed {
		t.Fatalf("stopping an unknown question = %+v", got)
	}
	if n := q.escapes.Load(); n != 1 {
		t.Fatalf("Escape was pressed %d times, want once", n)
	}
	q.send(packet{Kind: Answer, ID: q.turn, Text: "late answer to the stopped question"})
	q.send(packet{Kind: Answer, ID: next, Text: "its own answer"})
	if job := q.endedJob(secondJobID); job.State != Answer || job.Message != "its own answer" {
		t.Fatalf("the next question = %+v", job)
	}
	if job := q.job(testJobID); job.State != Interrupted || job.Message != askedClaude {
		t.Fatalf("the stopped question changed to %+v", job)
	}
	if q.stopped.Load() {
		t.Fatal("stopping a question ended the session")
	}
}

// An answer the journal cannot keep is never told as one: the panel hears that
// the history is unavailable, and the runtime was told only that it was sent.
func TestAskAIAnswerTheJournalCannotKeepIsNotToldAsAnswered(t *testing.T) {
	q := newQuestion(t, "")
	q.controller.jobs.mu.Lock()
	q.controller.jobs.file = filepath.Join(t.TempDir(), "missing", "recent.json")
	q.controller.jobs.mu.Unlock()
	q.send(packet{Kind: Answer, ID: q.turn, Text: "lost answer"})
	if got := q.controller.Dispatch(q.ctx, Request{Action: Watch, JobID: testJobID, After: 1}); got.State != Failed || got.Message != jobsUnavailable {
		t.Fatalf("an answer that could not be saved = %+v, job %+v", got, got.Job)
	}
}

func TestAskAIEscapeThatFailsLeavesTheQuestionActive(t *testing.T) {
	q := newQuestion(t, "")
	q.escape = errors.New("no terminal")
	asked := time.Now()
	if got := q.controller.Dispatch(q.ctx, Request{Action: Stop, JobID: testJobID}); got.State != Failed || got.Message != notStopped {
		t.Fatalf("a failed Escape = %+v", got)
	}
	if took := time.Since(asked); took > stopWait/2 {
		t.Fatalf("a known failure was told only after %v", took)
	}
	if job := q.job(testJobID); job.State != Accepted {
		t.Fatalf("the question that was not stopped = %+v", job)
	}
}

// Codex and OpenCode confirm a stop with the turn's own end.
func TestAskAIStopsANativeQuestionOnlyOnceTheRuntimeConfirms(t *testing.T) {
	q := newQuestion(t, "Codex")
	stopping := make(chan Result, 1)
	go func() { stopping <- q.controller.Dispatch(q.ctx, Request{Action: Stop, JobID: testJobID}) }()
	if msg := q.receive(); msg.Kind != Stop || msg.ID != q.turn {
		t.Fatalf("the stop on the bridge = %+v, want turn %s", msg, q.turn)
	}
	if job := q.job(testJobID); job.State != Accepted {
		t.Fatalf("told as ended before the runtime said so: %+v", job)
	}
	q.send(packet{Kind: Failed, ID: q.turn, Text: "The question was stopped."})
	if got := <-stopping; got.Job == nil || got.Job.State != Interrupted || got.Job.Message != stoppedByYou+sessionOpen {
		t.Fatalf("a confirmed stop = %+v, job %+v", got, got.Job)
	}
	q.ended()
	if next := q.ask(secondJobID); next == q.turn {
		t.Fatal("the next question reused the stopped turn's id")
	}
	if q.escapes.Load() != 0 || q.stopped.Load() {
		t.Fatal("a native stop pressed Escape or ended the session")
	}
}

// A runtime that ignores the stop, such as a launcher that does not act on it.
func TestAskAINativeStopThatIsIgnoredLeavesTheQuestionActive(t *testing.T) {
	defer func(was time.Duration) { stopWait = was }(stopWait)
	stopWait = 30 * time.Millisecond
	q := newQuestion(t, "OpenCode")
	stopping := make(chan Result, 1)
	go func() { stopping <- q.controller.Dispatch(q.ctx, Request{Action: Stop, JobID: testJobID}) }()
	q.receive()
	if got := <-stopping; got.State != Failed || got.Message != notStopped {
		t.Fatalf("an ignored stop = %+v", got)
	}
	if job := q.job(testJobID); job.State != Accepted {
		t.Fatalf("the question that was not stopped = %+v", job)
	}
	// What ends it later is told as itself, not as the person's stop.
	q.send(packet{Kind: Failed, ID: q.turn, Text: "The provider refused."})
	if job := q.ended(); job.State != Failed || job.Message != "The provider refused."+sessionOpen {
		t.Fatalf("a later failure = %+v", job)
	}
}

// A launcher that does not know the packet closes the bridge. The runner
// survives it, and the question is never told as stopped.
func TestAskAIStopToALauncherThatClosesTheBridgeIsNotToldAsStopped(t *testing.T) {
	q := newQuestion(t, "Codex")
	stopping := make(chan Result, 1)
	go func() { stopping <- q.controller.Dispatch(q.ctx, Request{Action: Stop, JobID: testJobID}) }()
	q.receive()
	q.peer.Close()
	<-stopping
	if job := q.ended(); job.State != Failed || strings.Contains(job.Message, stoppedByYou) || strings.Contains(job.Message, "still open") {
		t.Fatalf("a lost connection = %+v", job)
	}
}

// Reset and Compact never cut off a question; the whole-session stop does, and
// says why the question ended.
func TestAskAIResetAndCompactAreRefusedDuringAQuestion(t *testing.T) {
	q := newQuestion(t, "")
	for _, action := range []string{Reset, Compact} {
		if got := q.controller.Dispatch(q.ctx, Request{Action: action}); got.State != Failed || got.Message != stillWorking {
			t.Fatalf("%s during a question = %+v", action, got)
		}
	}
	if q.stopped.Load() || q.job(testJobID).State != Accepted {
		t.Fatal("a refused change touched the question or its session")
	}
	q.controller.Dispatch(q.ctx, Request{Action: Stop})
	if job := q.ended(); job.State != Interrupted || job.Message != endedByStop {
		t.Fatalf("the question after a session stop = %+v", job)
	}
	if got := q.controller.Dispatch(q.ctx, Request{Action: Reset}); got.State != Starting {
		t.Fatalf("a restart after the stop = %+v", got)
	}
}

// Stop ends the session at once, the question in flight included, as the
// face asks on sign-out.
func TestAskAIStopEndsTheSessionAndItsQuestion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	runner, peer := net.Pipe()
	defer peer.Close()
	_ = peer.SetDeadline(time.Now().Add(2 * time.Second))
	var stopped atomic.Bool
	controller := testController(ctx, testLease, func(context.Context) (*Session, error) {
		return NewSession(runner, Runtime{Stop: func() error { stopped.Store(true); return nil }}), nil
	}, testJobs(t))
	defer controller.Close()
	controller.Dispatch(ctx, Request{Action: Open})
	if err := json.NewEncoder(peer).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	awaitAskAIState(t, ctx, controller, Ready)
	controller.Dispatch(ctx, Request{Action: "prompt", JobID: testJobID, Prompt: "fixture turn"})
	var msg packet
	if err := json.NewDecoder(peer).Decode(&msg); err != nil {
		t.Fatal(err)
	}
	got := controller.Dispatch(ctx, Request{Action: Stop})
	if !stopped.Load() || got.State != Failed || !strings.Contains(got.Message, "Ask AI stopped") {
		t.Fatalf("stop = %+v, session stopped %v", got, stopped.Load())
	}
	if job := controller.Dispatch(ctx, Request{Action: Watch, JobID: testJobID, After: 1}).Job; job == nil || job.State != Interrupted {
		t.Fatalf("the question in flight after stop: %+v", job)
	}
	// Stop with nothing running is harmless, and Open starts again.
	if got := controller.Dispatch(ctx, Request{Action: Stop}); got.State != Failed {
		t.Fatalf("a second stop = %+v", got)
	}
	if got := controller.Dispatch(ctx, Request{Action: Open}); got.State != Starting {
		t.Fatalf("open after stop = %+v", got)
	}
}

// A start in progress is stopped too, and it never comes back as ready.
func TestAskAIStopCancelsAStartInProgress(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	var stopped atomic.Bool
	controller := testController(ctx, testLease, func(start context.Context) (*Session, error) {
		close(started)
		<-release
		runner, peer := net.Pipe()
		t.Cleanup(func() { peer.Close() })
		go json.NewEncoder(peer).Encode(packet{Kind: Ready})
		return NewSession(runner, Runtime{Stop: func() error { stopped.Store(true); return nil }}), nil
	}, nil)
	defer controller.Close()
	controller.Dispatch(ctx, Request{Action: Open})
	<-started
	if got := controller.Dispatch(ctx, Request{Action: Stop}); got.State != Failed {
		t.Fatalf("stop during a start = %+v", got)
	}
	close(release)
	for deadline := time.Now().Add(time.Second); !stopped.Load(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the stopped start's session was left running")
		}
	}
	if got := controller.Dispatch(ctx, Request{Action: Status}); got.State != Failed || !strings.Contains(got.Message, "Ask AI stopped") {
		t.Fatalf("status after a stopped start = %+v", got)
	}
}

func TestAskAISessionStopsAfterTheIdleLimitDespiteStatusPolls(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	runner, peer := net.Pipe()
	defer peer.Close()
	_ = peer.SetWriteDeadline(time.Now().Add(time.Second))
	stopped := make(chan struct{})
	controller := testController(ctx, 120*time.Millisecond, func(context.Context) (*Session, error) {
		return NewSession(runner, Runtime{Stop: func() error { close(stopped); return nil }}), nil
	}, nil)
	defer controller.Close()
	controller.Dispatch(ctx, Request{Action: Open})
	if err := json.NewEncoder(peer).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	ready := awaitAskAIState(t, ctx, controller, Ready)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stopped:
			got := controller.Dispatch(ctx, Request{Action: Status})
			if got.State != Failed || !strings.Contains(got.Message, "stopped after being idle") {
				t.Fatalf("idle stop was not reported to the panel: %+v", got)
			}
			return
		case <-tick.C:
			got := controller.Dispatch(ctx, Request{Action: Status})
			if got.State == Ready && got.IdleUntil != ready.IdleUntil {
				t.Fatalf("passive status extended the idle limit: %+v", got)
			}
		case <-ctx.Done():
			t.Fatal("live session survived its idle limit during passive status polls")
		}
	}
}

// An attached terminal holds the lease with no panel open; the lease runs
// from the detach, and a detached session then lapses.
func TestAskAILeaseHeldByAnAttachedTerminalRunsFromTheDetach(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	runner, peer := net.Pipe()
	defer peer.Close()
	_ = peer.SetDeadline(time.Now().Add(2 * time.Second))
	var stopped, attached atomic.Bool
	controller := testController(ctx, testLease, func(context.Context) (*Session, error) {
		return NewSession(runner, Runtime{Stop: func() error { stopped.Store(true); return nil }, Attached: func(context.Context) bool { return attached.Load() }}), nil
	}, nil)
	defer controller.Close()
	controller.Dispatch(ctx, Request{Action: Open})
	if err := json.NewEncoder(peer).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	awaitAskAIState(t, ctx, controller, Ready)
	lapse := func() {
		controller.mu.Lock()
		controller.lastActive = time.Now().Add(-testLease - time.Second)
		controller.mu.Unlock()
		controller.expire()
	}
	attached.Store(true)
	lapse()
	if stopped.Load() {
		t.Fatal("the lease lapsed under an attached terminal")
	}
	attached.Store(false)
	controller.expire()
	if stopped.Load() {
		t.Fatal("the lease lapsed at the detach instead of a lease later")
	}
	if got := controller.Dispatch(ctx, Request{Action: Status}); got.IdleUntil < time.Now().Add(testLease-time.Minute).UnixMilli() {
		t.Fatalf("after the detach the lease ends at %d, not a lease from now", got.IdleUntil)
	}
	lapse()
	if !stopped.Load() {
		t.Fatal("a detached session outlived its lease")
	}
}

// A stop the runtime could not finish is said, and Start again, which
// retires the surviving session, is the way on.
func TestAskAIStopThatFailsSaysSoAndLeavesResetToRetireIt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	starts := make(chan bool, 2)
	controller := testController(ctx, testLease, func(start context.Context) (*Session, error) {
		starts <- Resetting(start)
		runner, peer := net.Pipe()
		t.Cleanup(func() { peer.Close() })
		go json.NewEncoder(peer).Encode(packet{Kind: Ready})
		return NewSession(runner, Runtime{Stop: func() error { return errors.New("kill-server refused") }}), nil
	}, nil)
	defer controller.Close()
	controller.Dispatch(ctx, Request{Action: Open})
	<-starts
	awaitAskAIState(t, ctx, controller, Ready)
	got := controller.Dispatch(ctx, Request{Action: Stop})
	if got.State != Failed || !strings.Contains(got.Message, "did not stop cleanly") || strings.Contains(got.Message, "kill-server") {
		t.Fatalf("a stop that failed = %+v", got)
	}
	if got := controller.Dispatch(ctx, Request{Action: Reset}); got.State != Starting {
		t.Fatalf("reset after a failed stop = %+v", got)
	}
	if retire := <-starts; !retire {
		t.Fatal("reset after a failed stop did not retire the surviving session")
	}
}

// A start the stop cancelled finishes late without touching the start that
// replaced it: Open does not begin a third while the second runs.
func TestAskAIStoppedStartLeavesTheNextStartRunning(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var starts atomic.Int32
	first, second := make(chan struct{}), make(chan struct{})
	controller := testController(ctx, testLease, func(start context.Context) (*Session, error) {
		if starts.Add(1) == 1 {
			<-first
		} else {
			<-second
		}
		return nil, errors.New("fixture start")
	}, nil)
	defer controller.Close()
	defer close(second)
	begun := func(n int32) {
		t.Helper()
		for deadline := time.Now().Add(time.Second); starts.Load() < n; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("start %d never began", n)
			}
		}
	}
	controller.Dispatch(ctx, Request{Action: Open})
	begun(1)
	controller.Dispatch(ctx, Request{Action: Stop})
	controller.Dispatch(ctx, Request{Action: Open})
	begun(2)
	close(first)
	time.Sleep(50 * time.Millisecond)
	got := controller.Dispatch(ctx, Request{Action: Open})
	time.Sleep(50 * time.Millisecond)
	if got.State != Starting || starts.Load() != 2 {
		t.Fatalf("open while the second start runs = %+v, starts %d", got, starts.Load())
	}
}

// A panel request renews the lease, and a start in progress is never ended
// by a lapse that predates it.
func TestAskAIPanelRequestsAndStartsRenewTheLease(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	controller := testController(ctx, testLease, func(start context.Context) (*Session, error) {
		<-release
		return nil, errors.New("fixture start")
	}, nil)
	defer controller.Close()
	controller.mu.Lock()
	controller.lastActive = time.Now().Add(-2 * testLease)
	controller.mu.Unlock()
	controller.Dispatch(ctx, Request{Action: Open})
	controller.expire()
	if got := controller.Dispatch(ctx, Request{Action: Status}); got.State != Starting {
		t.Fatalf("a lapse ended a start in progress: %+v", got)
	}
	for _, action := range []string{Compact, Reset} {
		controller.mu.Lock()
		controller.lastActive = time.Now().Add(-2 * testLease)
		controller.mu.Unlock()
		controller.Dispatch(ctx, Request{Action: action})
		controller.mu.Lock()
		renewed := time.Since(controller.lastActive) < time.Minute
		controller.mu.Unlock()
		if !renewed {
			t.Errorf("a %s request did not renew the lease", action)
		}
	}
}

// The lease follows the person: a start that becomes ready does not renew it.
func TestAskAILeaseIsNotRenewedByAStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	runner, peer := net.Pipe()
	defer peer.Close()
	_ = peer.SetDeadline(time.Now().Add(2 * time.Second))
	release := make(chan struct{})
	controller := testController(ctx, testLease, func(context.Context) (*Session, error) {
		<-release
		return NewSession(runner, Runtime{}), nil
	}, testJobs(t))
	defer controller.Close()
	stale := time.Now().Add(-testLease / 2)
	backdate := func() {
		controller.mu.Lock()
		controller.lastActive = stale
		controller.mu.Unlock()
	}
	unrenewed := func(what string) {
		t.Helper()
		controller.mu.Lock()
		at := controller.lastActive
		controller.mu.Unlock()
		if !at.Equal(stale) {
			t.Fatalf("%s renewed the lease to %v", what, at)
		}
	}
	controller.Dispatch(ctx, Request{Action: Open})
	backdate()
	close(release)
	if err := json.NewEncoder(peer).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	for controller.Dispatch(ctx, Request{Action: Status}).State != Ready {
		if ctx.Err() != nil {
			t.Fatal("the session never became ready")
		}
		time.Sleep(time.Millisecond)
	}
	unrenewed("a start becoming ready")
}
