package connector

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

type peer struct {
	net.Conn
	wire *link.Conn
}

type result struct {
	name      string // the one presented; empty when none could be read
	noAddress bool
	searched  string
	peer      *peer
	code      link.Code
	err       error
}

func (r result) reason() string {
	if r.noAddress {
		return "no agent-bus address found in " + r.searched + "; retrying discovery"
	}
	if r.code == link.CodeInUse {
		return held(r.name)
	}
	return unavailable
}

func (s *session) connect(ctx context.Context, delay time.Duration) (result, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch := make(chan result)
	entries := s.block.Entries()
	go func() {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
		r := s.attach(ctx, entries)
		select {
		case ch <- r:
		case <-ctx.Done():
			if r.peer != nil {
				r.peer.Close()
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return result{}, nil
		case r := <-ch:
			return r, nil
		case q := <-s.requests:
			// Claude sends discovery and initialization in sequence. Let the
			// unsent handshake wait for startup, never a tool invocation.
			if !s.greeted && s.startup == nil && q.handshake() {
				s.startup = &q
				continue
			}
			// If a tool and the refusal arrive together, report the specific
			// refusal. Never wait on a dial or forward a tool from an outage.
			select {
			case r := <-ch:
				s.downReason = r.reason()
				err := s.down(q)
				if err != nil && r.peer != nil {
					r.peer.Close()
				}
				return r, err
			case <-time.After(time.Millisecond):
			case <-ctx.Done():
				return result{}, nil
			}
			if err := s.down(q); err != nil {
				return result{}, err
			}
		}
	}
}

func (s *session) down(q request) error {
	if q.Method == "notifications/initialized" && s.greeted {
		s.initialized = q.line
		return s.notice(s.downReason)
	}
	return s.refuseInput(q, s.downReason)
}

func (s *session) attach(ctx context.Context, state []link.Change) (r result) {
	name := ""
	defer func() { r.name = name }()
	if a, err := readSession(s.file, s.runtimeID); errors.Is(err, errLost) {
		name = a.Name
		return result{code: link.CodeReplaced}
	}
	fault := result{code: link.CodeFault}
	conn, err := s.dial()
	if err != nil {
		return fault
	}
	if ctx.Err() != nil {
		conn.Close()
		return fault
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer func() {
		if stop != nil {
			stop()
			conn.Close()
		}
	}()
	_ = conn.SetDeadline(time.Now().Add(12 * time.Second))
	// Dial may have waited on the start lock. Use the file as it stands
	// now, not the snapshot from before the wait.
	a, err := readSession(s.file, s.runtimeID)
	name = a.Name
	if errors.Is(err, errLost) {
		return result{code: link.CodeReplaced}
	}
	if err != nil {
		return result{err: err}
	}
	if a.Addr == "" {
		if s.discover != nil {
			a.Addr, err = s.discover()
		}
		if err != nil || a.Addr == "" {
			return result{code: link.CodeBus, noAddress: true, searched: s.searched}
		}
	}
	a.Attachment = s.attachment
	if s.forked || s.keepOut {
		a.TakeOver = false
	}
	c := link.New(conn, link.Connector)
	if c.Attach(a) != nil {
		return fault
	}
	p, err := c.Next()
	if err != nil {
		return fault
	}
	if p.Type == link.TypeRefused {
		return result{code: refusal(p)}
	}
	if p.Type != link.TypeAttached {
		return fault
	}
	ok, err := link.Decode[link.Attached](p)
	if err != nil || ok.Level != link.Level {
		return result{code: link.CodeLevel}
	}
	for _, change := range state {
		if c.State(change) != nil {
			return fault
		}
	}
	if c.Signal(link.TypeRestored) != nil {
		return fault
	}
	_ = conn.SetDeadline(time.Time{})
	if !stop() {
		return fault
	}
	stop = nil
	return result{peer: &peer{conn, c}}
}

func refusal(p link.Piece) link.Code {
	r, err := link.Decode[link.Refused](p)
	if err != nil {
		return link.CodeFault
	}
	return r.Code
}
