package backend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/parf/ai-agent-bus/internal/egress"
	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"github.com/parf/ai-agent-bus/internal/version"
)

const (
	attachWait = 10 * time.Second       // for a connector to present itself, and for its bus to answer
	inFlight   = 64                     // requests one session may have open; the next is refused
	goneWait   = 200 * time.Millisecond // for news of a cut connection
	endWait    = 10 * time.Second       // for a cut session's work to end
	heldFirst  = 250 * time.Millisecond // before an inbox somebody else reads is tried again
	// readSure is well past the slowest answer of a bus that refuses a read:
	// one that lasts longer was not refused.
	readSure   = 10 * time.Second
	retryFirst = time.Second
	retryMost  = 30 * time.Second

	// deliveredKey holds the mark of the last message this session's runtime
	// was written. It is in the state from the start and never changes size,
	// so the block always has room for it.
	deliveredKey = "link/delivered"
	nothing      = "none" // its mark until then
	markSize     = 48
)

// Session is one attached connector.
type Session struct {
	b      *Backend
	id     identity
	attach link.Attach
	conn   *link.Conn
	client Client
	face   Face

	ctx    context.Context // ends with the attachment
	cancel context.CancelCauseFunc
	taking context.Context // ends when no new inbox message may be taken
	enough context.CancelFunc

	ready   chan struct{} // the runtime has finished its handshake
	isReady sync.Once
	quiet   chan struct{} // the connector sends no more messages, except to cancel a request
	isQuiet sync.Once
	told    sync.Once // that it is stopping
	parted  sync.Once // that all in hand is done

	forkOnce  sync.Once
	forked    bool
	elsewhere atomic.Bool // somebody else reads its inbox
	followed  atomic.Bool // it is replaced by a connector of its own session
	reading   bool        // its inbox is being read; under b.mu
	left      bool        // it is torn down; under b.mu
	parting   bool        // it is leaving its name with all of its session (part); under b.mu

	work    sync.WaitGroup // requests being answered, and the inbox loop
	slots   chan struct{}
	turn    chan struct{} // it is the one that reads its session's inbox (beside.go)
	unread  chan struct{} // the inbox loop has ended
	greeted chan struct{} // Attached is sent; nothing may come before it
	read    chan struct{} // the reader has returned
	ended   chan struct{} // torn down
	gone    func() bool   // its connector has hung up

	stateMu sync.Mutex // orders what is sent as state with what is kept of it
	state   link.Block
	next    atomic.Pointer[Session] // has this one's state and its place since a rename; set under stateMu
	leaving chan struct{}           // closed when parting is set
	moved   chan struct{}           // closed when next has them

	seqs      atomic.Uint64 // deliveries, and answers to confirm, so far
	awaiting  atomic.Uint64 // the delivery sent and not confirmed, or 0
	confirmed chan struct{}
	answersMu sync.Mutex
	answers   map[uint64]chan bool // answers sent and not confirmed
	dropped   map[uint64]bool      // answers whose request was cancelled before a confirm
	asks      map[string]*followUp // requests being answered, by id
}

// refusal ends a session with something to say to its connector.
type refusal struct{ link.Refused }

func (r refusal) Error() string { return r.Text }

func refuse(code link.Code, format string, args ...any) error {
	return refusal{link.Refused{Code: code, Text: fmt.Sprintf(format, args...)}}
}

var errDetached = errors.New("detached")

// connection serves one connection from accept to close. Whatever goes wrong
// here ends this connection and no other.
func (b *Backend) connection(c *net.UnixConn) {
	defer b.done.Done()
	defer b.exit()
	defer c.Close()
	if uid, err := b.peer(c); err != nil || uid != os.Geteuid() {
		b.logf("a connection from another account was closed")
		return
	}
	conn := link.New(c, link.Backend)
	s, err := b.admit(c, conn)
	if err == nil {
		err = s.serve()
		defer s.tearDown(c)
	}
	var r refusal
	switch {
	case errors.As(err, &r):
		if s != nil {
			r.Text = s.clean(r.Text)
		}
		_ = c.SetWriteDeadline(time.Now().Add(time.Second))
		_ = conn.Refused(r.Refused)
		b.logf("session refused or detached: %s: %s", r.Code, r.Text)
	case err != nil && s != nil && !errors.Is(err, errDetached):
		s.logf("detached: %v", err)
	case s != nil:
		s.logf("detached")
	}
}

