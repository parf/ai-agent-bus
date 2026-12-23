package busclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// List is every record this client may see, of one kind and with one tag when
// they are given.
func (c *Client) List(ctx context.Context, kind, tag string) (json.RawMessage, error) {
	q := url.Values{}
	if kind != "" {
		q.Set("kind", kind)
	}
	if tag != "" {
		q.Set("tag", tag)
	}
	return c.Get(ctx, "/ls", q)
}

// Records is List decoded.
func (c *Client) Records(ctx context.Context, kind, tag string) ([]protocol.Record, error) {
	all, err := into[[]protocol.Record](c.List(ctx, kind, tag))
	return all, c.failed(err)
}

// Lookup is one record as the daemon says it; a name that is not there, or not
// to be seen, is a Refusal with status 404.
func (c *Client) Lookup(ctx context.Context, name string) (json.RawMessage, error) {
	return c.Get(ctx, "/lookup", url.Values{"name": {name}})
}

// Known says whether a name has a record.
func (c *Client) Known(ctx context.Context, name string) (bool, error) {
	if _, err := protocol.ParseName(name); err != nil {
		return false, err
	}
	_, err := c.Lookup(ctx, name)
	var refused *Refusal
	if errors.As(err, &refused) && refused.Status == http.StatusNotFound {
		return false, nil
	}
	return err == nil, err
}

// Register makes or changes a record. With createOnly one that exists stays as
// it is and the call is refused.
func (c *Client) Register(ctx context.Context, r protocol.Record, createOnly bool) (json.RawMessage, error) {
	var header http.Header
	if createOnly {
		header = http.Header{"If-None-Match": {"*"}}
	}
	return c.answer(c.do(ctx, "POST", "/register", nil, r, header))
}

func (c *Client) Unregister(ctx context.Context, name string) error {
	_, err := c.Post(ctx, "/unregister", nil, map[string]string{"name": name})
	return err
}

// Secret is a record's secret exactly as it is stored.
func (c *Client) Secret(ctx context.Context, name string) (string, error) {
	data, code, err := c.Do(ctx, "GET", "/secret", url.Values{"name": {name}}, nil)
	if err != nil || code >= 400 {
		_, err = c.answer(data, code, err)
		return "", err
	}
	return string(data), nil
}

// Token asks for a principal's credential. The daemon gives it for a name this
// client owns, or to its own owner.
func (c *Client) Token(ctx context.Context, name string) (string, error) {
	data, err := c.Post(ctx, "/token", nil, map[string]any{"name": name, "rotate": false})
	if err != nil {
		return "", err
	}
	var got struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(data, &got) != nil || strings.TrimSpace(got.Token) == "" {
		return "", errors.New("no token in the answer")
	}
	return got.Token, nil
}
