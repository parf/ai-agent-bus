// Package delivery is how the bus reaches one Claude session: the client its
// inbox is read with, what a message looks like there, the messages that are
// kept until the session shows that it reads its channel, and where an answer
// to each belongs. All that a session's next backend must know is in the
// session's state.
package delivery

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/lightclient/backend"
	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// Session is what this package uses of a *backend.Session.
type Session interface {
	Attach() link.Attach
	Client() backend.Client
	Entries() []link.Change
	State(key string) ([]byte, bool)
	Save(link.Change) error
	Notify(message []byte) error
	InboxHeld() bool
	Reader(func(backend.Client)) // the client that the session's inbox is read with
	Logf(format string, args ...any)
}

// Delivery is one session's. Its tools use it too, several at a time.
type Delivery struct {
	s      Session
	client *Client
	now    func() time.Time

	after func(context.Context, func(context.Context)) bool // backend.AfterAnswer

	mu   sync.Mutex           // one tool at a time reads the state and changes it
	sent map[string]time.Time // kept messages in an answer not known to be written, and since when
}

// New makes a session's delivery. Its client must come from Open.
func New(s Session) *Delivery {
	return &Delivery{s: s, client: s.Client().(*Client), now: time.Now, after: backend.AfterAnswer, sent: map[string]time.Time{}}
}

// Name is the session's own bus name.
func (d *Delivery) Name() string { return d.s.Attach().Name }

// Bus is the session's own bus, for its tools.
func (d *Delivery) Bus() *busclient.Client { return d.client.bus }

// Refusal says why no tool of the session may be used now, or nothing.
func (d *Delivery) Refusal() string {
	if !d.s.InboxHeld() {
		return ""
	}
	return d.Name() + " is already read by another session; this one receives nothing under that name. " +
		"Restart this session with --take-over to take the name, or start a separate session."
}

// Face is what the backend offers the session: server's tools, and the messages
// pushed beside them.
func (d *Delivery) Face(server *mcp.Server) backend.Face {
	f := face{server, d}
	d.client.logf, d.client.tell = d.s.Logf, func(text string) {
		d.s.Logf("%s", text)
		if n := f.Notice(text); n != nil {
			if err := d.s.Notify(n); err != nil {
				d.s.Logf("notice: %v", err)
			}
		}
	}
	return f
}

type face struct {
	*mcp.Server
	d *Delivery
}

// Notice is one line of ours, whatever a name in it holds.
func (f face) Notice(text string) []byte {
	return f.Server.Notice(escaped(text, func(r rune) bool { return hidden(r) || r == '\n' || r == '\t' }))
}

// Render makes a message into the line that Claude is sent, or a launcher that
// hands it on, and what the session's state gains once that is done. Nothing is kept
// for a launcher: it has said that the message arrived. It knows one by its id, so
// again is one that another launcher had, before a quit and a new start.
func (f face) Render(envelope []byte, again bool) ([]byte, []link.Change) {
	var m message
	if err := json.Unmarshal(envelope, &m); err != nil {
		panic(err) // the client has read it already; the backend says that it was dropped
	}
	if link.Handed(f.d.s.Attach().Runtime) {
		f.d.mu.Lock()
		defer f.d.mu.Unlock()
		return m.handed(again), route(f.d.s.Entries(), m.Envelope)
	}
	return m.notification(again), f.d.gains(m)
}

// The state. The connector keeps each change of a delivery only once Claude has
// been written the whole message, and hands them all to the next backend. So a
// message is kept exactly when it was pushed.
const (
	routeKey = "route/" // + id: where an answer to that message belongs
	keptKey  = "kept/"  // + id: when it was pushed, and the message

	// provenKey says that the session reads its channel. It outweighs any
	// message still kept, such as one on its way when the session showed it.
	provenKey = "channel/proven"

	// givenKey lists the messages still kept that a tool has given back. The
	// session may have their ids from there, also when a backend is killed
	// before it hears that its answer was written.
	givenKey = "channel/given"
)

const (
	keptMost  = 20
	keptBytes = 256 << 10 // of the messages as JSON, together
	stampSize = 8

	// givenWait is how long the answer with a kept message may take. A call
	// that is cancelled never has one, and nobody says so.
	givenWait = 10 * time.Second

	routesMost = 200
	routeBytes = 128 << 10 // a topic may be as long as a message
)

// gains is what a pushed message adds to the state.
func (d *Delivery) gains(m message) []link.Change {
	d.mu.Lock()
	defer d.mu.Unlock()
	entries := d.s.Entries()
	changes := route(entries, m.Envelope)
	if d.proven() {
		for _, e := range entries {
			if strings.HasPrefix(e.Key, keptKey) {
				changes = append(changes, link.Change{Key: e.Key, Delete: true})
			}
		}
		return changes
	}
	value := binary.BigEndian.AppendUint64(nil, uint64(d.now().UnixMilli()))
	return append(changes, put(entries, keptKey, m.ID, append(value, encode(m)...), stampSize, keptMost, keptBytes)...)
}

