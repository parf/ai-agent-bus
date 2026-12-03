package askai

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Session carries readiness, questions, answers and proposals over its private
// connection to the channel shim. It owns the connection for its lifetime.
type Session struct {
	conn          net.Conn
	done          chan struct{}
	turn          *turn
	ready         atomic.Bool
	refusal       atomic.Pointer[Prerequisite]
	compactResult chan string
	compactID     string
	runtime       Runtime
	mu            sync.Mutex
	proposal      *Proposal
	writeMu       sync.Mutex
}

type turn struct {
	id       string
	answer   chan Result
	finished bool
	preview  func(string)
}

type packet struct {
	Kind     string          `json:"kind"`
	ID       string          `json:"id,omitempty"` // a turn's request id; on ready, the runtime's own session id, unused for now
	Text     string          `json:"text,omitempty"`
	Login    string          `json:"login,omitempty"`
	Proposal json.RawMessage `json:"proposal,omitempty"`
}

type Runtime struct {
	// Name is empty for the original Claude channel, which reads its own
	// transcript. Native adapters stream events over the same bridge.
	Name     string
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

func (s *Session) runtimeName() string {
	if s.runtime.Name == "" {
		return "Claude Code"
	}
	return s.runtime.Name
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
		case Answer, Progress, Failed:
			if msg.Kind != Answer && s.runtime.Name == "" {
				return
			}
			s.mu.Lock()
			if current := s.turn; current != nil && msg.ID == current.id && msg.Text != "" && !current.finished {
				if msg.Kind == Progress {
					if current.preview != nil {
						current.preview(limitPreview(msg.Text))
					}
				} else {
					current.finished = true
					select {
					case current.answer <- Result{State: msg.Kind, Message: limitPreview(msg.Text)}:
					default:
					}
				}
			}
			s.mu.Unlock()
		case "unavailable":
			if s.runtime.Name != "" && !s.ready.Load() && msg.Text != "" && len(msg.Text) <= 512 {
				refusal := &Prerequisite{Hint: msg.Text}
				if msg.Login == "Sign-in required" {
					refusal.Login = msg.Login
				}
				s.refusal.Store(refusal)
			}
			return
		case "compact-result":
			s.mu.Lock()
			if s.compactResult != nil && msg.ID == s.compactID {
				select {
				case s.compactResult <- msg.Text:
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
		return Failure("The question was not delivered. The Ask AI session is not ready.")
	}
	s.mu.Lock()
	if s.turn != nil {
		s.mu.Unlock()
		return Failure("The question was not delivered. The Ask AI session is answering another question.")
	}
	current := &turn{id: rand.Text(), answer: make(chan Result, 1), preview: preview}
	s.turn = current
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.turn = nil
		s.mu.Unlock()
	}()
	deadline, _ := ctx.Deadline()
	if ctx.Err() != nil {
		return Failure("The question could not be delivered to the Ask AI session.")
	}
	var followPreview func(context.Context, func(string))
	if s.runtime.Preview != nil {
		followPreview = s.runtime.Preview(current.id)
	}
	if s.write(deadline, packet{Kind: "prompt", ID: current.id, Text: req.channelText()}) != nil {
		_ = s.conn.Close()
		return Failure("The question could not be delivered to the Ask AI session.")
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
		return answer
	case <-s.done:
		select {
		case answer := <-current.answer:
			return answer
		default:
			return Failure("The Ask AI session disconnected before confirming delivery.")
		}
	case <-ctx.Done():
		return Failure("The Ask AI session did not confirm delivery in time.")
	}
}

func (s *Session) compact(ctx context.Context) error {
	if s.runtime.Name == "" {
		if s.runtime.Compact == nil {
			return errors.New("Compaction is unavailable.")
		}
		return s.runtime.Compact(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	id := rand.Text()
	result := make(chan string, 1)
	s.mu.Lock()
	s.compactID, s.compactResult = id, result
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.compactID, s.compactResult = "", nil
		s.mu.Unlock()
	}()
	deadline, _ := ctx.Deadline()
	if s.write(deadline, packet{Kind: Compact, ID: id}) != nil {
		return errors.New("The Ask AI session did not receive the compact request.")
	}
	select {
	case reply := <-result:
		if reply != "" {
			return errors.New(reply)
		}
		return nil
	case <-s.done:
	case <-ctx.Done():
	}
	return errors.New("The Ask AI session did not confirm the compact request.")
}
