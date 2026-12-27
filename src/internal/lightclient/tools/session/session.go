// Package session is what one session does as itself: find others, send, ask,
// read and answer messages, and have its launcher rename it, start it over or
// label its tab. Every call goes through that session's own bus client, or to
// its own launcher with its own control credential.
package session

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/lightclient/backend"
	"github.com/parf/ai-agent-bus/internal/lightclient/delivery"
	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

const (
	callWait    = "30s" // ab_call's default
	callMost    = 5 * time.Minute
	consumeWait = "5s"
	readMost    = time.Minute // the daemon's cap on one read
)

// Session is what this package uses of a *backend.Session.
type Session interface {
	Attach() link.Attach
	Logf(format string, args ...any)
	// PauseInbox has no new message taken, and returns when the one in hand is
	// with the runtime.
	PauseInbox(ctx context.Context) error
	// Reattach ends this attachment once the running request is answered. The
	// connector comes back with its session file as it then stands, and is
	// proved again.
	Reattach()
	// Renamed says whether the session has another name by now than Attach says.
	Renamed() bool
}

type tools struct {
	s Session
	d *delivery.Delivery
	// after is backend.AfterAnswer.
	after func(context.Context, func(context.Context)) bool
}

// Tools are one session's. d is that same session's delivery.
func Tools(s Session, d *delivery.Delivery) []mcp.Tool {
	return (&tools{s, d, backend.AfterAnswer}).all()
}

func (t *tools) all() []mcp.Tool {
	return []mcp.Tool{
		{Name: "ab_ls", Call: t.list},
		{Name: "ab_send", Call: t.send},
		{Name: "ab_call", Call: t.call},
		{Name: "ab_consume", Call: t.consume},
		{Name: "ab_reply", Call: t.reply},
		{Name: "ab_receipt", Call: t.receipt},
		{Name: "ab_rename", Call: t.rename},
		{Name: "ab_reset", Call: t.reset},
		{Name: "ab_tab_title", Call: t.label},
	}
}

var asks = []string{protocol.AskHelp, protocol.AskHelpConfig, protocol.AskHelpSecret, protocol.AskHelpJSON, protocol.AskMCP, "status"}

func askOf(a mcp.Args) (string, error) {
	ask, err := a.Maybe("ask")
	if err != nil || ask == "" {
		return "", err
	}
	if !slices.Contains(asks, ask) {
		return "", mcp.BadArgs{Text: "ask is help, help-config, help-secret, help-json, mcp or status"}
	}
	if text, err := a.Maybe("text"); err != nil {
		return "", err
	} else if text != "" {
		return "", mcp.BadArgs{Text: "an ask carries no text"}
	}
	return ask, nil
}

// addressed is who a message goes to and what it says: a text, or an ask.
func addressed(a mcp.Args, ask string) (e protocol.Envelope, err error) {
	e.Ask = ask
	if e.To, err = a.Need("to"); err == nil && ask == "" {
		e.Body, err = a.Need("text")
	}
	return e, err
}

func (t *tools) send(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	topic, err := a.Maybe("topic")
	if err != nil {
		return mcp.Result{}, err
	}
	tag, err := a.Maybe("tag")
	if err != nil {
		return mcp.Result{}, err
	}
	ask, err := askOf(a)
	if err != nil {
		return mcp.Result{}, err
	}
	e, err := addressed(a, ask)
	if err != nil {
		return mcp.Result{}, err
	}
	e.Topic, e.Tag = topic, tag
	sent, err := t.d.Bus().Send(ctx, e)
	if err != nil {
		return mcp.Result{}, err
	}
	// An answer is matched on the topic and the tag, so they are said again.
	said := fmt.Sprintf("the bus accepted %s for %s", sent.ID, sent.To)
	switch {
	case topic != "" && tag != "":
		said += fmt.Sprintf(" (topic %s, tag %s)", topic, tag)
	case topic != "":
		said += fmt.Sprintf(" (topic %s)", topic)
	case tag != "":
		said += fmt.Sprintf(" (tag %s)", tag)
	}
	if sent.Readers != nil {
		said += fmt.Sprintf("\nreaders: %d", *sent.Readers)
		if *sent.Readers == 0 {
			said += "\n" + protocol.NoReadWaiting(sent.To)
		}
	}
	if warning := t.d.Bus().AnswerWarning(ctx, sent.SendResult); warning != "" {
		said += "\n" + warning
	}
	r := mcp.Say(said)
	if sent.Readers != nil {
		r.Structured = map[string]int{"readers": *sent.Readers}
	}
	return r, nil
}

