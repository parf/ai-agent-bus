package backend

import (
	"context"
	"time"
)

// Who holds the inbox and who confirms: the one Session of an identity that reads
// its inbox (inbox, Take). The message the bus still wants confirmed is the
// identity's, here in b.owed, and not one connector's or one client's: whichever
// connector of the name reads next tells the bus with its read, and one that ends
// tells it on its way out (docs/04-messaging.md#confirmed-hand-over).

// confirmWait is for the bus to hear the last confirm of a session that ends.
const confirmWait = 2 * time.Second

// owe notes that the bus is to hear that id's message is done with. The caller
// holds b.mu.
func (b *Backend) owe(to identity, id string) {
	if id != "" {
		b.owed[to] = id
	}
}

// owing is what the next read of to's inbox confirms.
func (b *Backend) owing(to identity) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.owed[to]
}

// paid forgets id once the bus has heard it.
func (b *Backend) paid(to identity, id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if id != "" && b.owed[to] == id {
		delete(b.owed, to)
	}
}

// settle tells the bus what s's name still owes it, before s's client closes. One that
// only stood beside the reader leaves that to the reader.
func (s *Session) settle() {
	if !s.hadTurn() {
		return
	}
	id := s.b.owing(s.id)
	if id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), confirmWait)
	defer cancel()
	if err := s.client.Confirm(ctx, id); err != nil {
		s.logf("the bus did not hear that message %.100q is done with, and may hand it out again: %v", id, err)
		return
	}
	s.b.paid(s.id, id)
}
