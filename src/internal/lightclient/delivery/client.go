package delivery

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/lightclient/backend"
	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/version"
)

const (
	readWait = 55 * time.Second // just under the longest wait of the bus
	// barredWait is for a name whose User is suspended. That may be undone, so
	// the session goes on asking, but seldom.
	barredWait = 30 * time.Minute
	askWait    = 5 * time.Second        // for the answer to a session ask, also after the session has ended
	lookupWait = 250 * time.Millisecond // of it, for the session's record
)

// Client is one session's bus, as its backend uses it.
type Client struct {
	bus    *busclient.Client
	attach link.Attach

	barred time.Duration
	lookup time.Duration
	logf   func(format string, args ...any)
	tell   func(text string) // one line to the session

	mu   sync.Mutex
	late []json.RawMessage  // taken from the inbox by a tool, and still to be shown
	wake context.CancelFunc // ends the wait that Take is in
	// confirm is the message the session has, or that is given up, for the bus
	// to hear at the next read (docs/04-messaging.md#confirmed-hand-over).
	confirm string
	// tools are the messages a tool took, which the bus does not keep: their
	// confirm would make it hand out the one it does keep again.
	tools map[string]bool
	old   bool // the bus knows no confirm, and hands each message over once
}

const confirmWait = 2 * time.Second // for the bus to hear the last confirm of a session that ends

// Confirm notes that the session has a message, or that it is given up, also
// one an earlier client of the name took. That of a message a tool took is not
// the bus's to hear.
func (c *Client) Confirm(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.tools[id]:
		delete(c.tools, id)
	case id != "":
		c.confirm = id
	}
}

// Open makes a session's client from what the session presented, and looks for
// nothing anywhere else.
func Open(a link.Attach) (backend.Client, error) {
	bus, err := busclient.New(busclient.Options{Addr: a.Addr, Token: a.Token.Reveal(), Pin: a.Fingerprint})
	if err != nil {
		return nil, err
	}
	return &Client{bus: bus, attach: a, barred: barredWait, lookup: lookupWait, logf: func(string, ...any) {}, tell: func(string) {}}, nil
}

func (c *Client) Close() {
	c.mu.Lock()
	id := c.confirm
	c.mu.Unlock()
	if id != "" && !c.old {
		ctx, cancel := context.WithTimeout(context.Background(), confirmWait)
		if err := c.bus.Confirm(ctx, "", id); err != nil {
			c.logf("the bus did not hear that message %s was confirmed, and hands it out again: %v", Label(id), err)
		}
		cancel()
	}
	c.bus.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, m := range c.late {
		var e protocol.Envelope
		_ = json.Unmarshal(m, &e)
		c.logf("message %s from %s was taken for a cancelled call and is lost: the session ended", Label(e.ID), Label(e.From))
	}
	c.late = nil
}

// Who is the name that the bus itself gives this token.
func (c *Client) Who(ctx context.Context) (string, error) {
	name, err := c.bus.Who(ctx)
	return name, refused(err)
}

// refused marks the two refusals the backend acts on.
func refused(err error) error {
	var no *busclient.Refusal
	switch {
	case !errors.As(err, &no):
		return err
	case no.Credential():
		return fmt.Errorf("%w: %w", backend.ErrCredential, err)
	case no.SecondReader():
		return fmt.Errorf("%w: %w", backend.ErrHeld, err)
	}
	return err
}

// Take waits for the next message the session is to be shown. A question to the
// session about itself is answered here, so nobody ever holds it and no later
// backend can answer it again.
func (c *Client) Take(ctx context.Context) ([]byte, bool, error) {
	for told := false; ; {
		late, wait := c.next(ctx)
		if late != nil {
			return late, false, nil
		}
		c.mu.Lock()
		confirm := c.confirm
		c.mu.Unlock()
		m, err := c.bus.Consume(wait, busclient.Read{Wait: readWait, Confirms: !c.old, Confirm: confirm})
		if no := (*busclient.Refusal)(nil); !c.old && errors.As(err, &no) && no.Status == http.StatusBadRequest && strings.Contains(no.Text, `"confirm"`) {
			c.old = true
			c.logf("this bus knows no confirm: it hands each message over once, and a message on its way is lost if this backend dies")
			continue
		}
		if told && err == nil {
			c.logf("the inbox can be read again")
		}
		if err == nil || m != nil { // the bus has heard the confirm
			c.mu.Lock()
			if c.confirm == confirm {
				c.confirm = ""
			}
			c.mu.Unlock()
		}
		if m != nil { // also when ctx has ended: the inbox has it no more
			if m.Ask != "" && m.Again && m.Receipt == "" && m.To == c.attach.Name {
				c.Confirm(m.ID) // a question that may have been answered already
				return nil, false, nil
			}
			if c.AnswerAsk(ctx, m.Envelope) {
				c.Confirm(m.ID)
				return nil, false, nil
			}
			return m.Raw, m.Again, nil
		}
		if wait.Err() != nil && ctx.Err() == nil {
			continue
		}
		// Today's face asks again only when the User is suspended, and gives up
		// on any other 403. Here every 403 is asked again, on purpose: a right
		// that comes back then needs no restart.
		var no *busclient.Refusal
		if !errors.As(err, &no) || no.Status != http.StatusForbidden {
			return nil, false, refused(err)
		}
		if !told {
			c.logf("inbox: %v; asking again every %s", err, c.barred)
			told = true
		}
		select {
		case <-time.After(c.barred):
		case <-wait.Done():
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
		}
	}
}

