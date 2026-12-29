package askai

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// Session carries readiness, questions and answers over its private
// connection to the channel shim. With Runtime.Accept, the bridge outlives a
// connection: a restarted channel reconnects, one live connection at a time,
// and the session ends when the bridge does.
type Session struct {
	conn          net.Conn
	gone          chan struct{} // closes when conn's reader ends
	live          bool
	accepting     bool
	closed        bool
	refused       bool // the runtime said unavailable: the session ends
	wasReady      bool // a channel has been ready once: the first-ready deadline is met
	outage        int  // the open outage's number; 0 once a channel is ready again
	outages       int
	end           sync.Once
	stopOnce      sync.Once // the runtime is stopped once, by Close or a never-ready end
	stopErr       error
	done          chan struct{}
	turn          *turn
	ready         atomic.Bool
	refusal       atomic.Pointer[Prerequisite]
	compactResult chan string
	compactID     string
	runtime       Runtime
	mu            sync.Mutex
	writeMu       sync.Mutex
}

type turn struct {
	id       string
	answer   chan Result
	finished bool
	stopping bool // the person asked to stop it
}

// Packet is one message on the private runner–launcher bridge.
type Packet struct {
	Kind  string `json:"kind"`
	ID    string `json:"id,omitempty"` // a turn's request id; on ready, the runtime's own session id, unused for now
	Text  string `json:"text,omitempty"`
	Login string `json:"login,omitempty"`
}

// LaunchedRefusal is what a start says over the bridge when the session's bus
// name is held by a launcher that has not let go of it. It is the one refusal
// an unnamed channel may carry to the panel (Session.read).
const LaunchedRefusal = "session bus identity is already launched"

type packet = Packet

type Runtime struct {
	// Name is empty for the original Claude channel. Native adapters answer
	// over the same bridge.
	Name string
	// Stop ends the runtime; an error means it may still be running.
	Stop     func() error
	Attached func(context.Context) bool
	Compact  func(context.Context) error
	// Interrupt stops the original Claude channel's turn. It cannot say that the
	// turn ended; a native adapter is asked over the bridge and does say so.
	Interrupt func(context.Context) error
	// Accept returns the bridge's next connection, already checked as the
	// person's own, and fails once the bridge is closed. Nil: one connection.
	Accept func() (net.Conn, error)
	// Reconnect bounds how long a dropped connection may stay unreplaced
	// before the session fails; zero leaves it to the bridge's own end.
	Reconnect time.Duration
	// ReadyWithin bounds how long a connected channel may take to say ready
	// the first time (J181): past it the session fails with NotReady and its
	// runtime is stopped. Zero leaves it unbounded.
	ReadyWithin time.Duration
	NotReady    *Prerequisite
	// AcceptPost returns the next connection on the session's own post socket,
	// already checked as the person's, and fails once the socket is closed.
	// Nil: the session cannot post in the panel.
	AcceptPost func() (net.Conn, error)
}

// FirstReadyWithin is how long a started session's channel has to say ready
// the first time. A cold Claude start can take well over 30 seconds, and a
// session failed while it was still coming up is worse than a slow one.
const FirstReadyWithin = 90 * time.Second

func NewSession(conn net.Conn, runtime Runtime) *Session {
	s := &Session{done: make(chan struct{}), runtime: runtime, accepting: runtime.Accept != nil}
	s.mu.Lock()
	s.install(conn)
	s.mu.Unlock()
	if s.accepting {
		go s.acceptMore()
	}
	if runtime.ReadyWithin > 0 {
		time.AfterFunc(runtime.ReadyWithin, s.notReady)
	}
	return s
}

// notReady fails a session whose channel connected but never said ready, and
// stops the runtime the runner started for it; a ready that comes later is
// not taken (J181).
func (s *Session) notReady() {
	s.mu.Lock()
	if s.wasReady || s.closed || s.state() == Failed {
		s.mu.Unlock()
		return
	}
	reason := s.runtime.NotReady
	if reason == nil {
		reason = &Prerequisite{Hint: "The Ask AI session did not get ready."}
	}
	s.refusal.Store(reason)
	s.finish()
	conn := s.conn
	s.mu.Unlock()
	log.Printf("Ask AI: the session's channel connected but was not ready within %s; stopping it", s.runtime.ReadyWithin)
	_ = conn.Close()
}

// install runs under mu.
func (s *Session) install(conn net.Conn) {
	s.conn, s.gone, s.live = conn, make(chan struct{}), true
	go s.read(conn, s.gone)
}

