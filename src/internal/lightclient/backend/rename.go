package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

// moveWait is for other calls still open when a session is to attach again, if its
// connector does not come back beside them.
const moveWait = 5 * time.Second

// OpenWait is for them if it does. Every call ends by a limit of its own before that:
// the longest is a big file's, of about nine minutes.
const OpenWait = 10 * time.Minute

// PauseInbox has the session take no new message, and returns once the read of
// its inbox has ended and the message in hand, if any, is confirmed. On an
// error one may still come. Either way the inbox is not read again under these
// attachments: call Reattach next, always.
func (s *Session) PauseInbox(ctx context.Context) error {
	s = s.latest()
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
// first. Other calls still open have moveWait to end, in the session's other connectors
// too. A connector that is back under another name before that keeps this attachment
// for them, for at most OpenWait.
func (s *Session) Reattach() {
	s = s.latest()
	for _, o := range s.b.part(s) {
		go o.stopFor(o.b.opts.moveWait)
	}
}

func (s *Session) stopFor(wait time.Duration) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cut := time.AfterFunc(wait, cancel)
	defer cut.Stop()
	stopped := make(chan struct{})
	go func() { defer close(stopped); s.stop(ctx) }()
	select {
	case <-s.moved:
		cut.Reset(s.b.opts.openWait)
	case <-stopped:
	}
	<-stopped
}

// Leaving is closed when the session begins to leave its name, before that is given to
// anybody else. What would be the old name's for good, such as a lock, is not waited for
// any longer.
func (s *Session) Leaving() <-chan struct{} { return s.leaving }

// Renamed says whether the session has another name by now than this attachment.
func (s *Session) Renamed() bool { return s.next.Load() != nil }

// latest is the attachment that has taken s's place in a rename, or s.
func (s *Session) latest() *Session {
	for next := s.next.Load(); next != nil; next = s.next.Load() {
		s = next
	}
	return s
}

// succeed has s take the place of the attachment that its connector had under another
// name, if that one has calls open. It gives that name up at once, so whoever takes it
// next does not disturb those calls. What they still learn or take is s's.
func (s *Session) succeed() error {
	old := s.b.movedFrom(s)
	if old == nil {
		return nil
	}
	if err := s.inherit(old); err != nil {
		return err
	}
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	s.client.Follow(old.client)
	if !old.left {
		s.b.moved[old] = true
		s.b.leaves(old)
	}
	close(old.moved)
	return nil
}

// movedFrom is the attachment whose place s takes: the one that is leaving its name, or
// the last one, already gone, after one that still has calls open.
func (b *Backend) movedFrom(s *Session) *Session {
	b.mu.Lock()
	defer b.mu.Unlock()
	was := func(o *Session) bool {
		return o.parting && o.id != s.id && o.id.bus == s.id.bus && o.attach.Attachment == s.attach.Attachment
	}
	for _, o := range b.sessions {
		if was(o) {
			return o
		}
	}
	for _, beside := range b.beside {
		if i := slices.IndexFunc(beside, was); i >= 0 {
			return beside[i]
		}
	}
	for o := range b.moved {
		if last := o.latest(); last.left && last.id.bus == s.id.bus && last.attach.Attachment == s.attach.Attachment {
			return last
		}
	}
	return nil
}

// inherit gives s the state that old has by now. The connector restored it as it was a
// moment ago, and takes no more of it from old.
func (s *Session) inherit(old *Session) error {
	old.stateMu.Lock()
	defer old.stateMu.Unlock()
	for _, c := range s.Entries() { // first, so that both fit
		if _, has := old.state.Get(c.Key); has || strings.HasPrefix(c.Key, "link/") {
			continue
		}
		if err := s.save(link.Change{Key: c.Key, Delete: true}); err != nil {
			return err
		}
	}
	for _, c := range old.state.Entries() {
		if v, ok := s.own(c.Key); ok && bytes.Equal(v, c.Value) || strings.HasPrefix(c.Key, "link/") {
			continue
		}
		if err := s.save(c); err != nil {
			return err
		}
	}
	old.next.Store(s)
	return nil
}
