package connector

import (
	"cmp"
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
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	on := p.open(ctx)
	defer func() { on.close() }()
	olds := &olds{frames: make(chan oldFrame)}
	defer olds.close()
	handed := make(chan delivery, 1)
	inHand := false // a delivery that the launcher has not taken yet
	quiet, replaying, since := false, s.greeted, time.Now()
	if replaying {
		_ = on.message(s.initialize)
	} else if q := s.startup; q != nil {
		s.track(*q)
		_ = on.message(q.line)
	}
	var move nextMove
	defer func() { move.giveUp() }()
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
		if len(waiting.calls) > 0 && len(s.pending) < maxPending && len(on.queue) == 0 {
			q := waiting.remove(0)
			s.track(q)
			_ = on.message(q.line)
		}
		var err error
		var send chan writeFrame
		var next writeFrame
		var input <-chan request
		if len(on.queue) > 0 {
			send, next = on.writes, on.queue[0]
		} else {
			input = s.requests
		}
		select {
		case <-ctx.Done():
			return "", nil
		case send <- next:
			on.sent()
		case <-move.after:
			move.after = nil
			if len(s.pending) > 0 && !inHand && s.renamed() {
				move.begin(ctx, s, 0)
			}
		case r := <-move.done:
			move.done = nil
			move.stop()
			if r.peer == nil {
				if move.over {
					if !olds.open() || !r.code.Retry() {
						return move.code, nil
					}
					s.downReason = r.reason()
					if err := s.notice(s.downReason); err != nil {
						return "", err
					}
					move.begin(ctx, s, min(5*time.Second, max(firstRetry, move.delay*2)))
				}
				continue // the old connection ends as after any planned stop
			}
			s.name = cmp.Or(r.name, s.name)
			s.block = move.state()
			if !move.over {
				olds.add(ctx, on, s.pending)
			}
			move, quiet, replaying = nextMove{}, false, true
			inHand, handed = false, make(chan delivery, 1)
			if s.downReason = unavailable; time.Since(since) >= 30*time.Second { // as after an attach outside
				s.notified = false
			}
			since = time.Now()
			on = r.peer.open(ctx)
			_ = on.message(s.initialize)
		case f := <-olds.frames:
			err = s.old(ctx, olds, f)
		case q := <-input:
			switch {
			case q.cancelID != "":
				if i := waiting.find(q.cancelID); i >= 0 {
					waiting.remove(i)
				}
				s.track(q)
				if o := olds.of(q.cancelID); o != nil {
					delete(o.calls, q.cancelID)
					o.later(func() error { return o.wire.Message(q.line) })
				} else if !move.over {
					err = on.message(q.line)
				}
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
				err = on.message(q.line)
			}
		case d := <-handed:
			inHand = false
			err = s.delivered(d, on.confirm)
		case frame, ok := <-on.frames:
			if end, ended := ending(frame, ok, quiet); ended && (move.done != nil || olds.open() && end.Retry()) {
				// The next connection is on its way, or has to come from here:
				// outside, the calls of the earlier ones would end too.
				move.over, move.code = true, end
				on.close()
				on.frames, on.queue = nil, nil
				quiet, inHand, handed = true, false, make(chan delivery, 1)
				if err = s.fail(olds.rest(s.pending)); err == nil {
					err = waiting.refuse(s, unavailable)
				}
				if err == nil && move.done == nil {
					move.after = nil
					delay := time.Duration(0)
					if end != link.CodeStopping { // as it is said outside
						delay, err = firstRetry, s.notice(unavailable)
					}
					move.begin(ctx, s, delay)
				}
				break
			}
			if !ok {
				return link.CodeFault, nil
			}
			c := on.wire
			switch frame.Type {
			case link.TypeState:
				var change link.Change
				change, err = c.Change(frame)
				if err == nil {
					err = s.block.Apply(change)
				}
			case link.TypeDeliver:
				inHand = s.handed
				err = s.deliver(on.ctx, c, frame, handed, on.confirm)
			case link.TypeMessage:
				err = s.write(append(frame.Data, '\n'))
			case link.TypeAnswer:
				answer, e := link.Decode[link.Answer](frame)
				if e != nil {
					return link.CodeFault, nil
				}
				if replaying {
					err = s.finishReplay(c, answer, quiet, on.message)
					replaying = false
				} else if olds.of(requestID(answer.ID)) != nil {
					err = discard(c)
				} else {
					err = s.answer(c, answer, on.confirm)
				}
			case link.TypeStopping:
				quiet = true
				if err := waiting.refuse(s, unavailable); err != nil {
					return "", err
				}
				err = on.enqueue(func() error { return c.Signal(link.TypeQuiet) })
				switch {
				case !s.greeted || s.startup != nil:
				case olds.open() && !inHand && s.renamed(): // by its end theirs would go too
					move.begin(ctx, s, 0)
				default:
					move.after = time.After(besideAfter)
				}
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
				case on.resume <- struct{}{}:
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

// ending says whether a frame, or none, is a connection's end, and what it means.
func ending(p link.Piece, ok, quiet bool) (link.Code, bool) {
	switch {
	case ok && p.Type == link.TypeBye && quiet:
		return link.CodeStopping, true
	case ok && p.Type == link.TypeRefused:
		return refusal(p), true
	}
	return link.CodeFault, !ok || p.Type == link.TypeBye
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
