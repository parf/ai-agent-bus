package backend

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sync"
	"time"
)

const afterWait = 5 * time.Second // for what a tool does after its answer

type followKey struct{}

// followUp is what one request wants done after its answer.
type followUp struct {
	mu   sync.Mutex
	do   func(context.Context)
	over bool // the answer is on its way or the request cancelled, so it is too late to ask

	// Both under the session's answersMu.
	seq       uint64 // its answer, when that waits to be confirmed
	cancelled bool
}

// AfterAnswer has do run, once, when the runtime has been written the whole
// answer to the request that ctx belongs to. If that is never confirmed,
// because the connection was cut, the session ended or the request was
// cancelled first, do never runs. Its own
// ctx ends after a few seconds and not with the session, which may be what do
// is there to end. Call it before the request is answered; a second call
// replaces the first. False means that do will not run: ctx is no
// request's, or that of a cancelled one.
func AfterAnswer(ctx context.Context, do func(context.Context)) bool {
	f, _ := ctx.Value(followKey{}).(*followUp)
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.over {
		f.do = do
	}
	return !f.over
}

func (f *followUp) take() func(context.Context) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.over = true
	return f.do
}

// answer sends the answer to f's request, and when something follows it, also
// waits for its confirmation and does that. The reader must not be the one
// that waits here.
func (s *Session) answer(id json.RawMessage, out []byte, f *followUp) error {
	after := f.take()
	written := make(chan bool, 1) // false: cancelled
	s.answersMu.Lock()
	if after == nil || f.cancelled {
		s.answersMu.Unlock()
		return s.conn.Answer(id, out)
	}
	f.seq = s.seqs.Add(1)
	s.answers[f.seq] = written
	s.answersMu.Unlock()
	if err := s.conn.AnswerConfirmed(id, f.seq, out); err != nil {
		s.answerConfirmed(f.seq) // forget it
		return err
	}
	run := false
	select {
	case run = <-written:
	case <-s.ctx.Done():
		select {
		case run = <-written: // and then the session ended
		default:
		}
	}
	if !run {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), afterWait)
	defer cancel()
	after(ctx)
	return nil
}

// answerConfirmed says whether seq was an answer waiting for that. One whose
// request was cancelled may be confirmed still, by a connector that had
// written it already; that changes nothing.
func (s *Session) answerConfirmed(seq uint64) bool {
	s.answersMu.Lock()
	defer s.answersMu.Unlock()
	if s.dropped[seq] {
		delete(s.dropped, seq)
		return true
	}
	written, ok := s.answers[seq]
	if ok {
		delete(s.answers, seq)
		written <- true
	}
	return ok
}

// asked keeps a request's follow-up in reach of its cancellation, until done.
func (s *Session) asked(id json.RawMessage, f *followUp) (done func()) {
	key := idKey(id)
	s.answersMu.Lock()
	defer s.answersMu.Unlock()
	s.asks[key] = f
	return func() {
		s.answersMu.Lock()
		defer s.answersMu.Unlock()
		if s.asks[key] == f {
			delete(s.asks, key)
		}
	}
}

// idKey is the same for each way to write one id.
func idKey(id json.RawMessage) string {
	var text string
	if json.Unmarshal(id, &text) == nil {
		return "text " + text
	}
	return string(id)
}

// cancelled drops what was to follow the answer to a request: the connector
// throws that answer away and never confirms it. An answer confirmed before
// was written, and what follows it runs.
func (s *Session) cancelled(id json.RawMessage) {
	s.answersMu.Lock()
	defer s.answersMu.Unlock()
	f := s.asks[idKey(id)]
	if f == nil {
		return
	}
	f.cancelled = true
	f.take()
	if written, ok := s.answers[f.seq]; ok {
		delete(s.answers, f.seq)
		s.dropped[f.seq] = true
		if len(s.dropped) > inFlight { // a confirm comes soon or never, so the oldest is forgotten
			delete(s.dropped, slices.Min(slices.Collect(maps.Keys(s.dropped))))
		}
		written <- false
	}
}
