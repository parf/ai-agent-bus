// Package opencode is what an ab-opencode start needs of OpenCode itself: its
// server, its conversations and its programs. The launcher does the rest.
package opencode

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
	"path/filepath"
	"time"
)

const (
	readyWait  = 70 * time.Second       // a first start on a slow machine takes its time
	readyTry   = 300 * time.Millisecond // for the first answer; twice as long each time after
	readyMost  = 5 * time.Second        // up to this
	readyEvery = 50 * time.Millisecond
	askWait    = 30 * time.Second
	stopWait   = 3 * time.Second
	idleMost   = 5 * time.Second // of an open connection; less than a server's own limit
	idleWait   = 10 * time.Second
	answerMost = 16 << 20
)

// Session is one of OpenCode's conversations.
type Session struct {
	ID    string
	Title string
}

// Client speaks to one OpenCode server, over HTTP on this machine alone.
type Client struct {
	url, password string
	check         func() error
	http          http.Client
}

// Refused is an answer that is no yes. Its text has no word of what was sent.
type Refused struct {
	Asked    string
	Status   int
	conflict string // what a 409 is about: a message's ID, or a session's
}

func (r *Refused) Error() string { return fmt.Sprintf("OpenCode answered %d to %s", r.Status, r.Asked) }

// New is a client for the server at url. The password goes to no other place: to
// no proxy and along no redirect. check says whether the server there is still
// ours. It is asked before every new connection, and not again for a request on one
// that is open: whoever has the port by then, that one still ends at our server.
func New(url, password string, check func() error) *Client {
	c := &Client{url: url, password: password, check: check}
	c.http = http.Client{
		Transport: &http.Transport{ // Proxy is nil: none, whatever the environment says
			IdleConnTimeout: idleMost,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				if err := c.check(); err != nil {
					return nil, err
				}
				return new(net.Dialer).DialContext(ctx, network, address)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return c
}

// Format keeps the password out of whatever prints a client.
func (c *Client) Format(f fmt.State, _ rune) { fmt.Fprintf(f, "opencode(%s)", c.url) }

// Ready waits until the server takes requests with this password. A server of
// OpenCode 1 has no /api/config and never becomes ready. One that has ended is not
// waited for.
func (c *Client) Ready(ctx context.Context) error {
	ctx, cancel := context.WithTimeoutCause(ctx, readyWait, errors.New("the OpenCode server did not become ready"))
	defer cancel()
	for try := readyTry; ; try = min(2*try, readyMost) {
		if err := c.check(); err != nil {
			return err
		}
		if c.ask(ctx, try, http.MethodGet, "/api/config", nil, nil) == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(readyEvery):
		}
	}
}

type session struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Parent   string `json:"parentID"`
	Location struct {
		Directory string `json:"directory"`
	} `json:"location"`
}

func (s session) check() (Session, error) {
	if s.ID == "" || s.ID[0] == '-' { // it goes on a command line
		return Session{}, errors.New("OpenCode named a session without a usable ID")
	}
	return Session{s.ID, s.Title}, nil
}

// Sessions are dir's, the newest first, without those of subagents: nobody types
// in them.
func (c *Client) Sessions(ctx context.Context, dir string) (list []Session, err error) {
	var all *[]session
	if err := c.ask(ctx, askWait, http.MethodGet, "/api/session?parentID=null&directory="+url.QueryEscape(dir), nil, &all); err != nil {
		return nil, err
	} else if all == nil {
		return nil, errors.New("OpenCode gave no list of sessions")
	}
	for _, s := range *all {
		if s.Parent != "" || s.Location.Directory != "" && filepath.Clean(s.Location.Directory) != filepath.Clean(dir) {
			continue
		}
		one, err := s.check()
		if err != nil {
			return nil, err
		}
		list = append(list, one)
	}
	return list, nil
}