// admit proves a connector's session, or refuses it. The session returned with
// an error serves only to keep its credentials out of the text.
func (b *Backend) admit(c *net.UnixConn, conn *link.Conn) (s *Session, err error) {
	defer func() { // in Open, Who or Close
		if r := recover(); r != nil {
			if s != nil {
				s.logf("%s", fault(r))
			}
			err = refuse(link.CodeFault, "the backend failed while it attached this session; attach again")
		}
	}()
	_ = c.SetReadDeadline(time.Now().Add(attachWait))
	p, err := conn.Next()
	if err != nil || p.Type != link.TypeAttach {
		return nil, refuse(link.CodeFault, "the connection did not begin with an attach")
	}
	a, err := link.DecodeAttach(p)
	if err != nil {
		return nil, refuse(link.CodeFault, "%v", err)
	}
	if a.Level != link.Level {
		return nil, refusal{link.LevelRefusal(a.Level)}
	}
	s = &Session{b: b, attach: a, conn: conn, gone: func() bool { return hungUp(c) }, ready: make(chan struct{}), quiet: make(chan struct{}),
		greeted: make(chan struct{}), turn: make(chan struct{}), unread: make(chan struct{}), read: make(chan struct{}), slots: make(chan struct{}, inFlight),
		moved: make(chan struct{}), leaving: make(chan struct{}), ended: make(chan struct{}), confirmed: make(chan struct{}, 1), answers: map[uint64]chan bool{},
		dropped: map[uint64]bool{}, asks: map[string]*followUp{}}
	if a.Attachment == "" || len(a.Attachment) > 128 {
		return nil, refuse(link.CodeFault, "an attach without its connector's id")
	}
	if a.Addr == "" { // the connector finds it, in the session's environment
		return s, refuse(link.CodeProof, "a session names its own bus")
	}
	if a.Name == "" || a.Token.Reveal() == "" {
		return s, refuse(link.CodeProof, "a session presents its own name and token")
	}
	for _, dir := range []string{a.Dir, a.BigfileDir} {
		if dir != "" && !filepath.IsAbs(dir) {
			return s, refuse(link.CodeFault, "a session's directories are absolute paths")
		}
	}
	client, err := b.opts.Open(a)
	if err != nil {
		return s, refuse(link.CodeBus, "this session's bus client did not open: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), attachWait)
	defer cancel()
	who, err := client.Who(ctx)
	switch {
	case errors.Is(err, ErrCredential):
		err = refuse(link.CodeProof, "%s's bus refused its token", a.Name)
	case err != nil:
		err = refuse(link.CodeBus, "%s's bus did not answer: %v", a.Name, err)
	case who != a.Name:
		err = refuse(link.CodeProof, "the token presented is not %s's", a.Name)
	default:
		s.id, s.client = identity{a.Addr, who}, client
		err = b.enrol(s)
	}
	if err != nil {
		client.Close()
		return s, err
	}
	_ = c.SetReadDeadline(time.Time{})
	return s, nil
}

// enrol makes s the one attachment of its identity, or puts it beside the others of
// its session.
func (b *Backend) enrol(s *Session) error {
	for {
		b.mu.Lock()
		if b.stopping {
			b.mu.Unlock()
			return refuse(link.CodeStopping, "this backend is leaving; attach again")
		}
		all := b.all(s.id)
		own := slices.IndexFunc(all, func(o *Session) bool { return o.attach.Attachment == s.attach.Attachment })
		if len(all) == 0 || own < 0 && standsBeside(all[0].attach, s.attach) {
			s.ctx, s.cancel = context.WithCancelCause(context.Background())
			s.taking, s.enough = context.WithCancel(s.ctx)
			var err error
			if len(all) == 0 {
				b.reads(s)
			} else {
				err = b.join(s)
			}
			b.mu.Unlock()
			return err
		}
		b.mu.Unlock()
		old := all[max(own, 0)]
		if old.endsIn(goneWait) { // a connector that has just gone does not hold its name
			continue
		}
		if s.gone() { // it hung up meanwhile, so it takes nobody's place
			return errDetached
		}
		// The same connector on a new connection has given up its old one. Any
		// other is asked for at its socket: its reader may be busy, and has
		// then not seen the end. Only its work has to end in either case, and
		// neither makes a fork of the newcomer.
		if old.attach.Attachment == s.attach.Attachment || old.ctx.Err() != nil || old.gone() {
			old.cancel(errDetached)
			if old.endsIn(b.opts.endWait) {
				continue
			}
			return refuse(link.CodeInUse, "%s's last session is still ending", s.id.name)
		}
		if err := s.fork(context.Background()); err != nil {
			return err
		}
		if old.ctx.Err() != nil || old.gone() { // while the launcher was asked
			continue
		}
		if mayBeFork(s.attach) { // it may have inherited TakeOver, and never evicts its parent
			return refuse(link.CodeForkFailed, "%s is its parent's, and its launcher made this fork no name of its own", s.id.name)
		}
		if !s.attach.TakeOver {
			return refuse(link.CodeInUse, "%s is attached already", s.id.name)
		}
		if s.gone() {
			return errDetached
		}
		if sameSession(old.attach, s.attach) { // as after /mcp with one that hangs
			old.followed.Store(true)
		}
		all = b.part(old)
		for _, o := range all {
			o.cancel(refuse(link.CodeReplaced, "another connector took %s over", s.id.name))
		}
		for end := time.Now().Add(b.opts.endWait); len(all) > 0; all = all[1:] {
			if !all[0].endsIn(time.Until(end)) {
				return refuse(link.CodeInUse, "%s's last session is still ending", s.id.name)
			}
		}
	}
}

// endsIn says whether the session is torn down within d.
func (s *Session) endsIn(d time.Duration) bool {
	select {
	case <-s.ended:
		return true
	case <-time.After(d):
		return false
	}
}

// tearDown returns when nothing of the session runs any more. The connection
// goes first: a write to a connector that has stopped reading ends with it.
func (s *Session) tearDown(c *net.UnixConn) {
	s.cancel(errDetached)
	if s.gone() { // nothing more is written there, but its last confirm may be unread
		select {
		case <-s.read:
		case <-time.After(goneWait):
		}
	}
	c.Close()
	<-s.read
	s.work.Wait()
	var why refusal
	replaced := errors.As(context.Cause(s.ctx), &why) && why.Code == link.CodeReplaced
	select {
	case <-s.confirmed: // as the session ended
		if h := s.b.waiting(s.holder()); h != nil {
			s.has(h)
		}
	default:
	}
	s.b.mu.Lock()
	s.left = true
	moved := s.b.moved[s]
	delete(s.b.moved, s)
	if h := s.b.held[s.holder()]; h != nil && !moved { // else it is another session's by now
		if h.cut = time.Now(); replaced && !s.followed.Load() { // it does not come back for it
			s.b.lose(s.holder(), true)
		} else if s.attach.ControlAddr != "" {
			go s.b.watch(s.holder(), h, s.attach)
		}
	}
	s.b.leaves(s)
	s.b.mu.Unlock()
	func() {
		defer func() {
			if r := recover(); r != nil {
				s.logf("%s", fault(r))
			}
		}()
		s.settle()
		s.client.Close()
	}()
	close(s.ended)
}

// serve accepts the session and runs it until it ends.
func (s *Session) serve() error {
	err := s.conn.Attached(link.Attached{Level: link.Level, Version: version.String})
	close(s.greeted)
	if err != nil {
		close(s.read)
		return err
	}
	s.logf("attached")
	read := make(chan error, 1)
	go func() {
		defer close(s.read)
		defer s.guard()
		read <- s.listen()
	}()
	select {
	case err := <-read:
		return err
	case <-s.ctx.Done():
		return context.Cause(s.ctx)
	}
}

// guard turns a panic in one session's work into the end of that session.
func (s *Session) guard() {
	if r := recover(); r != nil {
		s.logf("%s", fault(r))
		s.cancel(refuse(link.CodeFault, "the backend failed in this session's work; attach again"))
	}
}

// fault says what a recovered panic was and where. Its value may hold a
// message or a credential, so it is not shown. Call it where it was recovered.
func fault(r any) string {
	pcs := make([]uintptr, 64)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(1, pcs)])
	where, panicked := "an unknown place", false
	for {
		f, more := frames.Next()
		if f.Function == "runtime.gopanic" {
			panicked = true
		} else if panicked && !strings.HasPrefix(f.Function, "runtime.") {
			where = fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line)
			break
		}
		if !more {
			break
		}
	}
	return fmt.Sprintf("fault: a panic of type %T at %s", r, where)
}

