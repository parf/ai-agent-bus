// Package busclient is one identity's connection to a daemon: its address, its
// credential, its TLS pin and what it has learned of that daemon. A Client is
// all the state there is. The package reads no environment, no session file and
// no account, keeps nothing in common between two clients, prints nothing and
// ends no process. See src/MODULES.md.
package busclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/egress"
)

// Protocol is the wire protocol this client speaks.
const Protocol = 1

const probeWait = 30 * time.Second

// Options say whose client it is. Nothing left out is looked up anywhere else.
type Options struct {
	// Addr is the daemon: a socket path, or an http:// or https:// URL.
	Addr  string
	Token string
	// Pin is the certificate an https:// daemon must present,
	// sha256:<hex>. Empty means the route's roots.
	Pin string
	// Route is the way to an http:// or https:// daemon.
	Route egress.Route
	// Tokenless allows an empty Token: on an account's own socket the daemon
	// knows the caller by its account.
	Tokenless bool
	// HTTP and Base replace dialing Addr, for a caller that found its daemon
	// by itself.
	HTTP *http.Client
	Base string
}

// Client is safe for use by several goroutines.
type Client struct {
	http, poll *http.Client
	base       string
	addr       string
	token      string

	mu    sync.Mutex
	probe *probe
}

type probe struct {
	done chan struct{}
	err  error
}

var ErrIdentity = errors.New("a bus client needs an address and a token")

func New(o Options) (*Client, error) {
	c := &Client{http: o.HTTP, base: o.Base, addr: o.Addr, token: o.Token}
	if o.Token == "" && !o.Tokenless || o.Addr == "" && o.HTTP == nil {
		return nil, ErrIdentity
	}
	if c.http == nil {
		roots, err := o.Route.Roots()
		if err != nil && strings.HasPrefix(o.Addr, "https://") && o.Pin == "" {
			return nil, err
		}
		c.http, c.base = api.DialPinned(o.Addr, o.Pin, roots, o.Route.Proxy)
		if c.http.Transport == nil { // http://: the default one would take a proxy from the environment
			own := http.DefaultTransport.(*http.Transport).Clone()
			own.Proxy = o.Route.Proxy
			c.http.Transport = own
		}
		// A redirect would carry the token to wherever it points.
		c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	// A read of an inbox has a connection of its own, used once: net/http
	// repeats a GET whose reused connection dies, and a repeated read may take
	// a second message.
	poll := *c.http
	poll.Timeout = 0
	switch t := poll.Transport.(type) {
	case nil:
		own := http.DefaultTransport.(*http.Transport).Clone()
		own.DisableKeepAlives = true
		poll.Transport = own
	case *http.Transport:
		own := t.Clone()
		own.DisableKeepAlives = true
		poll.Transport = own
	}
	c.poll = &poll
	return c, nil
}

// Format keeps the token out of every print of a client.
func (c *Client) Format(f fmt.State, _ rune) { fmt.Fprintf(f, "busclient(%s)", c.addr) }

// Format keeps the token out of every print of options.
func (o Options) Format(f fmt.State, _ rune) { fmt.Fprintf(f, "options(%s)", o.Addr) }

// Close gives up idle connections. Calls under way go on.
func (c *Client) Close() {
	c.http.CloseIdleConnections()
	c.poll.CloseIdleConnections()
}

// tokenLeast is well under the length of any token a daemon issues. Something
// shorter is no credential, and replacing it would garble the text.
const tokenLeast = 16

// clean takes the token out of a text.
func (c *Client) clean(text string) string {
	if len(c.token) < tokenLeast {
		return text
	}
	return strings.ReplaceAll(text, c.token, "[hidden]")
}

// Do is one call as the daemon answers it: the body and the status, whatever it
// is. An error means there is no answer: Unreachable when the daemon did not
// give one. The daemon's protocol is checked before the first call.
func (c *Client) Do(ctx context.Context, method, path string, q url.Values, body any) ([]byte, int, error) {
	if path == "/identity" {
		data, code, err := c.raw(ctx, method, path, q, body, nil)
		if err == nil && code < 400 {
			err = CheckProtocol(data)
		}
		return data, code, err
	}
	return c.do(ctx, method, path, q, body, nil)
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values, body any, header http.Header) ([]byte, int, error) {
	if err := c.Ready(ctx); err != nil {
		return nil, 0, err
	}
	data, code, err := c.raw(ctx, method, path, q, body, header)
	return HideInternal(data, code), code, err
}

func (c *Client) url(path string, q url.Values) string {
	if len(q) > 0 {
		return c.base + path + "?" + q.Encode()
	}
	return c.base + path
}

// raw is one exchange. What it gives back as a failure, an error or the body of
// an answer that is not a success, holds no token, so nothing kept or made of it
// does. A success is passed on as it is: it may be a credential asked for.
func (c *Client) raw(ctx context.Context, method, path string, q url.Values, body any, header http.Header) ([]byte, int, error) {
	data, code, err := c.exchange(ctx, method, path, q, body, header)
	if err != nil || code >= 300 {
		data = []byte(c.clean(string(data)))
	}
	return data, code, c.failed(err)
}

func (c *Client) exchange(ctx context.Context, method, path string, q url.Values, body any, header http.Header) ([]byte, int, error) {
	var buf io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		buf = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url(path, q), buf)
	if err != nil {
		return nil, 0, err
	}
	c.sign(req)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header[k] = v
	}
	// The probe must not prime an idle connection on which net/http can
	// transparently replay the first application GET after a dropped read.
	req.Close = path == "/identity"
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, Unreachable{err}
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return out, resp.StatusCode, Unreachable{err}
	}
	return out, resp.StatusCode, nil
}