// NewSession makes one in the server's own directory. OpenCode saves it before
// anything is typed.
func (c *Client) NewSession(ctx context.Context) (Session, error) {
	var s session
	if err := c.ask(ctx, askWait, http.MethodPost, "/api/session", struct{}{}, &s); err != nil {
		return Session{}, err
	}
	return s.check()
}

// Title is a session's now, or "".
func (c *Client) Title(ctx context.Context, id string) (string, error) {
	var s session
	err := c.ask(ctx, askWait, http.MethodGet, of(id), nil, &s)
	return s.Title, err
}

func (c *Client) SetTitle(ctx context.Context, id, title string) error {
	return c.ask(ctx, askWait, http.MethodPatch, of(id), map[string]string{"title": title}, nil)
}

// Prompt puts text into a session. OpenCode saves it and answers at once; the
// text waits there until the running turn has ended. It may be sent again: OpenCode
// adds nothing for an ID that the session has, and refuses one that another has.
func (c *Client) Prompt(ctx context.Context, id, text, messageID string) error {
	return c.ask(ctx, askWait, http.MethodPost, of(id)+"/prompt", map[string]any{
		"id": "msg_" + messageID, "text": text, "delivery": "queue",
		"metadata": map[string]string{"source": "agent-bus", "message_id": messageID},
	}, nil)
}

// Interrupt ends a session's running turn, and returns once the session is idle.
func (c *Client) Interrupt(ctx context.Context, id string) error {
	if err := c.ask(ctx, stopWait, http.MethodPost, of(id)+"/interrupt?resume=false", nil, nil); err != nil {
		return err
	}
	return c.ask(ctx, idleWait, http.MethodPost, "/api/experimental/session/"+url.PathEscape(id)+"/wait", nil, nil)
}

// Reconnect ends one of the server's tool servers, if it runs at all, and starts it.
func (c *Client) Reconnect(ctx context.Context, name string) error {
	path := "/api/experimental/mcp/" + url.PathEscape(name)
	_ = c.ask(ctx, stopWait, http.MethodPost, path+"/disconnect", nil, nil) // connect tells
	return c.ask(ctx, askWait, http.MethodPost, path+"/connect", nil, nil)
}

func of(id string) string { return "/api/session/" + url.PathEscape(id) }

// ask sends one request and reads the data of its answer into answer, unless
// that is nil.
func (c *Client) ask(ctx context.Context, wait time.Duration, method, path string, body, answer any) error {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var content io.Reader
	if body != nil {
		text, err := json.Marshal(body)
		if err != nil {
			return err
		}
		content = bytes.NewReader(text)
	}
	r, err := http.NewRequestWithContext(ctx, method, c.url+path, content)
	if err != nil {
		return err
	}
	r.SetBasicAuth("opencode", c.password)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(r)
	if err != nil {
		return fmt.Errorf("OpenCode: %w", err)
	}
	defer func() {
		io.Copy(io.Discard, io.LimitReader(resp.Body, answerMost)) // else the connection is not used again
		resp.Body.Close()
	}()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		no := &Refused{Asked: method + " " + r.URL.Path, Status: resp.StatusCode}
		if no.Status == http.StatusConflict {
			var said struct{ Resource string }
			if json.NewDecoder(io.LimitReader(resp.Body, answerMost)).Decode(&said) == nil {
				no.conflict = said.Resource
			}
		}
		return no
	}
	if answer == nil {
		return nil
	}
	text, err := io.ReadAll(io.LimitReader(resp.Body, answerMost+1))
	if err != nil {
		return fmt.Errorf("OpenCode: %w", err)
	} else if len(text) > answerMost {
		return errors.New("OpenCode's answer is too long")
	}
	if err := json.Unmarshal(text, &struct {
		Data any `json:"data"`
	}{answer}); err != nil {
		return fmt.Errorf("OpenCode's answer to %s %s makes no sense", method, r.URL.Path)
	}
	return nil
}