// listen is the connector's side of the session, in order.
func (s *Session) listen() error {
	restored := false
	for {
		p, err := s.conn.Next()
		if err != nil {
			return readFault(err)
		}
		if !restored && p.Type != link.TypeState && p.Type != link.TypeRestored && p.Type != link.TypeDetach {
			return refuse(link.CodeFault, "%s came before the state was restored", p.Type)
		}
		switch p.Type {
		case link.TypeAttach:
			return refuse(link.CodeFault, "a second attach")
		case link.TypeState:
			c, err := s.conn.Change(p)
			if err == nil && restored {
				err = fmt.Errorf("%w: a change after the state was restored", link.ErrProtocol)
			}
			if err == nil {
				err = s.state.Apply(c)
			}
			if err != nil {
				return readFault(err)
			}
		case link.TypeRestored:
			if restored {
				return refuse(link.CodeFault, "the state was restored twice")
			}
			restored = true
			if err := s.restored(); err != nil {
				return err
			}
		case link.TypeMessage:
			m, err := s.conn.Collect(p, link.MaxMessage)
			if err != nil {
				return readFault(err)
			}
			if err := s.message(m); err != nil {
				return err
			}
		case link.TypeConfirm:
			c, err := link.Decode[link.Confirm](p)
			if err != nil {
				return readFault(err)
			}
			if s.answerConfirmed(c.Seq) {
				continue
			}
			if c.Seq == 0 || !s.awaiting.CompareAndSwap(c.Seq, 0) {
				return refuse(link.CodeFault, "a confirm of %d, which is not in hand", c.Seq)
			}
			s.confirmed <- struct{}{}
		case link.TypeQuiet:
			s.isQuiet.Do(func() { close(s.quiet) })
		case link.TypeDetach:
			return errDetached
		}
	}
}

