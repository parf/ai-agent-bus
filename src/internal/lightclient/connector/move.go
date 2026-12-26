package connector

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

// A rename ends the connection as a planned stop does. If calls are still open a moment
// later, the connector comes back under the new name beside the old connection, which
// stays for their answers alone. Each call belongs to the connection it was sent on:
// only that one answers it, is told that it is cancelled, or fails it by its end.

// besideAfter is for an ordinary rename to end by itself.
const besideAfter = 250 * time.Millisecond

// side is one connection at work: a reader and a writer beside the event loop.
type side struct {
	*peer
	all    context.Context // the session's
	ctx    context.Context
	cancel context.CancelFunc
	frames chan link.Piece
	resume chan struct{}
	writes chan writeFrame
	done   chan struct{} // the writer has ended
	queue  []writeFrame
	calls  map[string]bool // an old connection's: those still open there
	more   chan writeFrame // for an old connection
}

func (p *peer) open(ctx context.Context) *side {
	o := &side{peer: p, all: ctx, frames: make(chan link.Piece), resume: make(chan struct{}), writes: make(chan writeFrame), done: make(chan struct{}),
		// One waiting request and Quiet, plus at most one delivery and
		// all 64 backend request slots awaiting confirmation.
		queue: make([]writeFrame, 0, 2+1+64)}
	o.ctx, o.cancel = context.WithCancel(ctx)
	// Interrupt a read in the middle of a message when stdin closes.
	context.AfterFunc(o.ctx, func() {
		_ = p.SetReadDeadline(time.Now())
		_ = p.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
	})
	go p.write(o.ctx, o.writes, o.done)
	go p.read(o.ctx, o.frames, o.resume)
	return o
}

// close hangs up. Closing it again does nothing.
func (o *side) close() {
	// The session ends, and not only this connection. o.ctx says so a moment too late.
	detach := o.all.Err() != nil
	o.cancel()
	_ = o.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
	<-o.done
	if detach {
		o.detach()
	}
	o.Close()
}

func (o *side) enqueue(write writeFrame) error {
	if len(o.queue) == cap(o.queue) {
		return link.ErrProtocol
	}
	o.queue = append(o.queue, write)
	return nil
}

func (o *side) sent() {
	copy(o.queue, o.queue[1:])
	o.queue[len(o.queue)-1] = nil
	o.queue = o.queue[:len(o.queue)-1]
}

func (o *side) message(line []byte) error {
	return o.enqueue(func() error { return o.wire.Message(line) })
}

func (o *side) confirm(seq uint64) error {
	return o.enqueue(func() error { return o.wire.Confirm(seq) })
}

// later writes to an old connection. One that takes nothing any more is of no use.
func (o *side) later(write writeFrame) {
	select {
	case o.more <- write:
	default:
		o.cancel()
	}
}

// olds are the connections of the session's earlier names. Each has at least one call
// open, or ends by itself, so there are never more than a few.
type olds struct {
	all    []*side
	frames chan oldFrame
}

type oldFrame struct {
	*side
	link.Piece
	ok bool
}

// add keeps o for the calls that are open and not another old connection's.
func (all *olds) add(ctx context.Context, o *side, open map[string]bool) {
	o.calls = all.rest(open)
	all.all = append(all.all, o)
	o.more = make(chan writeFrame, cap(o.queue)+maxPending)
	for _, write := range o.queue {
		o.more <- write
	}
	go func() {
		for {
			select {
			case write := <-o.more:
				select {
				case o.writes <- write:
				case <-o.done:
					return
				}
			case <-o.done:
				return
			}
		}
	}()
	go func() {
		for f := range o.frames {
			select {
			case all.frames <- oldFrame{o, f, true}:
			case <-o.ctx.Done():
			}
		}
		select {
		case all.frames <- oldFrame{side: o}:
		case <-ctx.Done():
		}
	}()
}

