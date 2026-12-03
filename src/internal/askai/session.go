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

// Session carries readiness, questions, answers and proposals over its private
// connection to the channel shim. It owns the connection for its lifetime.
type Session struct {
	conn     net.Conn
	done     chan struct{}
	turn     *turn
	ready    atomic.Bool
	runtime  Runtime
	mu       sync.Mutex
	proposal *Proposal
	writeMu  sync.Mutex
}

type turn struct {
	id     string
	answer chan string
}

type packet struct {
	Kind     string          `json:"kind"`
	ID       string          `json:"id,omitempty"`
	Text     string          `json:"text,omitempty"`
	Proposal json.RawMessage `json:"proposal,omitempty"`
}

type Runtime struct {
	Stop     func()
	Attached func(context.Context) bool
	Compact  func(context.Context) error
	Preview  func(string) func(context.Context, func(string))
}

func NewSession(conn net.Conn, runtime Runtime) *Session {
	s := &Session{conn: conn, done: make(chan struct{}), runtime: runtime}
	go s.read()
	return s
}

func (s *Session) Close() {
	_ = s.conn.Close()
	if s.runtime.Stop != nil {
		s.runtime.Stop()
	}
}

func (s *Session) busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turn != nil
}

func (s *Session) attached(ctx context.Context) bool {
	return s.runtime.Attached != nil && s.runtime.Attached(ctx)
}

func (s *Session) read() {
	defer close(s.done)
	defer s.conn.Close()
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
		case "propose":
			if msg.ID == "" || len(msg.ID) > 64 || s.state() != Ready {
				return
			}
			d, err := decodeDraft(msg.Proposal)
			result := packet{Kind: "proposal-result", ID: msg.ID}
			if err != nil {
				result.Text = err.Error()
			} else {
				s.mu.Lock()
				s.proposal = &Proposal{ID: rand.Text(), draft: d, expires: time.Now().Add(proposalLifetime)}
				s.mu.Unlock()
			}
			if s.write(time.Now().Add(5*time.Second), result) != nil {
				return
			}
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

func (s *Session) write(deadline time.Time, p packet) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.conn.SetWriteDeadline(deadline)
	return json.NewEncoder(s.conn).Encode(p)
}

// deliver waits for the reply from the same channel and prompt. A write to
// the bridge alone does not establish delivery.
func (s *Session) deliver(ctx context.Context, req Request, preview func(string)) Result {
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
	if ctx.Err() != nil {
		return Failure("The question could not be delivered to the Claude session.")
	}
	var followPreview func(context.Context, func(string))
	if s.runtime.Preview != nil {
		followPreview = s.runtime.Preview(current.id)
	}
	if s.write(deadline, packet{Kind: "prompt", ID: current.id, Text: req.channelText()}) != nil {
		_ = s.conn.Close()
		return Failure("The question could not be delivered to the Claude session.")
	}
	if followPreview != nil {
		follow, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			followPreview(follow, preview)
		}()
		defer func() {
			stop()
			<-done
		}()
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
