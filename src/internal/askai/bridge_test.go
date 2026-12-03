package askai

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"
)

// A bridge that hands the session the connections a test dials, and fails
// once closed, as the runner's listener does.
type testBridge struct {
	conns  chan net.Conn
	closed chan struct{}
}

func newTestBridge() *testBridge {
	return &testBridge{conns: make(chan net.Conn), closed: make(chan struct{})}
}

func (b *testBridge) accept() (net.Conn, error) {
	select {
	case c := <-b.conns:
		return c, nil
	case <-b.closed:
		return nil, errors.New("bridge closed")
	}
}

// dial gives the session a new connection and returns the channel's end.
func (b *testBridge) dial(t *testing.T) net.Conn {
	t.Helper()
	runner, channel := net.Pipe()
	select {
	case b.conns <- runner:
	case <-time.After(time.Second):
		t.Fatal("the bridge took no connection")
	}
	_ = channel.SetDeadline(time.Now().Add(2 * time.Second))
	return channel
}

func waitState(t *testing.T, s *Session, want string) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); s.state() != want; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("session state = %s, want %s", s.state(), want)
		}
	}
}

func answerOne(t *testing.T, s *Session, channel net.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result := make(chan Result, 1)
	go func() { result <- s.deliver(ctx, Request{Prompt: "q"}, nil) }()
	var req packet
	if err := json.NewDecoder(channel).Decode(&req); err != nil || req.Kind != "prompt" {
		t.Fatalf("the channel got no prompt: %+v, %v", req, err)
	}
	if err := json.NewEncoder(channel).Encode(packet{Kind: Answer, ID: req.ID, Text: "a"}); err != nil {
		t.Fatal(err)
	}
	if got := <-result; got.State != Answer || got.Message != "a" {
		t.Fatalf("answer = %+v", got)
	}
}

func TestAskAIBridgeAcceptsAReconnectAfterTheChannelRestarts(t *testing.T) {
	bridge := newTestBridge()
	first, channel := net.Pipe()
	s := NewSession(first, Runtime{Name: "Codex", Accept: bridge.accept, Stop: func() error { close(bridge.closed); return nil }})
	defer s.Close()
	_ = channel.SetDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewEncoder(channel).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, Ready)
	// The channel process restarts: its connection ends, the session waits for the next.
	channel.Close()
	waitState(t, s, Starting)
	again := bridge.dial(t)
	if err := json.NewEncoder(again).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, Ready)
	answerOne(t, s, again)
}

func TestAskAIBridgeRefusesASecondConnectionWhileOneIsLive(t *testing.T) {
	bridge := newTestBridge()
	first, channel := net.Pipe()
	s := NewSession(first, Runtime{Name: "Codex", Accept: bridge.accept, Stop: func() error { close(bridge.closed); return nil }})
	defer s.Close()
	_ = channel.SetDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewEncoder(channel).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, Ready)
	second := bridge.dial(t)
	// The session closes a refused connection; one it kept would only time out.
	var timeout net.Error
	if _, err := bufio.NewReader(second).ReadByte(); err == nil || errors.As(err, &timeout) && timeout.Timeout() {
		t.Fatalf("a second connection was served while the first is live: %v", err)
	}
	// The first connection still carries the session.
	waitState(t, s, Ready)
	answerOne(t, s, channel)
}

func TestAskAIBridgeSessionEndsWhenTheBridgeCloses(t *testing.T) {
	bridge := newTestBridge()
	first, channel := net.Pipe()
	s := NewSession(first, Runtime{Name: "Codex", Accept: bridge.accept, Stop: func() error { close(bridge.closed); return nil }})
	_ = channel.SetDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewEncoder(channel).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, Ready)
	s.Close()
	waitState(t, s, Failed)
}

func TestAskAIBridgeSessionFailsWithTheRuntimesRefusal(t *testing.T) {
	bridge := newTestBridge()
	first, channel := net.Pipe()
	s := NewSession(first, Runtime{Name: "Codex", Accept: bridge.accept, Stop: func() error { close(bridge.closed); return nil }})
	defer s.Close()
	_ = channel.SetDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewEncoder(channel).Encode(packet{Kind: "unavailable", Text: "Sign in to Codex.", Login: "Sign-in required"}); err != nil {
		t.Fatal(err)
	}
	channel.Close()
	waitState(t, s, Failed)
	if r := s.refusal.Load(); r == nil || r.Login != "Sign-in required" || r.Hint != "Sign in to Codex." {
		t.Fatalf("refusal = %+v", r)
	}
}