func readFault(err error) error {
	if errors.Is(err, link.ErrProtocol) || errors.Is(err, link.ErrTooLarge) || errors.Is(err, link.ErrState) {
		return refuse(link.CodeFault, "%v", err)
	}
	return err
}

// restored begins the session's work: its state is known, so its face can use it.
func (s *Session) restored() error {
	if _, ok := s.state.Get(deliveredKey); !ok {
		if err := s.save(link.Change{Key: deliveredKey, Value: mark(nothing)}); err != nil {
			return err
		}
	}
	if err := s.succeed(); err != nil {
		return err
	}
	s.face = s.b.opts.Face(s)
	s.work.Add(1)
	go func() {
		defer s.work.Done()
		defer close(s.unread)
		defer s.guard()
		s.inbox()
	}()
	return nil
}

func mark(text string) []byte { return []byte(fmt.Sprintf("%-*s", markSize, text)) }

// written says whether this connector was ever written a message, by any backend.
func (s *Session) written() bool {
	v, _ := s.own(deliveredKey)
	return string(v) != string(mark(nothing))
}

// markOf is what a delivered message leaves in its session's state. It is the
// message's own, so a later backend that is handed it again by the bus knows it
// (docs/04-messaging.md#confirmed-hand-over).
func markOf(id identity, message string) string {
	sum := sha256.Sum256([]byte(id.bus + "\x00" + id.name + "\x00" + message))
	return string(mark(hex.EncodeToString(sum[:])[:markSize]))
}

// message hands one JSON-RPC message to the face. Requests run beside each
// other; everything else, and the handshake, keeps its order.
func (s *Session) message(m []byte) error {
	var head struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(m, &head) != nil {
		return refuse(link.CodeFault, "a message is not one JSON-RPC object")
	}
	cancels := head.ID == nil && head.Method == "notifications/cancelled"
	select {
	case <-s.quiet:
		if !cancels { // what is still open may be cancelled, so that a stop need not wait for it
			return refuse(link.CodeFault, "a message after quiet")
		}
	default:
	}
	if cancels {
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(head.Params, &p) == nil {
			s.cancelled(p.RequestID)
		}
	}
	after := &followUp{}
	answer := func(ctx context.Context) error {
		out := s.face.Respond(ctx, m)
		if out == nil {
			return nil
		}
		if head.ID == nil {
			return s.Notify(out)
		}
		if err := s.answer(head.ID, out, after); !errors.Is(err, link.ErrTooLarge) {
			return err
		}
		return s.sorry(head.ID, fmt.Sprintf("the answer is over %d bytes", link.MaxMessage))
	}
	if head.ID == nil || head.Method == "" || head.Method == "initialize" {
		err := answer(s.ctx)
		if head.Method == "notifications/initialized" {
			s.isReady.Do(func() { close(s.ready) })
		}
		return err
	}
	select {
	case s.slots <- struct{}{}:
	default: // the reader never waits here: it has the end of the connection to see
		return s.sorry(head.ID, fmt.Sprintf("%d requests are open already; try again when one has ended", inFlight))
	}
	done := s.asked(head.ID, after)
	s.work.Add(1)
	go func() {
		defer func() { done(); <-s.slots; s.work.Done() }()
		defer s.guard()
		if err := answer(context.WithValue(s.ctx, followKey{}, after)); err != nil {
			s.cancel(err)
		}
	}()
	return nil
}

