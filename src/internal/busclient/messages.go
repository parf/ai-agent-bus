package busclient

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// Who is the name the daemon knows this client's token by. Only the daemon can
// say (docs/02-access.md#what-a-call-carries).
func (c *Client) Who(ctx context.Context) (string, error) {
	got, err := into[struct {
		You string `json:"you"`
	}](c.Get(ctx, "/status", nil))
	return got.You, c.failed(err)
}

// Sent is an accepted message.
type Sent struct {
	protocol.SendResult
	Raw json.RawMessage // as the daemon said it
}

// Send is one message. An answer that was lost is OutcomeUnknown: the daemon
// does not tell a repeat from a second message.
func (c *Client) Send(ctx context.Context, e protocol.Envelope) (Sent, error) {
	raw, err := c.Post(ctx, "/send", nil, e)
	if err != nil {
		var refused *Refusal
		if errors.As(err, &refused) && !AwayStatus(refused.Status) {
			return Sent{}, err
		}
		return Sent{}, OutcomeUnknown{err}
	}
	s := Sent{Raw: raw}
	if err := json.Unmarshal(raw, &s.SendResult); err != nil || s.ID == "" {
		return s, OutcomeUnknown{errors.New("could not read the send acceptance")}
	}
	return s, nil
}

// Read chooses what Consume takes.
type Read struct {
	Inbox, Topic, Tag, Host string
	Wait                    time.Duration // the daemon's own default and limit apply
	Said                    string        // a wait as its caller wrote it, for the daemon to judge; it goes before Wait
	Share, AsksOnly         bool
	Call                    string // the id of the accepted message whose answer is awaited
	// Confirms is a reader whose last message the bus keeps until a later read
	// names it in Confirm, and hands out again otherwise
	// (docs/04-messaging.md#confirmed-hand-over).
	Confirms bool
	Confirm  string
}

func (r Read) query() url.Values {
	q := url.Values{}
	for k, v := range map[string]string{"inbox": r.Inbox, "topic": r.Topic, "tag": r.Tag, "host": r.Host, "call": r.Call} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if r.Said != "" {
		q.Set("wait", r.Said)
	} else if r.Wait > 0 {
		q.Set("wait", r.Wait.String())
	}
	if r.Share {
		q.Set("share", "1")
	}
	if r.AsksOnly {
		q.Set("asks", "only")
	}
	if r.Confirms {
		q.Set("confirm", r.Confirm)
	}
	return q
}

// Message is what a read took. Raw is what the daemon sent.
type Message struct {
	protocol.Envelope
	Raw json.RawMessage
	// Again is a message that a confirming reader was handed before.
	Again bool
}

const letGo = 5 * time.Second // for the daemon to answer a read that was given up

// Consume waits for one message, or returns nil when none came. It takes the
// message off the inbox. A cancelled wait loses none: the daemon is told that
// this end is done and still answers, so what it had already handed over comes
// back here, with a nil error although ctx has ended, and anything else stays
// queued.
func (c *Client) Consume(ctx context.Context, r Read) (*Message, error) {
	if err := c.Ready(ctx); err != nil {
		return nil, c.failed(err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hard, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	var mu sync.Mutex
	var conn net.Conn
	given := false
	trace := &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
		mu.Lock()
		defer mu.Unlock()
		if conn = i.Conn; given {
			// The transport may still send the request, for an answer that
			// nobody reads.
			conn.Close()
			cancel()
		}
	}}
	defer context.AfterFunc(ctx, func() {
		mu.Lock()
		defer mu.Unlock()
		given = true
		if conn == nil || !closeWrite(conn) {
			cancel()
			return
		}
		time.AfterFunc(letGo, cancel)
	})()
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(hard, trace), "GET", c.url("/consume", r.query()), nil)
	if err != nil {
		return nil, c.failed(err)
	}
	c.sign(req)
	req.Close = true
	timeout := time.AfterFunc(pollMost, cancel)
	defer timeout.Stop()
	resp, err := c.poll.Do(req)
	var data []byte
	if err == nil {
		defer resp.Body.Close()
		data, err = io.ReadAll(resp.Body)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, c.failed(Unreachable{err})
	}
	if resp.StatusCode == http.StatusNoContent {
		return nil, ctx.Err()
	}
	if resp.StatusCode >= 300 {
		return nil, c.refusal(HideInternal(data, resp.StatusCode), resp.StatusCode)
	}
	m := &Message{Raw: data, Again: resp.Header.Get("Agent-Bus-Again") == "1"}
	if err := json.Unmarshal(data, &m.Envelope); err != nil {
		return nil, c.failed(fmt.Errorf("the daemon sent something that is not an envelope: %w", err))
	}
	return m, nil
}