// redialGrace is how long a new connection waits for a live one to end: a
// restarted channel may dial before its old connection's end is read.
var redialGrace = time.Second

// acceptMore takes a reconnect while no connection is live and refuses a
// second one while one is.
func (s *Session) acceptMore() {
	for {
		conn, err := s.runtime.Accept()
		s.mu.Lock()
		if err != nil {
			s.accepting = false
			if !s.live {
				s.finish()
			}
			s.mu.Unlock()
			return
		}
		if s.live && !s.closed && s.state() != Failed {
			gone := s.gone
			s.mu.Unlock()
			select {
			case <-gone:
			case <-time.After(redialGrace):
			}
			s.mu.Lock()
		}
		if s.live || s.closed || s.state() == Failed {
			s.mu.Unlock()
			_ = conn.Close()
			log.Printf("Ask AI bridge refused a second connection while one is live")
			continue
		}
		s.install(conn)
		s.mu.Unlock()
	}
}

// finish ends the session, under mu. A session that ends before it was ever
// ready, by its deadline, a dropped channel not back in time or a refusal,
// also stops the runtime the runner started for it, once (J181); a session
// that was ready keeps its runtime for Start again, and Close stops its own.
func (s *Session) finish() {
	s.end.Do(func() {
		close(s.done)
		if !s.wasReady && !s.closed {
			go func() {
				if err := s.stop(); err != nil {
					log.Printf("Ask AI: stopping a session that never got ready: %v", err)
				}
			}()
		}
	})
}

// Done closes when the session has ended: its bridge closed or it failed.
func (s *Session) Done() <-chan struct{} { return s.done }

// current is the live connection and the channel that closes when it ends.
func (s *Session) current() (net.Conn, chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn, s.gone
}

func (s *Session) runtimeName() string {
	if s.runtime.Name == "" {
		return "Claude Code"
	}
	return s.runtime.Name
}

// Close ends the session and returns the runtime's stop error, if any.
func (s *Session) Close() error {
	s.mu.Lock()
	s.closed = true
	conn := s.conn
	s.mu.Unlock()
	_ = conn.Close()
	return s.stop()
}

// stop stops the runtime once, whoever asks first; a later caller gets the
// same result.
func (s *Session) stop() error {
	s.stopOnce.Do(func() {
		if s.runtime.Stop != nil {
			s.stopErr = s.runtime.Stop()
		}
	})
	return s.stopErr
}

func (s *Session) busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turn != nil
}

func (s *Session) attached(ctx context.Context) bool {
	return s.runtime.Attached != nil && s.runtime.Attached(ctx)
}

