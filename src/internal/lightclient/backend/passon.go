package backend

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/url"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

// goneFor is how long the launcher of a message in hand must be gone before that is
// given up. A connector that has only lost its connection is back sooner.
const goneFor = 3 * time.Second

// sameSession says whether b is a later connector of a's session, as after /mcp or a
// reset: a launcher has one control key from its start to its end, and only what it
// started can read it. A session without a launcher is never known again. Two others
// have the key too, a fork and a second runtime started inside the session. One that
// attaches under the session's own name, once its connector has died, is not told from
// it after /clear, and gets the message like the newer ones.
func sameSession(a, b link.Attach) bool {
	key, other := a.Control.Reveal(), b.Control.Reveal()
	return a.ControlAddr != "" && a.ControlAddr == b.ControlAddr && key != "" && subtle.ConstantTimeCompare([]byte(key), []byte(other)) == 1
}

// passOn gives s what an earlier connector of the same session had in hand when it
// ended: whether the runtime was shown it nobody knows. Claude is sent it once more
// and never a third time. A launcher that hands messages on knows one by its id, and
// may have it for hours, so there each connector is given it. The connector that had
// it needs none of this when it comes back: its state says whether it was written.
// The caller holds b.mu.
func (b *Backend) passOn(s *Session) {
	for to, h := range b.held {
		if to.identity != s.id || to == s.holder() || !sameSession(h.by, s.attach) {
			continue
		}
		if h.again && h.sent && !link.Handed(s.attach.Runtime) {
			b.lose(to, true)
			continue
		}
		delete(b.held, to)
		h.by = s.attach
		if !link.Handed(s.attach.Runtime) { // else its launcher is the same, and knows what it was sent
			h.again, h.sent = h.again || h.sent, false
		}
		b.held[s.holder()] = h
	}
}

// elsewhere finds the message id where this backend keeps it for another connector of
// s's name. The caller holds b.mu.
func (b *Backend) elsewhere(s *Session, id string) (holder, *held) {
	for to, h := range b.held {
		if to.identity == s.id && to != s.holder() && h.id == id && id != "" {
			return to, h
		}
	}
	return holder{}, nil
}

// isOver says whether the message id, which the bus has handed to s, was in hand in
// another session that has ended, as after a quit and a new start. While its launcher
// runs, it may still come back for it: then only its bus tools have died. One refused
// connection is enough here: a launcher keeps its address from its start to its end. One
// that opened it anew would need the patience of watch.
func (b *Backend) isOver(s *Session, id string) bool {
	var by link.Attach
	b.mu.Lock()
	_, h := b.elsewhere(s, id)
	if h != nil {
		by = h.by
	}
	b.mu.Unlock()
	return h != nil && (by.ControlAddr == "" || launcherGone(by))
}

// watch gives up a message whose connector has ended as soon as its launcher has
// ended too: then no other connector of that session comes.
func (b *Backend) watch(to holder, h *held, a link.Attach) {
	for since, waits := time.Now(), true; waits; {
		time.Sleep(goneFor / 6)
		if !launcherGone(a) {
			since = time.Now()
		}
		b.mu.Lock()
		waits = b.held[to] == h && !b.attached(to)
		if waits && time.Since(since) >= goneFor {
			b.lose(to, false)
			waits = false
		}
		b.mu.Unlock()
	}
	b.poke()
}

// launcherGone is certain: nobody listens there any more. Nothing is sent.
func launcherGone(a link.Attach) bool {
	u, err := url.Parse(a.ControlAddr)
	if err != nil {
		return false
	}
	if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", u.Host)
	if err == nil {
		c.Close()
	}
	return errors.Is(err, syscall.ECONNREFUSED)
}