// of is the old connection that has this call open, or nil.
func (all *olds) of(id string) *side {
	for _, o := range all.all {
		if _, ok := o.calls[id]; ok {
			return o
		}
	}
	return nil
}

// rest are the open calls that no old connection has.
func (all *olds) rest(open map[string]bool) map[string]bool {
	rest := maps.Clone(open)
	maps.DeleteFunc(rest, func(id string, _ bool) bool { return all.of(id) != nil })
	return rest
}

// open says whether an old connection still has a call open.
func (all *olds) open() bool {
	return slices.ContainsFunc(all.all, func(o *side) bool { return len(o.calls) > 0 })
}

func (all *olds) close() {
	for _, o := range all.all {
		o.close()
	}
	all.all = nil
}

// old handles what an old connection sends. Whatever is wrong there ends that
// connection and its calls. An error is the runtime's.
func (s *session) old(ctx context.Context, all *olds, f oldFrame) error {
	o, err := f.side, error(nil)
	switch {
	case !f.ok:
		err = link.ErrProtocol
	case f.Type == link.TypeAnswer:
		var a link.Answer
		if a, err = link.Decode[link.Answer](f.Piece); err != nil {
			break
		}
		id := requestID(a.ID)
		if _, mine := o.calls[id]; !mine {
			err = discard(o.wire)
			break
		}
		err = s.answer(o.wire, a, func(seq uint64) error {
			o.later(func() error { return o.wire.Confirm(seq) })
			return nil
		})
		if err == nil {
			delete(o.calls, id)
		}
	case f.Type == link.TypeMessage:
		err = s.write(append(f.Data, '\n'))
	case f.Type == link.TypeState: // the backend has given it to the new connection
		_, err = o.wire.Change(f.Piece)
	default: // Bye, or nothing that may come here
		err = link.ErrProtocol
	}
	if err == nil {
		select {
		case o.resume <- struct{}{}:
		case <-o.ctx.Done():
		}
		return nil
	}
	if err == errOutput {
		return err
	}
	for i := range all.all {
		if all.all[i] == o {
			all.all = append(all.all[:i:i], all.all[i+1:]...)
			break
		}
	}
	o.close()
	calls := o.calls
	o.calls = nil // its reader still says that it has ended
	return s.fail(calls)
}

// fail answers those of calls that are still open.
func (s *session) fail(calls map[string]bool) error {
	for id := range calls {
		tool, open := s.pending[id]
		delete(s.pending, id)
		if !open || s.cancelled(id) {
			continue
		}
		if err := s.reject(id, tool, unknown); err != nil {
			return err
		}
	}
	return nil
}

// renamed says whether the session's file has another name than the one attached.
func (s *session) renamed() bool {
	a, err := readSession(s.file, s.runtimeID)
	return err == nil && a.Name != s.name
}

// nextMove is the way from one connection to the next.
type nextMove struct {
	after   <-chan time.Time
	done    chan result
	stop    context.CancelFunc
	entries []link.Change
	delay   time.Duration
	over    bool      // the old connection has ended meanwhile,
	code    link.Code // like this
}

// begin attaches again after a delay, beside the event loop.
func (m *nextMove) begin(ctx context.Context, s *session, delay time.Duration) {
	ctx, m.stop = context.WithCancel(ctx)
	m.entries, m.done, m.delay = s.block.Entries(), make(chan result, 1), delay
	go func(done chan<- result, entries []link.Change) {
		select {
		case <-time.After(delay):
			done <- s.attach(ctx, entries)
		case <-ctx.Done():
			done <- result{}
		}
	}(m.done, m.entries)
}

// state is what the new connection was given.
func (m *nextMove) state() (b link.Block) {
	_ = b.Apply(m.entries...) // it was a block before
	return b
}

func (m *nextMove) giveUp() {
	if m.done != nil {
		m.stop()
		go func(done <-chan result) {
			if r := <-done; r.peer != nil {
				r.peer.Close()
			}
		}(m.done)
	}
}
