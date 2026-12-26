// Package backend is the one process per account and release behind every
// session's connector. It has no authority of its own: each session is proved by its own
// bus and served with its own token.
package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"github.com/parf/ai-agent-bus/internal/version"
)

// Client is one session's bus. Every call it makes uses that session's token,
// address and TLS pin, and nothing else.
type Client interface {
	// Who is the name the bus knows this token by. An error that wraps
	// ErrCredential means the bus refused the token; any other, that it did
	// not answer.
	Who(ctx context.Context) (string, error)
	// Take waits for the next inbox message, and first tells the bus that the
	// session has the message confirm names, if any: the bus keeps the last
	// message it handed over until a read names it, and hands it out again to
	// one that does not (docs/04-messaging.md#confirmed-hand-over). Once the
	// bus has handed one over it is returned, even if ctx ended meanwhile.
	// ErrCredential and ErrHeld have their own meaning; any other error is
	// tried again.
	Take(ctx context.Context, confirm string) (Taken, error)
	// Confirm tells the bus that the session has the message with this id, or
	// that it is given up, and takes nothing.
	Confirm(ctx context.Context, id string) error
	// Follow has this client take what the one of a connector that has ended had
	// still to bring.
	Follow(ended Client)
	Close()
}

// Taken is what one Take brought.
type Taken struct {
	Envelope []byte // or nil when none came
	Again    bool   // the bus handed it out before
	Kept     bool   // the bus keeps it until a confirm names it
	Heard    bool   // the bus has heard the confirm
	Owe      string // a message the client has dealt with itself, which the bus still keeps
}

var ErrCredential = errors.New("the bus refused this credential")

// Face is what one session is offered: its tools and how a message looks to
// its runtime. Its calls return soon after ctx ends: the session waits for them.
type Face interface {
	// Respond answers one JSON-RPC message, or returns nil for one that wants
	// no answer. Requests may be handled at the same time.
	Respond(ctx context.Context, message []byte) []byte
	// Render makes an inbox message into what the runtime is sent, with the
	// state that must survive this backend once it is delivered.
	// again says that the runtime may have been shown it already.
	Render(envelope []byte, again bool) (message []byte, changes []link.Change)
	// Notice makes a text for the session into a notification to its runtime.
	Notice(text string) []byte
}

type Options struct {
	Place link.Place
	// Open makes a session's client from what the session presented. It must
	// not fall back to any other address or credential.
	Open func(link.Attach) (Client, error)
	Face func(*Session) Face
	// Idle is how long the backend stays without a session.
	Idle time.Duration
	// HoldFor is how long a message that was taken but not confirmed waits for a
	// connector once its last one has ended, and keeps the backend alive: no inbox
	// takes it back.
	HoldFor time.Duration
	// StopWait is how long a planned stop waits for an attached session. The
	// whole stop takes half as long again at the most.
	StopWait time.Duration
	// ReadAfter is how long after its runtime's handshake a session gets its
	// first message.
	ReadAfter time.Duration
	// HeldRetry is how often, at the least, an inbox somebody else reads is
	// tried again.
	HeldRetry time.Duration
	// HeldGrace is how long that must last before it is believed.
	HeldGrace time.Duration
	Log       io.Writer

	endWait, readSure, moveWait, openWait time.Duration // the constants, unless a test says otherwise
}

// identity is a name on one bus, as that bus confirmed it for the token presented.
type identity struct{ bus, name string }

// holder is whom a message in hand belongs to: one connector, by the id it made
// for itself, under the name its bus confirms at each attach. The token proves
// the name and may change meanwhile. Only a later connector of the same session
// gets the message too (passOn), and nobody else under the same name: whether the
// first was shown it is unknown.
type holder struct {
	identity
	attachment string
}

// held is a message taken from an inbox whose delivery nobody has confirmed.
type held struct {
	envelope []byte
	id       string      // its message_id
	kept     bool        // the bus keeps it until a confirm names it
	by       link.Attach // the connector that it was last taken or kept for
	sent     bool        // to that connector, or to its launcher by an earlier one, as far as this backend knows
	again    bool        // to an earlier one, so it may have been shown
	mark     string      // what a delivered copy leaves in the session's state
	cut      time.Time   // when the last session it was for ended
}

type Backend struct {
	opts Options
	peer func(*net.UnixConn) (int, error)

	logMu sync.Mutex

	mu       sync.Mutex
	draining bool // a planned stop: no inbox is read any more
	stopping bool
	stopBy   time.Time // when a planned stop is over, whatever is open
	conns    int
	quiet    time.Time               // since when there is no connection
	sessions map[identity]*Session   // who reads each inbox
	beside   map[identity][]*Session // the other connectors of such a session (beside.go)
	moved    map[*Session]bool       // no longer of their name, and with calls still open (rename.go)
	owed     map[identity]string     // what the bus is to hear is done with (owed.go)
	held     map[holder]*held
	wake     chan struct{} // conns or held changed
	done     sync.WaitGroup
}