func route(entries []link.Change, e protocol.Envelope) []link.Change {
	return put(entries, routeKey, e.ID, encode(busclient.RouteOf(e)), 0, routesMost, routeBytes)
}

// put adds an entry under a prefix, and removes the oldest there until it fits
// both bounds. Its first bytes, spare of them, are not counted. One that would
// not fit alone is left out, and removes nothing.
func put(entries []link.Change, prefix, id string, value []byte, spare, most, bytes int) []link.Change {
	size := func(c link.Change) int { return len(c.Value) - spare }
	add := link.Change{Key: prefix + id, Value: value}
	total := size(add)
	if total > bytes {
		return nil
	}
	var there, changes []link.Change
	for _, e := range entries {
		if strings.HasPrefix(e.Key, prefix) && e.Key != add.Key {
			there = append(there, e)
			total += size(e)
		}
	}
	for ; len(there) >= most || total > bytes; there = there[1:] {
		total -= size(there[0])
		changes = append(changes, link.Change{Key: there[0].Key, Delete: true})
	}
	return append(changes, add)
}

func (d *Delivery) proven() bool { _, ok := d.s.State(provenKey); return ok }

// kept are the entries of the kept messages, oldest first: none once the
// channel is proven.
func (d *Delivery) kept() []link.Change {
	if d.proven() {
		return nil
	}
	return slices.DeleteFunc(d.s.Entries(), func(e link.Change) bool { return !strings.HasPrefix(e.Key, keptKey) })
}

// Again gives back the oldest kept message, once, as the whole answer to the
// plain ab_consume that ctx belongs to. The inbox no longer holds it, so it is
// kept until the session has been written that answer: a call that is cancelled
// or cut costs nothing. False means that none is kept. The call can have no
// other backend.AfterAnswer.
func (d *Delivery) Again(ctx context.Context) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	there := slices.DeleteFunc(d.kept(), func(e link.Change) bool {
		since, ok := d.sent[e.Key]
		return ok && d.now().Sub(since) < givenWait
	})
	var at time.Time
	var m message
	for ok := false; !ok; {
		if len(there) == 0 {
			return "", false
		}
		if at, m, ok = keptAs(there[0].Value); !ok {
			d.s.Logf("state: %s cannot be read and is dropped", Label(there[0].Key))
			d.save(link.Change{Key: there[0].Key, Delete: true})
			there = there[1:]
		}
	}
	key := there[0].Key
	if !d.after(ctx, func(context.Context) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.save(link.Change{Key: key, Delete: true})
		delete(d.sent, key)
	}) && ctx.Err() != nil {
		return "", false
	}
	d.sent[key] = d.now()
	given := slices.DeleteFunc(d.given(), func(id string) bool {
		_, still := d.s.State(keptKey + id)
		return !still || id == m.ID
	})
	d.save(link.Change{Key: givenKey, Value: encode(append(given, m.ID))})
	more := ""
	if left := len(there) - 1; left > 0 {
		more = fmt.Sprintf(" %d more kept: call ab_consume again.", left)
	}
	return fmt.Sprintf("already pushed at %s, id %s; ignore it if you've seen it.%s\n%s",
		moment(at), Label(m.ID), more, Describe(m.Envelope)), true
}

func (d *Delivery) given() (ids []string) {
	v, _ := d.s.State(givenKey)
	_ = json.Unmarshal(v, &ids)
	return ids
}

// keptAs is when a kept message was pushed, and the message. Not ok is an entry
// that this release did not write: the state outlives the backend.
func keptAs(value []byte) (at time.Time, m message, ok bool) {
	if len(value) <= stampSize {
		return at, m, false
	}
	ok = json.Unmarshal(value[stampSize:], &m) == nil
	return time.UnixMilli(int64(binary.BigEndian.Uint64(value))), m, ok
}

// Answered is told the id a session answers, before anything is looked up or
// sent for it. A message that is still kept was pushed; if no tool has given it
// back, the session can have its id only from the channel. That proves the
// channel for as long as this session's state lives, and nothing is kept from
// then on. Any other id proves nothing.
func (d *Delivery) Answered(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	there := d.kept()
	if slices.Contains(d.given(), id) || !slices.ContainsFunc(there, func(e link.Change) bool { return e.Key == keptKey+id }) {
		return
	}
	d.save(link.Change{Key: provenKey, Value: []byte{1}})
	for _, e := range there {
		d.save(link.Change{Key: e.Key, Delete: true})
	}
}

// Remember keeps where an answer to a message belongs that a tool has taken.
func (d *Delivery) Remember(e protocol.Envelope) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range route(d.s.Entries(), e) {
		d.save(c)
	}
}

// Route is where an answer belongs to one of the last messages this session was
// pushed, or its tools took.
func (d *Delivery) Route(id string) (r busclient.Route, ok bool) {
	v, ok := d.s.State(routeKey + id)
	return r, ok && json.Unmarshal(v, &r) == nil
}

// save hands one change to the connector. What it cannot take leaves the
// session as it was: a message may then be shown twice, and none is lost.
func (d *Delivery) save(c link.Change) {
	if err := d.s.Save(c); err != nil {
		d.s.Logf("state: %v", err)
	}
}