// sorry answers a request with an error.
func (s *Session) sorry(id json.RawMessage, text string) error {
	out, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32603, "message": text}})
	if err != nil {
		return err
	}
	return s.conn.Answer(id, out)
}

// inbox delivers messages one at a time. Nothing is taken before the runtime
// can show it, and nothing more is taken until the last one is confirmed.
func (s *Session) inbox() {
	select {
	case <-s.turn:
	case <-s.taking.Done():
		if !s.hadTurn() { // else there may be a message in hand, for which a planned stop waits
			return
		}
	}
	h := s.b.waiting(s.holder())
	enough := s.taking.Done()
	if h != nil { // a planned stop waits for this one
		enough = s.ctx.Done()
	}
	select {
	case <-s.ready:
	case <-enough:
		return
	}
	// The runtime listens for messages only a moment after it says that it is
	// ready, and drops without a word what comes before.
	select {
	case <-time.After(s.b.opts.ReadAfter):
	case <-enough:
		return
	}
	if h != nil {
		// Taken for this session by an earlier attachment and never confirmed.
		// Its mark in the restored state means the runtime was written it.
		if v, _ := s.own(deliveredKey); string(v) == h.mark {
			s.has(h)
		} else if !s.deliver(h) {
			return
		}
	}
	pause := retryFirst
	var heldSince time.Time
	for s.b.mayRead(s) {
		ours, began := time.AfterFunc(s.b.opts.readSure, s.NameFree), time.Now()
		owed := s.b.owing(s.id)
		taken, err := s.client.Take(s.taking, owed)
		ours.Stop()
		if taken.Heard {
			s.b.paid(s.id, owed)
		}
		if taken.Owe != "" {
			s.b.mu.Lock()
			s.b.owe(s.id, taken.Owe)
			s.b.mu.Unlock()
		}
		// What the bus hands out again after this connector was written the one before it
		// was for this connector, and never written.
		envelope, again := taken.Envelope, taken.Again && !s.written()
		if !errors.Is(err, ErrHeld) || time.Since(began) >= s.b.opts.readSure {
			heldSince = time.Time{}
		}
		h := s.b.hold(s, envelope, again, taken.Kept)
		if err == nil {
			s.NameFree()
		}
		if h != nil {
			// Handed out again by the bus, after an earlier backend took it and
			// ended without a word, or after a restart of the bus that does not
			// say so: its mark says whether the runtime has it.
			if v, _ := s.own(deliveredKey); string(v) == h.mark {
				s.has(h)
				continue
			}
			if !s.deliver(h) {
				return
			}
			pause = retryFirst
			continue
		}
		if err == nil || s.taking.Err() != nil {
			continue
		}
		if errors.Is(err, ErrCredential) {
			s.cancel(refuse(link.CodeProof, "%s's bus no longer accepts its token", s.id.name))
			return
		}
		if errors.Is(err, ErrHeld) {
			// The bus may still be ending the read of this session's own last
			// attachment, so it is asked again before this is believed.
			if heldSince.IsZero() {
				heldSince, pause = time.Now(), heldFirst
			}
			if left := s.b.opts.HeldGrace - time.Since(heldSince); left > 0 {
				pause = min(pause, left)
			} else if s.NameHeld() {
				return
			}
			pause = min(pause, s.b.opts.HeldRetry)
		}
		s.logf("inbox: %v; again in %s", err, pause)
		select {
		case <-time.After(pause):
		case <-s.taking.Done():
		}
		pause = min(2*pause, retryMost)
	}
}