// next is a message that came late, or what a wait for another one lasts.
func (c *Client) next(ctx context.Context) (json.RawMessage, context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.wake != nil {
		c.wake()
	}
	if len(c.late) > 0 {
		m := c.late[0]
		c.late = c.late[1:]
		return m, nil
	}
	ctx, c.wake = context.WithCancel(ctx)
	return nil, ctx
}

// Late has a message shown that a tool took from the inbox after its call was
// cancelled: Claude is given no answer to such a call. Take hands it on next,
// so it goes out as every message does: of any size, held until it is written,
// and kept.
func (d *Delivery) Late(raw json.RawMessage) {
	c := d.client
	c.mu.Lock()
	defer c.mu.Unlock()
	c.late = append(c.late, raw)
	var e struct {
		ID string `json:"message_id"`
	}
	if json.Unmarshal(raw, &e) == nil && e.ID != "" {
		if c.tools == nil {
			c.tools = map[string]bool{}
		}
		c.tools[e.ID] = true
	}
	if c.wake != nil {
		c.wake() // which loses nothing: see Consume
	}
}

// AnswerAsk says whether a message was a question to this session about itself,
// and if so it has answered it. An answer whose outcome is not known may have
// arrived, so it is never sent again.
func (c *Client) AnswerAsk(ctx context.Context, e protocol.Envelope) bool {
	if e.Ask == "" || e.Receipt != "" || e.To != c.attach.Name {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), askWait)
	defer cancel()
	answer := busclient.RouteOf(e).Reply(c.about(ctx, e.Ask))
	answer.Re = e.ID
	if _, err := c.bus.Send(ctx, answer); err != nil {
		c.tell(fmt.Sprintf("message %s from %s was consumed and dropped: its answer may already have been sent: %.300s", Label(e.ID), Label(e.From), err))
	}
	return true
}

// AnswerAsk is the client's, for a message that a tool took.
func (d *Delivery) AnswerAsk(ctx context.Context, e protocol.Envelope) bool {
	return d.client.AnswerAsk(ctx, e)
}

// The picture of the claude runtime, as src/mcp/session-images.ts has it.
//
//go:embed claude.webp
var claude []byte

var runtimes = []string{"claude", "codex", "opencode", "agy"}

// about is what this session says of itself.
func (c *Client) about(ctx context.Context, ask string) string {
	switch ask {
	case protocol.AskHelpConfig, protocol.AskHelpSecret:
		return "none"
	case protocol.AskMCP:
		return `{"tools":[]}`
	case protocol.AskHelp, protocol.AskHelpJSON, protocol.AskImage:
	default:
		return "unsupported: " + ask
	}
	purpose, tags := c.attach.Description, []string{}
	quick, cancel := context.WithTimeout(ctx, c.lookup)
	defer cancel()
	var r protocol.Record
	if raw, err := c.bus.Lookup(quick, c.attach.Name); err == nil && json.Unmarshal(raw, &r) == nil {
		tags = append(tags, r.Tags...)
		if r.Descr != "" {
			purpose = r.Descr
		}
	}
	runtime := c.attach.Runtime
	if runtime == "" {
		runtime = "unknown"
		if i := slices.IndexFunc(tags, func(t string) bool { return slices.Contains(runtimes, t) }); i >= 0 {
			runtime = tags[i]
		}
	}
	offered := []string{protocol.AskHelpConfig, protocol.AskHelpSecret, protocol.AskHelpJSON, protocol.AskMCP}
	if runtime == "claude" {
		if ask == protocol.AskImage {
			return base64.StdEncoding.EncodeToString(claude)
		}
		offered = append(offered, protocol.AskImage)
	} else if ask == protocol.AskImage {
		return "unsupported: " + ask
	}
	description := joined("\n", "AI CLI session; talk to it in plain text", purpose)
	if ask == protocol.AskHelpJSON {
		return string(encode(struct {
			Description string         `json:"description"`
			Version     string         `json:"version"`
			Tags        []string       `json:"tags"`
			Runtime     string         `json:"runtime"`
			Dir         string         `json:"cwd"`
			Formats     []string       `json:"body_formats"`
			Methods     map[string]any `json:"methods"`
			Config      map[string]any `json:"config"`
			Secrets     []string       `json:"secrets"`
			Asks        []string       `json:"asks"`
		}{description, version.String, tags, runtime, c.attach.Dir, []string{"text"}, map[string]any{}, map[string]any{}, []string{},
			append([]string{protocol.AskHelp}, offered...)}))
	}
	labels := strings.Join(tags, ", ")
	if labels == "" {
		labels = "none"
	}
	return fmt.Sprintf("%s\nRuntime: %s\nCWD: %s\nTags: %s\nAsks: %s", description, runtime, c.attach.Dir, labels, strings.Join(offered, ", "))
}
