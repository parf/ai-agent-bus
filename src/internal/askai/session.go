package askai

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Session carries only readiness, questions and answers over its private
// connection to the channel shim. It owns the connection for its lifetime.
type Session struct {
	conn  net.Conn
	done  chan struct{}
	turn  *turn
	ready atomic.Bool
	mu    sync.Mutex
}

type turn struct {
	id     string
	answer chan string
}

type packet struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
	Text string `json:"text,omitempty"`
}

func NewSession(conn net.Conn) *Session {
	s := &Session{conn: conn, done: make(chan struct{})}
	go s.read()
	return s
}

func (s *Session) Close() { _ = s.conn.Close() }

func (s *Session) read() {
	defer close(s.done)
	defer s.Close()
	input := bufio.NewScanner(s.conn)
	input.Buffer(nil, 128<<10)
	for input.Scan() {
		var msg packet
		if json.Unmarshal(input.Bytes(), &msg) != nil {
			return
		}
		switch msg.Kind {
		case Ready:
			s.ready.Store(true)
		case Answer:
			s.mu.Lock()
			if s.turn != nil && msg.ID == s.turn.id && msg.Text != "" {
				select {
				case s.turn.answer <- msg.Text:
				default:
				}
			}
			s.mu.Unlock()
		default:
			return
		}
	}
}

func (s *Session) state() string {
	select {
	case <-s.done:
		return Failed
	default:
		if s.ready.Load() {
			return Ready
		}
		return Starting
	}
}

// deliver waits for the reply from the same channel and prompt. A write to
// the bridge alone does not establish delivery.
func (s *Session) deliver(ctx context.Context, req Request) Result {
	if s.state() != Ready {
		return Failure("The question was not delivered. The Claude session is not ready.")
	}
	s.mu.Lock()
	if s.turn != nil {
		s.mu.Unlock()
		return Failure("The question was not delivered. The Claude session is answering another question.")
	}
	current := &turn{id: rand.Text(), answer: make(chan string, 1)}
	s.turn = current
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.turn = nil
		s.mu.Unlock()
	}()
	deadline, _ := ctx.Deadline()
	_ = s.conn.SetWriteDeadline(deadline)
	if ctx.Err() != nil {
		return Failure("The question could not be delivered to the Claude session.")
	}
	if json.NewEncoder(s.conn).Encode(packet{Kind: "prompt", ID: current.id, Text: req.channelText()}) != nil {
		s.Close()
		return Failure("The question could not be delivered to the Claude session.")
	}
	select {
	case answer := <-current.answer:
		return Result{State: Answer, Message: answer}
	case <-s.done:
		select {
		case answer := <-current.answer:
			return Result{State: Answer, Message: answer}
		default:
			return Failure("The Claude session disconnected before confirming delivery.")
		}
	case <-ctx.Done():
		return Failure("The Claude session did not confirm delivery in time.")
	}
}

// Controller keeps one session per user-account runner. The start callback
// must create a confined runtime. A nil controller keeps runtime start closed.
type Controller struct {
	mu      sync.Mutex
	session *Session
	closed  bool
	start   func(context.Context) (*Session, error)
}

func NewController(start func(context.Context) (*Session, error)) *Controller {
	return &Controller{start: start}
}

func (c *Controller) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.session != nil {
		c.session.Close()
	}
}

func (c *Controller) Dispatch(ctx context.Context, req Request) Result {
	if c == nil {
		return Off()
	}
	s, err := c.current(ctx, req.Action == Open)
	if err != nil {
		return Failure("The Claude session could not start.")
	}
	if s == nil {
		return Failure("The question was not delivered. Open Ask AI to start the Claude session.")
	}
	if req.Action == Open {
		return Result{State: s.state()}
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	return s.deliver(ctx, req)
}

func (c *Controller) current(ctx context.Context, open bool) (*Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || ctx.Err() != nil {
		return nil, context.Canceled
	}
	if open && (c.session == nil || c.session.state() == Failed) {
		session, err := c.start(ctx)
		if err != nil {
			return nil, err
		}
		c.session = session
	}
	return c.session, nil
}
