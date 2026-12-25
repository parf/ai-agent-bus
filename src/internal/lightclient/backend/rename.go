package backend

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// moveWait is for other calls still open when a session is to attach again.
const moveWait = 5 * time.Second

// PauseInbox has the session take no new message, and returns once the read of
// its inbox has ended and the message in hand, if any, is confirmed. On an
// error one may still come. Either way the inbox is not read again under these
// attachments: call Reattach next, always.
func (s *Session) PauseInbox(ctx context.Context) error {
	ended := errors.New("the session ended meanwhile")
	all := s.b.part(s)
	if len(all) == 0 || !all[0].hadTurn() { // who read it has gone, perhaps with a message in hand
		return ended
	}
	r := all[0]
	r.enough()
	select {
	case <-r.unread:
	case <-r.ended: // before it began to read
		return ended
	case <-ctx.Done():
		return fmt.Errorf("the inbox of %s is still in use: %w", s.id.name, ctx.Err())
	}
	if s.ctx.Err() != nil || r.ctx.Err() != nil || s.b.waiting(r.holder()) != nil {
		return ended
	}
	return nil
}

// Reattach ends the attachments of this session as a planned stop does, so that each
// connector comes back at once and presents itself as its session file then says. It
// does not wait, so a request may call it: that request's answer still goes out
// first, if it is given within a few seconds. What is open after that is cut off, in
// the session's other connectors too.
func (s *Session) Reattach() {
	all := s.b.part(s)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), s.b.opts.moveWait)
		defer cancel()
		var stopped sync.WaitGroup
		for _, o := range all {
			stopped.Go(func() { o.stop(ctx) })
		}
		stopped.Wait()
	}()
}