var duration = regexp.MustCompile(`^(\d+(?:\.\d+)?)(ms|s|m)$`)

// millis reads "30s", "500ms" or "2m", or says false.
func millis(text string) (float64, bool) {
	m := duration.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseFloat(m[1], 64)
	return n * map[string]float64{"ms": 1, "s": 1000, "m": 60000}[m[2]], err == nil
}

// left is a wait for what remains until then, as text for the daemon.
func left(until time.Time) (string, bool) {
	ms := time.Until(until).Milliseconds()
	return fmt.Sprintf("%dms", min(ms, readMost.Milliseconds())), ms > 0
}

// call sends one message and waits for its answer. The tag is made here, so
// that no two answers mix.
func (t *tools) call(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	ask, err := askOf(a)
	if err != nil {
		return mcp.Result{}, err
	}
	e, err := addressed(a, ask)
	if err != nil {
		return mcp.Result{}, err
	}
	wait, err := a.Maybe("wait")
	if err != nil {
		return mcp.Result{}, err
	}
	if wait == "" {
		wait = callWait
	}
	ms, ok := millis(wait)
	if !ok || ms <= 0 || ms > float64(callMost.Milliseconds()) {
		return mcp.Result{}, mcp.BadArgs{Text: "wait is a duration above 0 and at most 5m, e.g. 30s or 2m"}
	}
	if e.Topic, err = a.Maybe("topic"); err != nil {
		return mcp.Result{}, err
	}
	if e.Topic == "" {
		if e.Topic = "call"; ask != "" {
			e.Topic = "ask-" + ask
		}
	}
	bus, most := t.d.Bus(), time.Duration(ms*float64(time.Millisecond))
	until := time.Now().Add(most)
	// The check is part of the wait, and leaves a short one at least half of itself.
	check, cancel := context.WithTimeout(ctx, most/2)
	err = bus.CanAnswer(check, e.To, t.d.Name())
	cancel()
	if no := (busclient.CannotAnswer{}); errors.As(err, &no) {
		return mcp.Result{}, errors.New(no.Text("ab_send"))
	}
	if ctx.Err() != nil {
		return mcp.Result{}, ctx.Err()
	}
	e.Tag, e.Wait = "call-"+rand.Text(), strconv.FormatFloat(ms, 'f', -1, 64)+"ms"
	// With a wait and this address the daemon keeps the answer for the read
	// below: the inbox loop, reading the same inbox, cannot take it.
	e.ReplyTo = &protocol.ReplyTo{Name: t.d.Name(), Topic: e.Topic, Tag: e.Tag}
	sent, err := bus.Send(ctx, e)
	if err != nil {
		return mcp.Result{}, err
	}
	late := func(why, work string) (mcp.Result, error) {
		return mcp.Say(fmt.Sprintf("%s: the bus accepted %s for %s. The work may %s; check before you send it again. %s", why, sent.ID, sent.To, work, t.lateAnswer(e.Topic, e.Tag))), nil
	}
	read := busclient.Read{Topic: e.Topic, Tag: e.Tag}
	if sent.Readers != nil {
		read.Call = sent.ID
	}
	for {
		var more bool
		if read.Said, more = left(until); !more {
			return late("no answer within "+wait, "have been done")
		}
		m, _, err := t.take(ctx, read)
		var no *busclient.Refusal
		switch {
		case errors.As(err, &no) && no.Kind == "no_readers":
			return late(no.Text+". The message is still queued", "still be done")
		case errors.As(err, &no) && no.Kind == "full":
			return mcp.Say(no.Text), nil // the session's own inbox refused the answer: none comes later
		case err != nil:
			return late("the wait failed ("+err.Error()+")", "have been done")
		case m == nil || m.Receipt == protocol.ReceiptAck:
		case m.Receipt == protocol.ReceiptDone:
			return mcp.Say(fmt.Sprintf("%s finished and sent no answer (not a timeout; the work may have been done, so check before you send it again)\n%s", delivery.Label(m.From), delivery.Describe(m.Envelope))), nil
		default:
			return mcp.Say(delivery.Describe(m.Envelope)), nil
		}
	}
}

// lateAnswer says where an answer goes that comes after its call has ended.
func (t *tools) lateAnswer(topic, tag string) string {
	if t.s.Renamed() {
		return fmt.Sprintf("A late answer goes to %s, the name this session had, and does not arrive here (topic %s, tag %s).", t.s.Attach().Name, topic, tag)
	}
	return fmt.Sprintf("A late answer arrives on its own (topic %s, tag %s).", topic, tag)
}