// Confirm tells the bus that this reader's session has message id, and takes
// nothing: a confirming reader that ends says so last.
func (c *Client) Confirm(ctx context.Context, inbox, id string) error {
	q := url.Values{"confirm": {id}, "take": {"none"}}
	if inbox != "" {
		q.Set("inbox", inbox)
	}
	if err := c.Ready(ctx); err != nil {
		return c.failed(err)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", c.url("/consume", q), nil)
	if err != nil {
		return c.failed(err)
	}
	c.sign(req)
	resp, err := c.poll.Do(req)
	if err != nil {
		return c.failed(Unreachable{err})
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return c.refusal(HideInternal(data, resp.StatusCode), resp.StatusCode)
	}
	return nil
}

// closeWrite tells the other end that nothing more comes, and leaves the way
// back open. Under TLS it is the TCP side alone that ends: a close_notify the
// daemon has not read when it closes makes the kernel reset the connection, and
// that throws away the answer on its way here.
func closeWrite(c net.Conn) bool {
	if t, ok := c.(*tls.Conn); ok {
		c = t.NetConn()
	}
	half, ok := c.(interface{ CloseWrite() error })
	return ok && half.CloseWrite() == nil
}

const pollMost = 2 * time.Minute // past the daemon's longest wait, for a dead link

// Route is where an answer to a message belongs.
type Route struct {
	ID    string `json:"message_id"`
	From  string `json:"from"`
	Topic string `json:"topic,omitempty"`
	Tag   string `json:"tag,omitempty"`
}

// RouteOf is the sender, unless the message named somewhere else
// (docs/04-messaging.md#reply-routing).
func RouteOf(e protocol.Envelope) Route {
	r := Route{ID: e.ID, From: e.From, Topic: e.Topic, Tag: e.Tag}
	if e.ReplyTo != nil {
		r.From, r.Topic, r.Tag = e.ReplyTo.Name, e.ReplyTo.Topic, e.ReplyTo.Tag
	}
	return r
}

// Reply is an answer along r.
func (r Route) Reply(text string) protocol.Envelope {
	return protocol.Envelope{To: r.From, Topic: r.Topic, Tag: r.Tag, Body: text}
}

// Receipt says kind, protocol.ReceiptAck or protocol.ReceiptDone, about r's message.
func (r Route) Receipt(kind string) protocol.Envelope {
	return protocol.Envelope{To: r.From, Topic: r.Topic, Tag: r.Tag, Receipt: kind, Re: r.ID}
}

// NoReaders is a call whose receiver nobody reads. Its message is accepted and
// still queued.
type NoReaders struct{ Text string }

func (n NoReaders) Error() string { return n.Text }

// Unanswered is a call whose message was accepted and whose wait then failed. A
// Refusal inside it is of the wait, not of the message.
type Unanswered struct{ Err error }

func (u Unanswered) Error() string { return u.Err.Error() }
func (u Unanswered) Unwrap() error { return u.Err }

// CannotAnswer is a call that was not sent, since its receiver may not answer.
type CannotAnswer struct {
	Who, Back string // the receiver, and the agent it may not answer
}

func (e CannotAnswer) Error() string { return e.Text("send") }

// Text names the way to send without an answer, as the face spells it.
func (e CannotAnswer) Text(send string) string {
	return fmt.Sprintf("%s may not answer %s, so nothing was sent: the Allow of %s does not admit %s, or %s is not active. Use %s instead if you need no answer.", e.Who, e.Back, e.Back, e.Who, e.Who, send)
}

// Hear is told what happens while a call waits. It may be nil.
type Hear struct {
	Receipt func(protocol.Envelope)
}

// Call sends one message and waits, until ctx's deadline, for its answer.
// Nothing is sent twice. wait is how the caller said that deadline, for the
// text. The answer comes to e.ReplyTo, which the caller sets to its own inbox:
// that keeps it from another reader there
// (docs/04-messaging.md#request-and-reply). A receiver that may not answer
// there makes it CannotAnswer, with nothing sent.
func (c *Client) Call(ctx context.Context, e protocol.Envelope, wait time.Duration, hear Hear) (*Message, error) {
	until, ok := ctx.Deadline()
	if !ok {
		return nil, errors.New("a call needs a deadline")
	}
	tooLate := fmt.Errorf("no answer within %s (the work may have been done; check before you send it again)", wait)
	if ctx.Err() != nil {
		return nil, tooLate
	}
	if e.ReplyTo != nil {
		// A short wait keeps at least half of itself for the call.
		check, cancel := context.WithDeadline(ctx, time.Now().Add(time.Until(until)/2))
		err := c.CanAnswer(check, e.To, e.ReplyTo.Name)
		cancel()
		if err != nil {
			return nil, err
		}
	}
	e.Wait = time.Until(until).String()
	raw, err := c.Post(ctx, "/send", nil, e)
	if err != nil {
		if ctx.Err() != nil {
			return nil, tooLate
		}
		return nil, err
	}
	var accepted protocol.SendResult
	if err := json.Unmarshal(raw, &accepted); err != nil || accepted.ID == "" {
		return nil, fmt.Errorf("could not read the send acceptance (the work may have been done; check before you send it again)")
	}
	read := Read{Topic: e.Topic, Tag: e.Tag}
	if accepted.Readers != nil {
		read.Call = accepted.ID
	}
	for {
		if read.Wait = time.Until(until); read.Wait <= 0 {
			return nil, tooLate
		}
		m, err := c.Consume(ctx, read)
		if err != nil {
			var refused *Refusal
			if errors.As(err, &refused) && refused.Status == http.StatusConflict && refused.Kind == "no_readers" {
				return nil, fmt.Errorf("%w. The bus accepted %s and the message is still queued, so the work may still be done; check before you send it again", NoReaders{refused.Text}, c.clean(accepted.ID))
			}
			if ctx.Err() != nil {
				return nil, tooLate
			}
			return nil, Unanswered{err}
		}
		if m == nil {
			continue
		}
		if m.Receipt != "" {
			if hear.Receipt != nil {
				hear.Receipt(m.Envelope)
			}
			if m.Receipt == protocol.ReceiptDone {
				return nil, fmt.Errorf("the agent finished and sent no answer (not a timeout; the work may have been done, so check before you send it again)")
			}
			continue
		}
		return m, nil
	}
}

// AnswerRoute is the agent an answer to sent would go to, or empty when the
// question of AnswerWarning does not arise. It uses the daemon's accepted
// names, an explicit return address included.
func AnswerRoute(sent protocol.SendResult) string {
	if sent.ID == "" || sent.Re != "" || sent.Receipt != "" {
		return ""
	}
	back := sent.From
	if sent.ReplyTo != nil {
		back = sent.ReplyTo.Name
	}
	if !directAgent(sent.From) || !directAgent(sent.To) || !directAgent(back) {
		return ""
	}
	return back
}

func directAgent(name string) bool {
	return protocol.IsAgentName(name) && name != "#bus" && !strings.Contains(name, ":")
}

const warnWait = 200 * time.Millisecond

// AnswerWarning says that the agent sent to may not answer, or nothing.
func (c *Client) AnswerWarning(ctx context.Context, sent protocol.SendResult) string {
	back := AnswerRoute(sent)
	if back == "" || !c.refused(ctx, &sent.To, back) {
		return ""
	}
	return c.clean(fmt.Sprintf("warning: %s may not answer %s. Check the reply address's Allow. Do not resend.", sent.To, back))
}

// CanAnswer is CannotAnswer when the agent to, a name as the caller wrote it,
// surely may not answer back. nil is no yes: a check that is slow, fails or does
// not apply, as for a person, is nil too, and asks the daemon nothing for a
// person.
func (c *Client) CanAnswer(ctx context.Context, to, back string) error {
	if !directAgent(to) || !directAgent(back) || !c.refused(ctx, &to, back) {
		return nil
	}
	return CannotAnswer{Who: c.clean(to), Back: c.clean(back)}
}

// refused is whether the daemon says no to an answer from who to back. Only a
// confirmed refusal for a direct agent counts. It takes a moment at most, and
// puts the daemon's own name for who in its place.
func (c *Client) refused(ctx context.Context, who *string, back string) bool {
	ctx, cancel := context.WithTimeout(ctx, warnWait)
	defer cancel()
	agent, err := into[protocol.Record](c.Get(ctx, "/lookup", url.Values{"name": {*who}}))
	if err != nil || !directAgent(agent.Name) || agent.Kind != protocol.KindAgent || len(agent.Subs) != 0 || agent.RouteAllowed != nil {
		return false
	}
	answer, err := into[struct {
		Who     string `json:"who"`
		MaySend *bool  `json:"may_send"`
	}](c.Get(ctx, "/may-send", url.Values{"name": {back}, "who": {agent.Name}}))
	if err != nil || ctx.Err() != nil || answer.Who != agent.Name || answer.MaySend == nil || *answer.MaySend {
		return false
	}
	*who = agent.Name
	return true
}
