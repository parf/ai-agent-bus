package connector

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/parf/ai-agent-bus/internal/loopback"
)

const (
	handFirst = 250 * time.Millisecond // between two tries to hand over one message
	handMost  = 5 * time.Second
)

// hand gives a message to the launcher and waits until that is done with it, for
// hours if need be. It says false when ctx ended first: the launcher keeps what it
// has once got, and knows a message that is brought again.
func (s *session) hand(ctx context.Context, message []byte) bool {
	said := ""
	for pause := handFirst; ; pause = min(2*pause, handMost) {
		status, err := s.post(ctx, "/deliver", message)
		switch status {
		case http.StatusNoContent:
			return true
		case http.StatusBadRequest, http.StatusNotFound, http.StatusRequestEntityTooLarge:
			// It would never take this one, and all later ones would wait behind it.
			if s.diagnostics != nil {
				fmt.Fprintf(s.diagnostics, "agent-bus: the launcher refuses a message (status %d); it is dropped\n", status)
			}
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		// Never the error itself: it could name the address.
		if why := fmt.Sprintf("the launcher does not take a message (status %d); trying again", status); why != said {
			said = why // once: the launcher may be of another version for as long as it runs
			if err != nil {
				why = "the launcher cannot be reached with a message; trying again"
			}
			if s.diagnostics != nil {
				fmt.Fprintln(s.diagnostics, "agent-bus: "+why)
			}
		}
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return false
		}
	}
}

// post sends one request to the launcher. It goes to this machine alone, by no proxy and through no
// redirect: it carries a credential. The file is read each time, as it says
// where the launcher is now.
func (s *session) post(ctx context.Context, path string, message []byte) (status int, err error) {
	a, err := readSession(s.file, "")
	if err != nil {
		return 0, err
	}
	u, err := url.Parse(a.ControlAddr)
	if err != nil || u.Scheme != "http" {
		return 0, errors.New("the launcher's control address is not an http one")
	}
	if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() {
		return 0, errors.New("the launcher's control address is not on this machine")
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, u.JoinPath(path).String(), bytes.NewReader(message))
	if err != nil {
		return 0, errors.New("the launcher's control address cannot be used")
	}
	r.Header.Set("Authorization", "Bearer "+a.Control.Reveal())
	r.Header.Set("Content-Type", "application/json")
	resp, err := loopback.Client().Do(r)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	return resp.StatusCode, nil
}