// take is one read of a tool. It returns nil without a message for the tool. One
// that was a question to the session itself is answered here, and only counts
// as taken. A message whose call was cancelled meanwhile has left the inbox, and nobody
// reads the call's answer, so the session is sent it as any other.
func (t *tools) take(ctx context.Context, read busclient.Read) (m *busclient.Message, taken bool, err error) {
	m, err = t.d.Bus().Consume(ctx, read)
	if m == nil || t.d.AnswerAsk(ctx, m.Envelope) {
		return nil, m != nil, err
	}
	if ctx.Err() != nil {
		t.d.Late(m.Raw)
		return nil, true, ctx.Err()
	}
	t.d.Remember(m.Envelope)
	return m, true, nil
}

func (t *tools) consume(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	inbox, err := a.NonEmpty("inbox")
	if err != nil {
		return mcp.Result{}, err
	}
	topic, err := a.Maybe("topic")
	if err != nil {
		return mcp.Result{}, err
	}
	tag, err := a.Maybe("tag")
	if err != nil {
		return mcp.Result{}, err
	}
	if inbox == "" && topic == "" && tag == "" {
		if again, ok := t.d.Again(ctx); ok {
			return mcp.Say(again), nil
		}
		return mcp.Fail(fmt.Sprintf("push is on for %s: messages arrive on their own. Pass inbox to read another inbox, or topic and tag to wait for one reply.", t.d.Name())), nil
	}
	wait, err := a.Maybe("wait")
	if err != nil {
		return mcp.Result{}, err
	}
	if wait == "" {
		wait = consumeWait
	}
	// What is no duration here is the daemon's to refuse.
	ms, ok := millis(wait)
	if !ok {
		ms = math.MaxInt32
	}
	until := time.Now().Add(time.Duration(min(ms, float64(readMost.Milliseconds())) * float64(time.Millisecond)))
	read := busclient.Read{Inbox: inbox, Topic: topic, Tag: tag, Said: wait}
	for {
		m, taken, err := t.take(ctx, read)
		if err != nil {
			return mcp.Result{}, err
		}
		// An ack ends no wait for one answer; done says that none comes.
		if m != nil && (m.Receipt != protocol.ReceiptAck || topic == "" && tag == "") {
			return mcp.Say(delivery.Describe(m.Envelope)), nil
		}
		var more bool
		if read.Said, more = left(until); !taken || !more {
			return mcp.Say("nothing waiting"), nil
		}
	}
}

func (t *tools) reply(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	v, err := a.Needs("message_id", "text")
	if err != nil {
		return mcp.Result{}, err
	}
	t.d.Answered(v[0]) // before anything can fail: naming the id is the proof
	route, ok := t.d.Route(v[0])
	if !ok {
		return noContext(v[0]), nil
	}
	sent, err := t.d.Bus().Send(ctx, route.Reply(v[1]))
	if err != nil {
		return mcp.Result{}, err
	}
	return mcp.Say(fmt.Sprintf("replied to %s as %s", route.From, sent.ID)), nil
}

func (t *tools) receipt(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	v, err := a.Needs("message_id", "kind") // which kinds there are is the daemon's to say
	if err != nil {
		return mcp.Result{}, err
	}
	t.d.Answered(v[0])
	to, err := a.NonEmpty("to")
	if err != nil {
		return mcp.Result{}, err
	}
	route := busclient.Route{ID: v[0], From: to}
	if to == "" {
		var ok bool
		if route, ok = t.d.Route(v[0]); !ok {
			return noContext(v[0]), nil
		}
	} else {
		if route.Topic, err = a.Maybe("topic"); err != nil {
			return mcp.Result{}, err
		}
		if route.Tag, err = a.Maybe("tag"); err != nil {
			return mcp.Result{}, err
		}
	}
	if _, err := t.d.Bus().Send(ctx, route.Receipt(v[1])); err != nil {
		return mcp.Result{}, err
	}
	return mcp.Say(fmt.Sprintf("told %s %s for %s", route.From, v[1], v[0])), nil
}

func noContext(id string) mcp.Result {
	return mcp.Fail("no reply context for " + id + ": this session did not consume it, or it aged out of the last 200. " +
		"Use ab_send with the original sender, topic and tag — a reply is matched on all three.")
}

// The launcher's own tools.