// deliver sends a held message and waits until the connector has written it.
// Until then it stays held, for whichever attachment comes next.
func (s *Session) deliver(h *held) bool {
	message, changes, ok := s.render(h.envelope, h.again)
	if !ok { // it would fail the same way for every attachment to come
		s.has(h)
		return true
	}
	s.b.mu.Lock()
	h.sent = true
	s.b.mu.Unlock()
	seq := s.seqs.Add(1)
	s.awaiting.Store(seq)
	err := s.send(seq, h, changes, message)
	if errors.Is(err, link.ErrState) {
		s.logf("a message goes without its state: %v", err)
		err = s.send(seq, h, nil, message)
	}
	if err != nil {
		s.cancel(err)
		return false
	}
	select {
	case <-s.confirmed:
		s.has(h)
		return true
	case <-s.ctx.Done(): // tearDown looks for a confirm once more
		return false
	}
}

// has ends a message in hand: the session has it, or nobody is to be shown it.
// The bus hears so with the name's next read (owed.go).
func (s *Session) has(h *held) {
	s.b.mu.Lock()
	if h.kept {
		s.b.owe(s.id, h.id)
	}
	delete(s.b.held, s.holder())
	s.b.mu.Unlock()
	s.b.poke()
}

// render keeps a message its face fails on from ending session after session.
func (s *Session) render(envelope []byte, again bool) (message []byte, changes []link.Change, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			s.logf("%s", fault(r))
			s.drop(envelope, "showing it failed")
		}
	}()
	message, changes = s.face.Render(envelope, again)
	if len(message) > link.MaxMessage {
		s.drop(envelope, fmt.Sprintf("it is over %d bytes", link.MaxMessage))
		return nil, nil, false
	}
	return message, changes, true
}

// drop says that a message will never be shown, and which one.
func (s *Session) drop(envelope []byte, why string) {
	var e struct {
		ID   string `json:"message_id"`
		From string `json:"from"`
	}
	_ = json.Unmarshal(envelope, &e)
	text := s.clean(fmt.Sprintf("message %.200s from %.200s could not be shown and is dropped: %s", e.ID, e.From, why))
	s.logf("%s", text)
	s.tell(text)
}

// tell gives the session's runtime a notice, best effort.
func (s *Session) tell(text string) {
	if len(text) > 4096 {
		text = text[:4096]
	}
	if n := s.face.Notice(text); n != nil {
		if err := s.Notify(n); err != nil {
			s.logf("notice: %v", err)
		}
	}
}

// hungUp says whether the other end of c has closed it, also behind bytes that
// nobody has read yet. It reads nothing.
func hungUp(c *net.UnixConn) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return true
	}
	gone := false
	if err := raw.Control(func(fd uintptr) {
		p := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		if _, err := unix.Poll(p, 0); err == nil && p[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0 {
			gone = true
			return
		}
		var b [1]byte
		n, _, err := syscall.Recvfrom(int(fd), b[:], syscall.MSG_PEEK|syscall.MSG_DONTWAIT)
		gone = err == nil && n == 0 || err != nil && err != syscall.EAGAIN && err != syscall.EINTR
	}); err != nil {
		return true
	}
	return gone
}

func (s *Session) send(seq uint64, h *held, changes []link.Change, message []byte) error {
	if err := s.allowed(changes); err != nil {
		return err
	}
	changes = append(changes[:len(changes):len(changes)], link.Change{Key: deliveredKey, Value: []byte(h.mark)})
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if err := s.state.Apply(changes...); err != nil {
		return err
	}
	return s.conn.Deliver(seq, changes, message)
}

// allowed keeps credentials, and this package's own entries, out of what the
// connector stores.
func (s *Session) allowed(changes []link.Change) error {
	for _, c := range changes {
		if strings.HasPrefix(c.Key, "link/") {
			return fmt.Errorf("%w: %s is reserved", link.ErrState, c.Key)
		}
		if text := string(c.Value); s.bare(c.Key) != c.Key || s.bare(text) != text {
			return fmt.Errorf("%w: a credential is never part of it", link.ErrState)
		}
	}
	return nil
}

func (s *Session) save(c link.Change) error {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if next := s.next.Load(); next != nil {
		return next.save(c)
	}
	if err := s.state.Apply(c); err != nil {
		return err
	}
	return s.conn.State(c)
}

// What a face may use of its session.

// Attach is what the session presented, now proved.
func (s *Session) Attach() link.Attach { return s.attach }

// Client is the session's own bus.
func (s *Session) Client() Client { return s.client }

