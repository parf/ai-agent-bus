// Package codex is Codex as a runtime of internal/launcher: an App Server that has
// the session's conversations, and a terminal program that is one client of it. The
// launcher is another.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/websocket"

	"github.com/parf/ai-agent-bus/internal/version"
)

const (
	askWait   = 30 * time.Second // for an answer
	openWait  = time.Minute      // for a conversation that is read from the disk
	writeWait = 10 * time.Second // for the server to take a request in
)

// messageMost is the longest message that is read: a list of a hundred
// conversations has the first words of each. A longer one ends the connection.
var messageMost = 64 << 20

// Refused is an answer that is no yes. Its text is Codex's own and may quote what
// was sent.
type Refused struct {
	Asked, Says string
	Code        int
	data        string
}

func (r *Refused) Error() string { return fmt.Sprintf("Codex refused %s: %s", r.Asked, r.Says) }

// errNoAnswer says that a request was sent, and no more.
var errNoAnswer = errors.New("Codex gave no answer")

// Client is the launcher's connection to the App Server. What the server tells
// and answers is taken in the order in which it comes, by one reader.
type Client struct {
	ws      *websocket.Conn
	told    func(method string, params json.RawMessage) // must not wait for anything
	done    chan struct{}
	silent  atomic.Bool // a request got no answer, and nothing has come since
	mu      sync.Mutex
	last    int
	waiting map[int]*question
}

type question struct {
	method string
	heard  func(json.RawMessage) // runs before anything that the server says later
	answer chan error
}

// Dial opens the connection and says who is there. told gets what the server says
// by itself.
func Dial(ctx context.Context, socket string, told func(method string, params json.RawMessage)) (*Client, error) {
	return dial(ctx, socket, told, false)
}

func dial(ctx context.Context, socket string, told func(string, json.RawMessage), panel bool) (*Client, error) {
	conn, err := (&net.Dialer{Timeout: askWait}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	return greet(ctx, conn, told, panel)
}

func greet(ctx context.Context, conn net.Conn, told func(method string, params json.RawMessage), panel bool) (*Client, error) {
	config, err := websocket.NewConfig("ws://localhost/", "http://localhost")
	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	conn.SetDeadline(time.Now().Add(askWait))
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	ws, err := websocket.NewClient(config, conn)
	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	conn.SetDeadline(time.Time{})
	c := &Client{ws: ws, told: told, done: make(chan struct{}), waiting: map[int]*question{}}
	go c.read(panel)
	// Ask AI alone needs the user item's client ID and each answer part's start.
	skip := "item/started"
	if panel {
		skip = ""
	}
	err = c.ask(ctx, askWait, "initialize", map[string]any{
		"clientInfo": map[string]any{"name": "agent-bus", "title": "agent-bus", "version": version.String},
		// What a turn does, piece by piece, is the terminal program's. The answers come
		// whole, with item/completed.
		"capabilities": map[string]any{"experimentalApi": false, "optOutNotificationMethods": strings.Fields(skip + `
			item/agentMessage/delta item/commandExecution/outputDelta item/fileChange/outputDelta item/fileChange/patchUpdated
			item/mcpToolCall/progress item/plan/delta item/reasoning/summaryPartAdded item/reasoning/summaryTextDelta item/reasoning/textDelta
			rawResponse/completed rawResponseItem/completed turn/diff/updated turn/plan/updated thread/tokenUsage/updated account/rateLimits/updated`)},
	}, nil)
	if err == nil {
		err = c.write(map[string]any{"method": "initialized"})
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// Done is closed when nothing comes from the server any more.
func (c *Client) Done() <-chan struct{} { return c.done }

func (c *Client) Close() { c.ws.Close() }

func (c *Client) read(panel bool) {
	defer close(c.done)
	defer c.ws.Close()
	most := &limit{from: c.ws}
	d := json.NewDecoder(most)
	for {
		most.left = messageMost
		var m struct {
			ID, Params, Result json.RawMessage
			Method             string
			Error              *struct {
				Code    int
				Message string
				Data    json.RawMessage
			}
		}
		if d.Decode(&m) != nil {
			return
		}
		c.silent.Store(false)
		switch {
		case m.Method == "":
			id, _ := strconv.Atoi(string(m.ID))
			c.mu.Lock()
			q := c.waiting[id]
			delete(c.waiting, id)
			c.mu.Unlock()
			switch {
			case q == nil: // nobody waits any longer
			case m.Error != nil:
				q.answer <- &Refused{Asked: q.method, Says: m.Error.Message, Code: m.Error.Code, data: string(m.Error.Data)}
			default:
				q.heard(m.Result)
				q.answer <- nil
			}
		case m.ID == nil:
			c.told(m.Method, m.Params)
		case panel:
			if c.write(panelResponse(m.ID, m.Method, m.Params)) != nil {
				return
			}
		}
		// A question of the server's, an approval say, is for the person: the terminal
		// program gets it too, and the first answer counts.
	}
}

// limit ends a message that is too long, and not a connection that is used for long.
type limit struct {
	from io.Reader
	left int
}

func (l *limit) Read(p []byte) (int, error) {
	if l.left == 0 {
		return 0, errors.New("a message is too long")
	}
	n, err := l.from.Read(p[:min(len(p), l.left)])
	l.left -= n
	return n, err
}

func (c *Client) write(message any) error {
	text, err := json.Marshal(message)
	if err != nil {
		return err
	}
	c.ws.SetWriteDeadline(time.Now().Add(writeWait))
	if _, err = c.ws.Write(text); err != nil {
		c.ws.Close() // half of a message may be there
	}
	return err
}

// ask sends a request and waits for the answer, which heard gets if it is a yes.
// With errNoAnswer the server may have the request; with any other error it has
// refused it or never got it.
func (c *Client) ask(ctx context.Context, wait time.Duration, method string, params any, heard func(json.RawMessage)) error {
	if heard == nil {
		heard = func(json.RawMessage) {}
	}
	q := &question{method: method, heard: heard, answer: make(chan error, 1)}
	c.mu.Lock()
	c.last++
	id := c.last
	c.waiting[id] = q
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waiting, id)
		c.mu.Unlock()
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.write(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return fmt.Errorf("%s was not sent: %w", method, err)
	}
	late := time.NewTimer(wait)
	defer late.Stop()
	select {
	case err := <-q.answer:
		return err
	case <-late.C:
	case <-ctx.Done():
	case <-c.done:
	}
	select {
	case err := <-q.answer: // the server has answered and ended
		return err
	default:
		c.silent.Store(true)
		return fmt.Errorf("%w to %s", errNoAnswer, method)
	}
}

// get is ask for a caller that wants the answer itself.
func get[T any](ctx context.Context, c *Client, wait time.Duration, method string, params any) (answer T, err error) {
	var bad error
	var got T
	err = c.ask(ctx, wait, method, params, func(result json.RawMessage) { bad = json.Unmarshal(result, &got) })
	if err != nil {
		return answer, err // the reader may still write to got
	}
	if bad != nil {
		return answer, fmt.Errorf("Codex's answer to %s cannot be read: %w", method, bad)
	}
	return got, nil
}