func (t *tools) label(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	text, err := a.Maybe("label")
	if err != nil {
		return mcp.Result{}, err
	}
	l, ok := t.launcher()
	if !ok {
		return mcp.Fail("the tab label needs an ab-* launcher; this session has none"), nil
	}
	said, status, err := l.post(ctx, 5*time.Second, "label", optional("label", text))
	return answered(said, status, err), nil
}

// answered is a launcher's answer in its own words.
func answered(said string, status int, err error) mcp.Result {
	switch {
	case err != nil:
		return mcp.Fail("Error: " + err.Error())
	case status != http.StatusOK:
		return mcp.Fail(said)
	}
	return mcp.Say(said)
}

const pauseWait = 15 * time.Second

// rename has the launcher give this session another name. Nothing is read
// meanwhile: the launcher takes the old name's record away. Whatever comes of
// it, the session attaches again and is proved under the name its file holds.
func (t *tools) rename(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	name, err := a.Maybe("name")
	if err != nil {
		return mcp.Result{}, err
	}
	l, ok := t.launcher()
	if !ok {
		return mcp.Fail("Restart the ab-* launcher to enable coordinated renaming; this older launcher cannot move its inbox reader. No address was changed."), nil
	}
	defer t.s.Reattach()
	paused, stop := context.WithTimeout(ctx, pauseWait)
	defer stop()
	if err := t.s.PauseInbox(paused); err != nil {
		return mcp.Fail("the inbox did not come to rest: " + err.Error() + ". No address was changed."), nil
	}
	if err := ctx.Err(); err != nil {
		return mcp.Result{}, err
	}
	// Once asked, the launcher goes on, so a cancelled call waits for it too.
	said, status, err := l.post(context.WithoutCancel(ctx), time.Minute, "rename", optional("name", name))
	if err != nil {
		return mcp.Fail("the launcher did not answer, so the name may have changed; ab_ls and the tab show it: " + err.Error()), nil
	}
	return answered(said, status, nil), nil
}

// reset has the launcher start this session over. It is only armed here. The
// launcher acts on the commit, which follows once this answer has been written
// to the runtime; without it what was armed runs out and nothing restarts.
func (t *tools) reset(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	l, ok := t.launcher()
	if !ok {
		return mcp.Fail("ab_reset needs an ab-* launcher; this session has none. Nothing was reset."), nil
	}
	me := t.s.Attach()
	if me.ResetProof.Reveal() == "" {
		return mcp.Fail("this session was started by an older launcher, which cannot check who asks for a reset. End the session and start it again; then ab_reset works. Nothing was reset."), nil
	}
	arm := map[string]any{"name": t.d.Name(), "proof": me.ResetProof.Reveal()}
	where := "on the same account"
	if raw := a.Raw("account"); raw != nil {
		var n float64
		if string(raw) == "null" || json.Unmarshal(raw, &n) != nil || n != math.Trunc(n) || n < 1 || n > 5 {
			return mcp.Fail("account must be an integer from 1 to 5. Nothing was reset."), nil
		}
		// An older launcher would leave the field out and reset on the same
		// account, so it has to say that it can.
		if !me.SwitchesAccount {
			return mcp.Fail("this launcher cannot move a session to another account: only ab-claude does, from a launcher started on this release. Nothing was reset."), nil
		}
		arm["account"], where = int(n), fmt.Sprintf("on Claude account %d", int(n))
	}
	reason, err := a.Maybe("reason")
	if err != nil {
		return mcp.Result{}, err
	}
	if reason != "" {
		arm["reason"] = reason
	}
	armed, status, err := l.post(ctx, 10*time.Second, "reset", arm)
	if err != nil {
		return mcp.Fail("not reset: Error: " + err.Error()), nil
	}
	if status != http.StatusOK {
		return mcp.Fail("not reset: " + armed), nil
	}
	if err := ctx.Err(); err != nil {
		return mcp.Result{}, err
	}
	accepted := mcp.Say(fmt.Sprintf("reset accepted: %s stops after this answer and starts again in a new conversation under the same name and directory, %s. Nothing of this conversation is carried over.", t.d.Name(), where))
	// Nothing may fail from here on: what follows an answer follows an error too.
	if !t.after(ctx, func(ctx context.Context) {
		said, status, err := l.post(ctx, 10*time.Second, "reset", map[string]any{"commit": strings.TrimSpace(armed)})
		if err != nil {
			t.s.Logf("reset: the commit did not reach the launcher: %v", err)
		} else if status >= 300 {
			t.s.Logf("reset: the launcher refused the commit: %s", said)
		}
	}) {
		return mcp.Fail("ab_reset needs a request id to answer before it resets. Nothing was reset."), nil
	}
	return accepted, nil
}
