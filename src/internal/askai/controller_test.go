package askai

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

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
	controller := NewController(ctx, DefaultIdle, func(lifetime context.Context) (*Session, error) {
		conn, other := net.Pipe()
		peers <- peer{other, lifetime}
		return NewSession(conn, Runtime{
			Stop:     func() { stopped.Add(1) },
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

// A start refused because an earlier session survives is recovered by Reset,
// whose start alone may retire that session; Open never does.
func TestAskAIResetAfterAFailedStartRetiresWhereOpenDoesNot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	starts := make(chan bool, 4)
	controller := NewController(ctx, DefaultIdle, func(start context.Context) (*Session, error) {
		starts <- Resetting(start)
		return nil, &Prerequisite{Hint: "an Ask AI session is already running; Reset ends it"}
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
		if got := awaitAskAIState(t, ctx, controller, Failed); !strings.Contains(got.Message, "Reset ends it") {
			t.Fatalf("%d %s failed with %+v", i, c.action, got)
		}
	}
}

func TestAskAIIdleExpiryWaitsForTheActiveQuestion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	runner, peer := net.Pipe()
	defer peer.Close()
	_ = peer.SetDeadline(time.Now().Add(time.Second))
	var stopped atomic.Bool
	controller := NewController(ctx, DefaultIdle, func(context.Context) (*Session, error) {
		return NewSession(runner, Runtime{Stop: func() { stopped.Store(true) }}), nil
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

	expire := func() {
		controller.mu.Lock()
		controller.lastActive = time.Now().Add(-DefaultIdle - time.Second)
		controller.mu.Unlock()
		controller.expire()
	}
	expire()
	if stopped.Load() {
		t.Fatal("idle expiry stopped an active Ask AI question")
	}
	if err := write.Encode(packet{Kind: Answer, ID: msg.ID, Text: "fixture result"}); err != nil {
		t.Fatal(err)
	}
	if got := controller.Dispatch(ctx, Request{Action: Watch, JobID: testJobID, After: 1}).Job; got == nil || got.State != Answer || got.Message != "fixture result" {
		t.Fatalf("the active turn did not finish: %+v", got)
	}
	expire()
	if got := controller.Dispatch(ctx, Request{Action: Status}); !stopped.Load() || !strings.Contains(got.Message, "stopped after being idle") {
		t.Fatalf("idle expiry did not stop the session: %+v", got)
	}
}

func TestAskAISessionStopsAfterTheIdleLimitDespiteStatusPolls(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	runner, peer := net.Pipe()
	defer peer.Close()
	_ = peer.SetWriteDeadline(time.Now().Add(time.Second))
	stopped := make(chan struct{})
	controller := NewController(ctx, 120*time.Millisecond, func(context.Context) (*Session, error) {
		return NewSession(runner, Runtime{Stop: func() { close(stopped) }}), nil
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
