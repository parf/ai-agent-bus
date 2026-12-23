package backend

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// moveWait is for other calls still open when a session is to attach again.
const moveWait = 5 * time.Second

// PauseInbox has the session take no new message, and returns once the read of
// its inbox has ended and the message in hand, if any, is confirmed. On an
// error one may still come. Either way the inbox is not read again under this
// attachment: call Reattach next, always.
func (s *Session) PauseInbox(ctx context.Context) error {
	s.enough()
	select {
	case <-s.unread:
	case <-ctx.Done():
		return fmt.Errorf("the inbox of %s is still in use: %w", s.id.name, ctx.Err())
	}
	if s.ctx.Err() != nil || s.b.waiting(s.holder()) != nil {
		return errors.New("the session ended meanwhile")
	}
	return nil
}

// Reattach ends this attachment as a planned stop does, so that the connector
// comes back at once and presents itself as its session file then says. It does
// not wait, so a request may call it: that request's answer still goes out
// first, if it is given within a few seconds. What is open after that is cut off.
func (s *Session) Reattach() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), s.b.opts.moveWait)
		defer cancel()
		s.stop(ctx)
	}()
}