// Save hands one state change to the connector at once, so that it survives
// this backend however that ends.
func (s *Session) Save(c link.Change) error {
	if err := s.allowed([]link.Change{c}); err != nil {
		return err
	}
	return s.save(c)
}

// State is one entry of the session's state: this connector's, or else that of the one
// that reads the inbox, where the messages pushed to the session left theirs.
func (s *Session) State(key string) ([]byte, bool) {
	s = s.latest()
	if v, ok := s.own(key); ok {
		return v, true
	}
	return s.reader().own(key)
}

func (s *Session) own(key string) ([]byte, bool) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.state.Get(key)
}

// Entries is the session's state, oldest first.
func (s *Session) Entries() []link.Change {
	s = s.latest()
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.state.Entries()
}

// Notify sends the runtime a notification nobody has to confirm, of at most
// link.MaxPiece bytes. An inbox message never goes this way.
func (s *Session) Notify(message []byte) error { return s.conn.Message(message) }

// Logf writes a line about this session, without its credentials.
func (s *Session) Logf(format string, args ...any) { s.logf(format, args...) }

func (s *Session) logf(format string, args ...any) {
	s.b.logf("%s: %s", s.attach.Name, s.clean(fmt.Sprintf(format, args...)))
}

// clean takes the session's credentials, and the id that a message in hand
// goes by, out of a text.
func (s *Session) clean(text string) string {
	text = s.bare(text)
	if route, err := egress.Parse(s.attach.Route.Reveal()); err == nil {
		for _, v := range route.Secrets() {
			text = strings.ReplaceAll(text, v, s.attach.Route.String())
		}
	}
	return text
}

// bare takes out only what the session proves itself with. A proxy's login can be words
// that a message has too.
func (s *Session) bare(text string) string {
	for _, secret := range []link.Secret{s.attach.Token, s.attach.Control, s.attach.ResetProof, link.NewSecret(s.attach.Attachment)} {
		if v := secret.Reveal(); v != "" {
			text = strings.ReplaceAll(text, v, secret.String())
		}
	}
	return text
}

// stop ends the session as planned: no new inbox message, everything in hand
// finished, then Bye. Past ctx it is cut off, as a crash would.
func (s *Session) stop(ctx context.Context) {
	defer s.cancel(errDetached)
	defer context.AfterFunc(ctx, func() { s.cancel(errDetached) })()
	s.enough()
	select {
	case <-s.greeted:
	case <-s.ctx.Done():
		return
	}
	var err error
	s.told.Do(func() { err = s.conn.Signal(link.TypeStopping) })
	if err != nil {
		return
	}
	finished := make(chan struct{})
	go func() {
		select {
		case <-s.quiet:
		case <-s.ctx.Done():
			return
		}
		s.work.Wait()
		close(finished)
	}()
	select {
	case <-finished:
		s.parted.Do(func() { _ = s.conn.Signal(link.TypeBye) })
	case <-ctx.Done():
		s.logf("the planned stop did not finish in time")
	case <-s.ctx.Done():
	}
}

func (s *Session) holder() holder {
	return holder{s.id, s.attach.Attachment}
}

// mayRead says whether a session may read its inbox now, and notes that it does.
func (b *Backend) mayRead(s *Session) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	s.reading = s.taking.Err() == nil
	return s.reading
}

// hold ends a read, and keeps the message it brought, if any, from then on. again is
// one that an earlier connector may have been written, whichever backend that had.
func (b *Backend) hold(s *Session, envelope []byte, again, kept bool) *held {
	var e struct {
		ID string `json:"message_id"`
	}
	_ = json.Unmarshal(envelope, &e)
	over := kept && b.isOver(s, e.ID)
	b.mu.Lock()
	defer b.mu.Unlock()
	s.reading = false
	if envelope == nil {
		return nil
	}
	if to, other := b.elsewhere(s, e.ID); kept && other != nil {
		if !over { // that one alone may be shown it (passOn), and the bus need not keep it any more
			b.owe(s.id, e.ID)
			other.kept = false
			return nil
		}
		delete(b.held, to)
		again = other.again || other.sent
	}
	h := &held{envelope: envelope, id: e.ID, by: s.attach, mark: markOf(s.id, e.ID), again: again, kept: kept}
	b.held[s.holder()] = h
	return h
}

func (b *Backend) waiting(to holder) *held {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.held[to]
}

func (b *Backend) release(to holder) {
	b.mu.Lock()
	delete(b.held, to)
	b.mu.Unlock()
	b.poke()
}