func (s *Session) read(conn net.Conn, gone chan struct{}) {
	defer func() {
		_ = conn.Close()
		s.mu.Lock()
		s.live = false
		s.ready.Store(false)
		close(gone)
		if !s.accepting || s.refused {
			s.finish()
		} else if s.runtime.Reconnect > 0 && s.outage == 0 {
			// One outage runs from the drop until a channel is ready again: a
			// channel that is not back and ready by the deadline fails the
			// session, so Open starts a new one. A replacement that drops before
			// ready does not restart it. The check and the failure hold the
			// lock adoption and ready take.
			s.outages++
			s.outage = s.outages
			outage := s.outage
			time.AfterFunc(s.runtime.Reconnect, func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				if s.outage == outage {
					s.finish()
				}
			})
		}
		s.mu.Unlock()
	}()
	input := bufio.NewScanner(conn)
	input.Buffer(nil, 128<<10)
	for input.Scan() {
		var msg packet
		if json.Unmarshal(input.Bytes(), &msg) != nil {
			return
		}
		switch msg.Kind {
		case Ready:
			s.mu.Lock()
			if s.state() != Failed {
				s.ready.Store(true)
				s.wasReady = true
				s.outage = 0
			}
			s.mu.Unlock()
		case Answer, Failed:
			if msg.Kind != Answer && s.runtime.Name == "" {
				return
			}
			s.mu.Lock()
			if current := s.turn; current != nil && msg.ID == current.id && msg.Text != "" {
				result := Result{State: msg.Kind, Message: limitMessage(msg.Text)}
				if msg.Kind == Failed && current.stopping {
					result = Result{State: Interrupted, Message: stoppedByYou}
				}
				current.end(result)
			}
			s.mu.Unlock()
		case "unavailable":
			// Before ready the launcher's own refusal may pass. For Claude's
			// unnamed channel only this one safe line may: nothing else on the
			// bridge speaks for it.
			if !s.ready.Load() && msg.Text != "" && len(msg.Text) <= 512 &&
				(s.runtime.Name != "" || msg.Text == LaunchedRefusal) {
				refusal := &Prerequisite{Hint: msg.Text}
				if msg.Login == "Sign-in required" {
					refusal.Login = msg.Login
				}
				s.refusal.Store(refusal)
			}
			s.mu.Lock()
			s.refused = true
			s.mu.Unlock()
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
		default:
			// An unknown packet ends the read. That includes the retired
			// "propose": Ask AI builds no proposals (RD222). And the retired
			// "progress": a turn sends its whole answer only (RD220). It ends
			// the session too: a launcher that speaks a retired form is not
			// taken back on a reconnect.
			s.mu.Lock()
			s.refused = true
			s.mu.Unlock()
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

func (s *Session) writeTo(conn net.Conn, deadline time.Time, p packet) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = conn.SetWriteDeadline(deadline)
	return json.NewEncoder(conn).Encode(p)
}

// end gives the turn its one result, under the session's mu.
func (t *turn) end(result Result) {
	if t.finished {
		return
	}
	t.finished = true
	t.answer <- result
}

// writeWait bounds one write to the bridge; the turn itself has no limit.
const writeWait = 10 * time.Second

// stopTurn asks the runtime to stop the turn in flight; one that has ended is
// left alone. A native runtime confirms the stop with the turn's own failed,
// and until then the turn stays in flight. Claude confirms nothing: its turn
// ends here, and a late answer to it carries an id nobody waits for.
func (s *Session) stopTurn(ctx context.Context) error {
	s.mu.Lock()
	current := s.turn
	ended := current == nil || current.finished
	s.mu.Unlock()
	if ended {
		return nil
	}
	if s.runtime.Name == "" {
		if s.runtime.Interrupt == nil {
			return errors.New("this runtime cannot stop a question")
		}
		if err := s.runtime.Interrupt(ctx); err != nil {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		current.end(Result{State: Interrupted, Message: askedClaude})
		return nil
	}
	s.mu.Lock()
	current.stopping = true
	s.mu.Unlock()
	conn, _ := s.current()
	return s.writeTo(conn, time.Now().Add(stopWriteWait), packet{Kind: Stop, ID: current.id})
}

// forgetStop drops a stop the runtime did not confirm.
func (s *Session) forgetStop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn != nil {
		s.turn.stopping = false
	}
}

// stopWriteWait is shorter: a stop holds the controller lock while it writes.
const stopWriteWait = 2 * time.Second

// deliver waits for the reply from the same channel and prompt, however long
// the turn works. A write to the bridge alone does not establish delivery.
func (s *Session) deliver(ctx context.Context, req Request) Result {
	if s.state() != Ready {
		return Failure("The question was not delivered. The Ask AI session is not ready.")
	}
	s.mu.Lock()
	if s.turn != nil {
		s.mu.Unlock()
		return Failure("The question was not delivered. The Ask AI session is answering another question.")
	}
	current := &turn{id: rand.Text(), answer: make(chan Result, 1)}
	s.turn = current
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.turn = nil
		s.mu.Unlock()
	}()
	if ctx.Err() != nil {
		return Failure("The question could not be delivered to the Ask AI session.")
	}
	conn, gone := s.current()
	if s.writeTo(conn, time.Now().Add(writeWait), packet{Kind: "prompt", ID: current.id, Text: req.channelText()}) != nil {
		_ = conn.Close()
		return Failure("The question could not be delivered to the Ask AI session.")
	}
	select {
	case answer := <-current.answer:
		return answer
	case <-gone:
		select {
		case answer := <-current.answer:
			return answer
		default:
			return Failure("The connection to the Ask AI session was lost before the answer came.")
		}
	case <-ctx.Done():
		return Failure("The runner stopped waiting for this question.")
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
	conn, gone := s.current()
	if s.writeTo(conn, deadline, packet{Kind: Compact, ID: id}) != nil {
		return errors.New("The Ask AI session did not receive the compact request.")
	}
	select {
	case reply := <-result:
		if reply != "" {
			return errors.New(reply)
		}
		return nil
	case <-gone:
	case <-ctx.Done():
	}
	return errors.New("The Ask AI session did not confirm the compact request.")
}