// cutWait is for the sessions cut off at the end of a planned stop to be torn down.
const cutWait = 500 * time.Millisecond

func New(o Options) *Backend {
	if o.Idle <= 0 {
		o.Idle = 60 * time.Second
	}
	if o.HoldFor <= 0 {
		o.HoldFor = time.Hour
	}
	if o.StopWait <= 0 {
		o.StopWait = 20 * time.Second
	}
	if o.ReadAfter <= 0 {
		o.ReadAfter = 2 * time.Second
	}
	if o.HeldRetry <= 0 {
		o.HeldRetry = 30 * time.Second
	}
	if o.HeldGrace <= 0 {
		o.HeldGrace = 2 * time.Second
	}
	if o.endWait <= 0 {
		o.endWait = endWait
	}
	if o.readSure <= 0 {
		o.readSure = readSure
	}
	if o.moveWait <= 0 {
		o.moveWait = moveWait
	}
	if o.openWait <= 0 {
		o.openWait = OpenWait
	}
	if o.Log == nil {
		o.Log = io.Discard
	}
	return &Backend{opts: o, peer: link.PeerUID, quiet: time.Now(),
		sessions: map[identity]*Session{}, beside: map[identity][]*Session{}, moved: map[*Session]bool{}, owed: map[identity]string{}, held: map[holder]*held{}, wake: make(chan struct{}, 1)}
}

// Run serves the listening socket this process was started with, until it has
// been idle or ctx ends, which is a planned stop.
func (b *Backend) Run(ctx context.Context) error {
	if err := harden(); err != nil {
		return err
	}
	f := os.NewFile(link.ListenerFD, "listener")
	if f == nil {
		return errors.New("no listening socket was handed over")
	}
	l, err := net.FileListener(f)
	f.Close()
	if err != nil {
		return err
	}
	ctx, release := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer release()
	ul, ok := l.(*net.UnixListener)
	if !ok {
		return errors.New("the socket handed over is not a Unix one")
	}
	return b.Serve(ctx, ul)
}

// Serve is Run with the listener given.
func (b *Backend) Serve(ctx context.Context, l *net.UnixListener) error {
	l.SetUnlinkOnClose(false)
	ours, err := os.Lstat(b.opts.Place.Socket())
	if err != nil {
		return err
	}
	b.logf("started: release %s, pid %d", version.String, os.Getpid())
	accepted := make(chan struct{})
	go func() {
		defer close(accepted)
		for {
			c, err := l.AcceptUnix()
			if err != nil {
				if errors.Is(err, net.ErrClosed) || errors.Is(err, os.ErrDeadlineExceeded) {
					return
				}
				b.logf("accept: %v", err)
				time.Sleep(50 * time.Millisecond)
				continue
			}
			b.enter()
			b.done.Add(1)
			go b.connection(c)
		}
	}()
	planned := b.wait(ctx)
	// Under the start lock nobody is between dialing in vain and starting the
	// next backend. A connection made before the socket goes is told to try
	// again, and finds the next one.
	for said := ""; ; {
		var lock *os.File
		// Without its socket nobody can dial it any more, so none is misled by
		// its going. The directory may be gone for good, or be the next backend's.
		cutOff := !planned && b.cutOff(ours)
		if !cutOff {
			within := link.LockWait
			if planned { // no longer than the stop itself may take
				b.mu.Lock()
				within = max(min(within, time.Until(b.stopBy)), cutWait/10)
				b.mu.Unlock()
			}
			var err error
			if lock, err = b.opts.Place.Lock(within); err != nil {
				if now := err.Error(); now != said {
					b.logf("leaving: %s", now)
					said = now
				}
				if !planned {
					time.Sleep(time.Second)
					planned = b.wait(ctx)
					continue
				}
			}
		}
		b.mu.Lock()
		if !planned && b.busy() {
			b.mu.Unlock()
			if lock != nil {
				lock.Close()
			}
			planned = b.wait(ctx)
			continue
		}
		b.stopping = true
		sessions := make([]*Session, 0, len(b.sessions))
		for _, s := range b.sessions {
			sessions = append(sessions, s)
		}
		for _, beside := range b.beside {
			sessions = append(sessions, beside...)
		}
		for s := range b.moved {
			sessions = append(sessions, s)
		}
		b.mu.Unlock()
		if cutOff {
			b.logf("leaving: its socket is no longer in %s", b.opts.Place.Dir)
		} else if now, err := os.Lstat(b.opts.Place.Socket()); err == nil && os.SameFile(ours, now) {
			os.Remove(b.opts.Place.Socket())
		}
		_ = l.SetDeadline(time.Now().Add(20 * time.Millisecond)) // for what is queued already
		<-accepted
		l.Close()
		if lock != nil {
			lock.Close()
		}
		b.leave(sessions)
		return nil
	}
}

// cutOff says whether this backend's socket is certainly not where connectors
// look for it: it is gone, or another one is in its place.
func (b *Backend) cutOff(ours fs.FileInfo) bool {
	now, err := os.Lstat(b.opts.Place.Socket())
	return errors.Is(err, fs.ErrNotExist) || err == nil && !os.SameFile(ours, now)
}