// The token is the one thing a call carries (docs/02-access.md#what-a-call-carries).
func (c *Client) sign(r *http.Request) {
	if c.token != "" {
		r.Header.Set(api.HeaderToken, c.token)
	}
}

// Ready says whether the daemon speaks this client's protocol. It asks once;
// callers at the same time share the question, and a failure is asked again.
func (c *Client) Ready(ctx context.Context) error {
	c.mu.Lock()
	if p := c.probe; p != nil {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.done:
			return p.err
		}
	}
	p := &probe{done: make(chan struct{})}
	c.probe = p
	c.mu.Unlock()
	bounded, cancel := context.WithTimeout(ctx, probeWait)
	defer cancel()
	data, code, err := c.raw(bounded, "GET", "/identity", nil, nil, nil)
	if err == nil && code >= 400 {
		err = fmt.Errorf("identity refused (%d): %s", code, data)
	}
	if err == nil {
		err = CheckProtocol(data)
	}
	p.err = err
	c.mu.Lock()
	if err != nil {
		c.probe = nil
	}
	close(p.done)
	c.mu.Unlock()
	return err
}

// CheckProtocol reads what a daemon says of itself at /identity.
func CheckProtocol(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return fmt.Errorf("protocol error: identity must be an object")
	}
	values := [2]int{}
	for i, field := range []string{"protocol", "protocol_min"} {
		if raw, ok := fields[field]; !ok || json.Unmarshal(raw, &values[i]) != nil || string(raw) == "null" || values[i] < 0 {
			return fmt.Errorf("protocol error: %s must be a nonnegative integer", field)
		}
	}
	if values[1] > values[0] {
		return fmt.Errorf("protocol error: protocol_min exceeds protocol")
	}
	if Protocol < values[1] {
		return fmt.Errorf("daemon too new for this client")
	}
	if values[0] != Protocol || values[1] != Protocol {
		return fmt.Errorf("daemon protocol is unsupported")
	}
	return nil
}

// HideInternal keeps the cause of a daemon's internal error from the caller.
func HideInternal(data []byte, code int) []byte {
	if code == http.StatusInternalServerError {
		return []byte(`{"error":"internal daemon error"}`)
	}
	return data
}

// Get is one GET whose answer is passed on as the daemon said it; a refusal is
// a *Refusal.
func (c *Client) Get(ctx context.Context, path string, q url.Values) (json.RawMessage, error) {
	return c.answer(c.Do(ctx, "GET", path, q, nil))
}

// Post is Get for a change.
func (c *Client) Post(ctx context.Context, path string, q url.Values, body any) (json.RawMessage, error) {
	return c.answer(c.Do(ctx, "POST", path, q, body))
}

func (c *Client) answer(data []byte, code int, err error) (json.RawMessage, error) {
	if err != nil {
		return nil, err
	}
	if code >= 300 {
		return nil, c.refusal(data, code)
	}
	return data, nil
}

func into[T any](data json.RawMessage, err error) (T, error) {
	var out T
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return out, fmt.Errorf("the daemon's answer could not be read: %w", err)
	}
	return out, nil
}