func TestAskAIBridgeSessionFailsWhenNoChannelReturns(t *testing.T) {
	bridge := newTestBridge()
	first, channel := net.Pipe()
	s := NewSession(first, Runtime{Name: "Codex", Accept: bridge.accept, Stop: func() error { close(bridge.closed); return nil }, Reconnect: 50 * time.Millisecond})
	defer s.Close()
	_ = channel.SetDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewEncoder(channel).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, Ready)
	channel.Close()
	waitState(t, s, Failed)
}

// A connection whose end reaches the session's reader late, as when the
// runner is slow to read a restarted channel's close.
type lateEOF struct {
	net.Conn
	delay time.Duration
}

func (c lateEOF) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err != nil {
		time.Sleep(c.delay)
	}
	return n, err
}

func TestAskAIBridgeAcceptsAnImmediateRedialBeforeTheOldEndIsRead(t *testing.T) {
	bridge := newTestBridge()
	first, channel := net.Pipe()
	s := NewSession(lateEOF{first, 300 * time.Millisecond}, Runtime{Name: "Codex", Accept: bridge.accept, Stop: func() error { close(bridge.closed); return nil }})
	defer s.Close()
	_ = channel.SetDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewEncoder(channel).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, Ready)
	channel.Close()
	again := bridge.dial(t)
	if err := json.NewEncoder(again).Encode(packet{Kind: Ready}); err != nil {
		t.Fatalf("the immediate redial was refused: %v", err)
	}
	waitState(t, s, Ready)
	answerOne(t, s, again)
}

func TestAskAIBridgeSessionFailsWhenTheReplacementNeverSaysReady(t *testing.T) {
	bridge := newTestBridge()
	first, channel := net.Pipe()
	s := NewSession(first, Runtime{Name: "Codex", Accept: bridge.accept, Stop: func() error { close(bridge.closed); return nil }, Reconnect: 100 * time.Millisecond})
	defer s.Close()
	_ = channel.SetDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewEncoder(channel).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, Ready)
	channel.Close()
	silent := bridge.dial(t)
	defer silent.Close()
	waitState(t, s, Failed)
}

func TestAskAIBridgeOutageDeadlineSurvivesFailedHandshakes(t *testing.T) {
	bridge := newTestBridge()
	first, channel := net.Pipe()
	s := NewSession(first, Runtime{Name: "Codex", Accept: bridge.accept, Stop: func() error { close(bridge.closed); return nil }, Reconnect: 200 * time.Millisecond})
	defer s.Close()
	_ = channel.SetDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewEncoder(channel).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, Ready)
	channel.Close()
	start := time.Now()
	// Replacements keep connecting and dropping before ready.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			runner, c := net.Pipe()
			select {
			case bridge.conns <- runner:
			case <-stop:
				return
			case <-time.After(time.Second):
				return
			}
			time.Sleep(40 * time.Millisecond)
			c.Close()
		}
	}()
	for s.state() != Failed {
		if time.Since(start) > 500*time.Millisecond {
			t.Fatalf("after %v of failed handshakes the session is %s, want failed within the 200ms outage", time.Since(start), s.state())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestAskAIBridgeOutageEndsWhenTheChannelIsReadyAgain(t *testing.T) {
	bridge := newTestBridge()
	first, channel := net.Pipe()
	s := NewSession(first, Runtime{Name: "Codex", Accept: bridge.accept, Stop: func() error { close(bridge.closed); return nil }, Reconnect: 100 * time.Millisecond})
	defer s.Close()
	_ = channel.SetDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewEncoder(channel).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, Ready)
	channel.Close()
	again := bridge.dial(t)
	if err := json.NewEncoder(again).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, Ready)
	// Past the outage's deadline, the ready channel still carries the session.
	time.Sleep(250 * time.Millisecond)
	if got := s.state(); got != Ready {
		t.Fatalf("a channel that was ready again was failed by the old outage: %s", got)
	}
	answerOne(t, s, again)
}