// busy says whether there is a reason to stay. The caller holds b.mu.
func (b *Backend) busy() bool {
	if b.conns > 0 || time.Since(b.quiet) < b.opts.Idle {
		return true
	}
	return len(b.held) > 0
}

// expire gives up messages whose connector did not come back in time. The
// caller holds b.mu.
func (b *Backend) expire() {
	for to, h := range b.held {
		if !b.attached(to) && time.Since(h.cut) >= b.opts.HoldFor {
			b.lose(to, false)
		}
	}
}

// attached says whether a message's own connector is there. The caller holds b.mu.
func (b *Backend) attached(to holder) bool {
	s := b.sessions[to.identity]
	return s != nil && s.holder() == to
}

// lose gives up a message in hand, and logs which one it is and nothing of what it
// says. The bus still keeps it then, and hands it to the next read of that name. Where
// nobody may be shown it again, over is true: the bus hears that it is done with. The
// caller holds b.mu.
func (b *Backend) lose(to holder, over bool) {
	var e struct {
		ID   string `json:"message_id"`
		From string `json:"from"`
	}
	h := b.held[to]
	_ = json.Unmarshal(h.envelope, &e)
	delete(b.held, to)
	what := "it is lost"
	if h.kept && over {
		b.owe(to.identity, h.id)
	} else if h.kept {
		what = "the bus hands it out again"
	}
	b.logf("a message for %s was taken and never confirmed; %s: %.100q from %.200q", to.name, what, e.ID, e.From)
}

// wait returns when the backend is idle, or true once a planned stop was asked
// for and no message is in hand any more.
func (b *Backend) wait(ctx context.Context) bool {
	tick := time.NewTicker(min(b.opts.Idle/4+time.Millisecond, time.Second))
	defer tick.Stop()
	for {
		if ctx.Err() != nil {
			b.drain()
			return true
		}
		b.mu.Lock()
		b.expire()
		busy := b.busy()
		b.mu.Unlock()
		if !busy {
			return false
		}
		select {
		case <-ctx.Done():
		case <-b.wake:
		case <-tick.C:
		}
	}
}

// drain is the first part of a planned stop. No inbox is read any more, but
// everything else goes on, and sessions still attach, until each message in
// hand is confirmed. A session has StopWait to confirm its message, and from
// the moment it is cut off half of that to come back for it, however late the
// cut shows.
func (b *Backend) drain() {
	began := time.Now()
	b.mu.Lock()
	b.draining = true
	b.stopBy = began.Add(b.opts.StopWait * 3 / 2)
	for _, s := range b.sessions {
		s.enough()
	}
	b.mu.Unlock()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for b.inHand(began) {
		select {
		case <-b.wake:
		case <-tick.C:
		}
	}
}

// inHand says whether a stop that began then still waits for a message.
func (b *Backend) inHand(began time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	// A session cut off again and again does not hold the stop for ever.
	if now.After(b.stopBy) {
		return false
	}
	for to, h := range b.held {
		from, most := began, b.opts.StopWait
		if !b.attached(to) {
			if most /= 2; h.cut.After(began) {
				from = h.cut
			}
		}
		if now.Sub(from) < most {
			return true
		}
	}
	for _, s := range b.sessions {
		if s.reading && now.Sub(began) < b.opts.StopWait {
			return true
		}
	}
	return false
}

// leave ends every session as a planned stop does, in what is left of its time,
// and says what could not be finished.
func (b *Backend) leave(sessions []*Session) {
	b.mu.Lock()
	if b.stopBy.IsZero() { // it was idle: only a connection just made is left
		b.stopBy = time.Now().Add(b.opts.StopWait)
	}
	by := b.stopBy
	b.mu.Unlock()
	ctx, cancel := context.WithDeadline(context.Background(), by)
	defer cancel()
	for _, s := range sessions {
		go s.stop(ctx)
	}
	done := make(chan struct{})
	go func() { b.done.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Until(by) + cutWait):
		b.logf("a connection's work did not end in time")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for to := range b.held {
		b.lose(to, false)
	}
	b.logf("left")
}

func (b *Backend) enter() {
	b.mu.Lock()
	b.conns++
	b.mu.Unlock()
}

func (b *Backend) exit() {
	b.mu.Lock()
	if b.conns--; b.conns == 0 {
		b.quiet = time.Now()
	}
	b.mu.Unlock()
	b.poke()
}

func (b *Backend) poke() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// logf writes one line. A session's own lines go through Session.logf, which
// knows what must not be in them.
func (b *Backend) logf(format string, args ...any) {
	b.logMu.Lock()
	defer b.logMu.Unlock()
	fmt.Fprintf(b.opts.Log, "%s %s\n", time.Now().Format(time.RFC3339), strings.ReplaceAll(fmt.Sprintf(format, args...), "\n", " "))
}
