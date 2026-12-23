package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

const forkWait = 10 * time.Second

// ErrHeld is what Client.Take reports when the bus says that another process
// reads this inbox, such as a session on the older face.
var ErrHeld = errors.New("another session reads this inbox")

// mayBeFork says whether a session whose name is held may be a fork: a session
// the runtime started from this one, with the same session file. Other ids are
// not enough alone, since /clear changes the runtime's too.
func mayBeFork(a link.Attach) bool {
	return a.SessionID != "" && a.RuntimeID != "" && a.SessionID != a.RuntimeID && a.ControlAddr != ""
}

// NameHeld is for a session whose name turns out to be read by somebody else
// after it attached, once the bus has kept saying so for HeldGrace. A fork is given its own name and detached to take it, and
// NameHeld says true. Otherwise the session stays without its inbox, which
// InboxHeld reports until NameFree. The launcher is asked once in an
// attachment.
func (s *Session) NameHeld() bool {
	s.forkOnce.Do(func() {
		if err := s.fork(s.ctx); err != nil {
			s.forked = true
			s.cancel(err)
		}
	})
	if !s.forked && !s.elsewhere.Swap(true) {
		s.logf("another session reads this inbox; this one receives nothing until it is free")
		s.tell(s.id.name + " is already read by another session; this one receives nothing under that name until it is free")
	}
	return s.forked
}

// NameFree ends what NameHeld began: the inbox is this session's again.
func (s *Session) NameFree() {
	if s.elsewhere.Swap(false) {
		s.logf("the inbox is readable again")
	}
}

// InboxHeld says whether somebody else reads this session's inbox, so that a
// tool can say why nothing arrives.
func (s *Session) InboxHeld() bool { return s.elsewhere.Load() }

// fork asks the launcher for a name for a session whose own is held. It
// returns the refusal that sends the session to it, or nil when the session is
// no fork or the launcher would not.
func (s *Session) fork(ctx context.Context) error {
	if !mayBeFork(s.attach) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, forkWait)
	defer cancel()
	if err := askLauncher(ctx, s.attach); err != nil {
		s.logf("fork: the launcher gave no name: %v", err)
		return nil
	}
	return refuse(link.CodeForked, "this session is a fork, and its launcher has made it a name of its own")
}

func askLauncher(ctx context.Context, a link.Attach) error {
	u, err := url.Parse(a.ControlAddr)
	if err != nil || u.Scheme != "http" {
		return errors.New("its control address is not an http one")
	}
	if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() {
		return errors.New("its control address is not on this machine")
	}
	body, err := json.Marshal(map[string]string{"id": a.RuntimeID})
	if err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, u.JoinPath("fork").String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+a.Control.Reveal())
	t := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	resp, err := (&http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", resp.Status, said)
	}
	return nil
}
