package askai

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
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

// A connected watch stream holds the lease; once it ends, a lapse ends the
// session and reports the question in flight as interrupted, never orphaned.
func TestAskAILeaseLapseEndsTheQuestionInFlightUnlessAWatchHoldsIt(t *testing.T) {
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
	write := json.NewEncoder(peer)
	if err := write.Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	awaitAskAIState(t, ctx, controller, Ready)
	admitted := controller.Dispatch(ctx, Request{Action: "prompt", JobID: testJobID, Prompt: "fixture turn"})
	if admitted.Job == nil || admitted.Job.State != Accepted {
		t.Fatalf("question was not durably admitted: %+v", admitted)
	}
	var msg packet
	if err := json.NewDecoder(peer).Decode(&msg); err != nil {
		t.Fatal(err)
	}
	lapse := func() {
		controller.mu.Lock()
		controller.lastActive = time.Now().Add(-testLease - time.Second)
		controller.mu.Unlock()
		controller.expire()
	}
	// The panel's watch stream is connected: the lease holds.
	watching, unwatch := context.WithCancel(ctx)
	watched := make(chan Result, 1)
	go func() { watched <- controller.Dispatch(watching, Request{Action: Watch, JobID: testJobID, After: 1}) }()
	for deadline := time.Now().Add(time.Second); ; time.Sleep(time.Millisecond) {
		controller.mu.Lock()
		held := controller.watchers
		controller.mu.Unlock()
		if held == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the watch never reached the controller")
		}
	}
	lapse()
	if stopped.Load() {
		t.Fatal("the lease lapsed while a watch stream held it")
	}
	unwatch()
	<-watched
	// The stream's end renews the lease; it lapses only a full lease later.
	controller.expire()
	if stopped.Load() {
		t.Fatal("the lease lapsed as the watch stream ended")
	}
	lapse()
	if !stopped.Load() {
		t.Fatal("a lapsed lease left the session running with a question in flight")
	}
	got := controller.Dispatch(ctx, Request{Action: Watch, JobID: testJobID, After: 1}).Job
	if got == nil || got.State != Interrupted || !strings.Contains(got.Message, "stopped after being idle") {
		t.Fatalf("the question in flight was not reported as ended: %+v", got)
	}
	if status := controller.Dispatch(ctx, Request{Action: Status}); !strings.Contains(status.Message, "stopped after being idle") {
		t.Fatalf("status after the lapse = %+v", status)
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

// The lease follows the person: neither a start that becomes ready nor a
// question's answer renews it.
func TestAskAILeaseIsNotRenewedByAStartOrAnAnswer(t *testing.T) {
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
	controller.Dispatch(ctx, Request{Action: "prompt", JobID: testJobID, Prompt: "fixture turn"})
	var msg packet
	if err := json.NewDecoder(peer).Decode(&msg); err != nil {
		t.Fatal(err)
	}
	backdate()
	if err := json.NewEncoder(peer).Encode(packet{Kind: Answer, ID: msg.ID, Text: "fixture result"}); err != nil {
		t.Fatal(err)
	}
	for {
		controller.mu.Lock()
		active := controller.active
		controller.mu.Unlock()
		if !active {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("the question never finished")
		}
		time.Sleep(time.Millisecond)
	}
	unrenewed("a question's answer")
}
