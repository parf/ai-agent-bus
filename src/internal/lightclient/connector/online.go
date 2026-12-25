package connector

import (
	"context"
	"slices"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

// Only wait for the first piece in the background. Next reuses its buffer,
// so the reader must wait while the loop handles the rest of that frame.
func (p *peer) read(ctx context.Context, frames chan<- link.Piece, resume <-chan struct{}) {
	defer close(frames)
	for {
		first, err := p.wire.Next()
		if err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case frames <- first:
		}
		select {
		case <-ctx.Done():
			return
		case <-resume:
		}
	}
}

func (p *peer) detach() {
	_ = p.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
	_ = p.wire.Signal(link.TypeDetach)
}

// Keep space below the backend's 64 slots. A slow request write must not
// prevent reading the answers that let the backend read another request.
const maxPending = 32

// Continue reading cancellations and replies even with every slot full.
// Bound both the number and the bytes of calls waiting to be sent.
const (
	maxWaiting      = 96
	maxWaitingBytes = 2 << 20
)

type backlog struct {
	calls []request
	bytes int
}

func (b *backlog) find(id string) int {
	if id == "" {
		return -1
	}
	return slices.IndexFunc(b.calls, func(q request) bool { return q.id() == id })
}

func (b *backlog) remove(index int) request {
	q := b.calls[index]
	b.calls = slices.Delete(b.calls, index, index+1)
	b.bytes -= len(q.line)
	return q
}

func (b *backlog) refuse(s *session, why string) error {
	for len(b.calls) > 0 {
		q := b.remove(0)
		if err := s.reject(q.id(), q.tool(), why); err != nil {
			return err
		}
	}
	return nil
}

type writeFrame func() error

func (p *peer) write(ctx context.Context, writes <-chan writeFrame, done chan<- struct{}) {
	defer close(done)
	for {
		select {
		case <-ctx.Done():
			return
		case write := <-writes:
			if write() != nil {
				p.Close() // also interrupt Next, even in the middle of an answer
				return
			}
		}
	}
}

func (s *session) online(ctx context.Context, p *peer) (code link.Code, errOut error) {
	defer p.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Interrupt a read in the middle of a message when stdin closes.
	stop := context.AfterFunc(ctx, func() {
		_ = p.SetReadDeadline(time.Now())
		_ = p.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
	})
	defer stop()
	writes := make(chan writeFrame)
	done := make(chan struct{})
	go p.write(ctx, writes, done)
	defer func() {
		detach := ctx.Err() != nil
		cancel()
		_ = p.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
		<-done
		if detach {
			p.detach()
		}
	}()
	frames := make(chan link.Piece)
	handed := make(chan delivery, 1)
	resume := make(chan struct{})
	go p.read(ctx, frames, resume)
	c := p.wire
	quiet, replaying := false, s.greeted
	// One waiting request and Quiet, plus at most one delivery and
	// all 64 backend request slots awaiting confirmation.
	queue := make([]writeFrame, 0, 2+1+64)
	enqueue := func(write writeFrame) error {
		if len(queue) == cap(queue) {
			return link.ErrProtocol
		}
		queue = append(queue, write)
		return nil
	}
	message := func(line []byte) error {
		return enqueue(func() error { return c.Message(line) })
	}
	confirm := func(seq uint64) error {
		return enqueue(func() error { return c.Confirm(seq) })
	}
	if replaying {
		_ = message(s.initialize)
	} else if q := s.startup; q != nil {
		s.track(*q)
		_ = message(q.line)
	}
	var waiting backlog
	defer func() {
		if errOut == nil {
			reason := s.downReason
			if ctx.Err() != nil {
				reason = taken(s.name)
			}
			errOut = waiting.refuse(s, reason)
		}
	}()
	for {
		if len(waiting.calls) > 0 && len(s.pending) < maxPending && len(queue) == 0 {
			q := waiting.remove(0)
			s.track(q)
			_ = message(q.line)
		}
		var err error
		var send chan writeFrame
		var next writeFrame
		var input <-chan request
		if len(queue) > 0 {
			send, next = writes, queue[0]
		} else {
			input = s.requests
		}
		select {
		case <-ctx.Done():
			return "", nil
		case send <- next:
			copy(queue, queue[1:])
			queue[len(queue)-1] = nil
			queue = queue[:len(queue)-1]
		case q := <-input:
			switch {
			case q.cancelID != "":
				if i := waiting.find(q.cancelID); i >= 0 {
					waiting.remove(i)
				}
				s.track(q)
				err = message(q.line)
			case quiet || replaying:
				err = s.down(q)
			case q.code != 0:
				err = s.inputError(q)
			case s.duplicate(q) || waiting.find(q.id()) >= 0:
				err = s.rpcError(q.id(), -32600, "duplicate request id")
			case len(s.pending) >= maxPending && q.id() != "":
				if len(waiting.calls) >= maxWaiting || waiting.bytes+len(q.line) > maxWaitingBytes {
					err = s.reject(q.id(), q.tool(), "connector at capacity; request not sent, try again later")
				} else {
					waiting.calls = append(waiting.calls, q)
					waiting.bytes += len(q.line)
				}
			default:
				s.track(q)
				err = message(q.line)
			}
		case d := <-handed:
			err = s.delivered(d, confirm)
		case frame, ok := <-frames:
			if !ok {
				return link.CodeFault, nil
			}
			switch frame.Type {
			case link.TypeState:
				var change link.Change
				change, err = c.Change(frame)
				if err == nil {
					err = s.block.Apply(change)
				}
			case link.TypeDeliver:
				err = s.deliver(ctx, c, frame, handed, confirm)
			case link.TypeMessage:
				err = s.write(append(frame.Data, '\n'))
			case link.TypeAnswer:
				answer, e := link.Decode[link.Answer](frame)
				if e != nil {
					return link.CodeFault, nil
				}
				if replaying {
					err = s.finishReplay(c, answer, quiet, message)
					replaying = false
				} else {
					err = s.answer(c, answer, confirm)
				}
			case link.TypeStopping:
				quiet = true
				if err := waiting.refuse(s, unavailable); err != nil {
					return "", err
				}
				err = enqueue(func() error { return c.Signal(link.TypeQuiet) })
			case link.TypeBye:
				if !quiet {
					return link.CodeFault, nil
				}
				return link.CodeStopping, nil
			case link.TypeRefused:
				return refusal(frame), nil
			default:
				return link.CodeFault, nil
			}
			if err == nil {
				select {
				case resume <- struct{}{}:
				case <-ctx.Done():
					return "", nil
				}
			}
		}
		if err == errOutput {
			return "", err
		}
		if err != nil {
			return link.CodeFault, nil
		}
	}
}

// State updates can precede the answer to the private initialize call.
// Only that answer is hidden from the runtime.
func (s *session) finishReplay(c *link.Conn, a link.Answer, quiet bool, message func([]byte) error) error {
	if requestID(a.ID) != s.initID {
		return link.ErrProtocol
	}
	if err := discard(c); err != nil {
		return err
	}
	if !quiet && s.initialized != nil {
		return message(s.initialized)
	}
	return nil
}
