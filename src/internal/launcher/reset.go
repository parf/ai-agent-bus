package launcher

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"
	"unicode"
)

// A reset ends the session's Claude and starts it again in a new conversation,
// under the same name, in two steps (docs/06-launchers.md#reset): Arm is asked by
// the session itself, and Commit follows once the answer has been written. What
// is armed belongs to the Claude that runs, never to a later one.

var (
	resetArmWait = 10 * time.Second // from Arm to Commit; a test waits less
	resetGrace   = time.Second      // from Commit to Claude's end: it still reads the answer
	resetBusWait = 3 * time.Second  // for the bus to answer before one is accepted
	oldFaceWait  = 10 * time.Second // for the old conversation's bus tools to stop reading
)

type armedReset struct {
	id, reason string
	account    int // 0: the same
	until      time.Time
}

// resets is a session's reset under way, guarded by Held.mu.
type resets struct {
	stop      chan struct{} // of the Claude that runs, closed to end it; nil without one
	armed     *armedReset
	committed *armedReset
	moving    bool // Claude has ended for it, and the next has not started
	to        int  // the account of the one that moves
}

func (r *resets) busy() bool {
	return r.moving || r.committed != nil || r.armed != nil && time.Now().Before(r.armed.until)
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// Arm makes a reset ready and gives its id. name and proof show that the session
// itself asks: its file has both. Without the bus it refuses: the new conversation
// would come up with no bus tools. The bus can still go away right after.
func (h *Held) Arm(name, proof, reason string, account int) (string, error) {
	may := func() (program chan struct{}, err error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if err := h.mayReset(name, proof); err != nil {
			return nil, err
		}
		return h.stop, h.mayMove(account)
	}
	program, err := may()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), resetBusWait)
	defer cancel()
	if _, err := h.Owner.Known(ctx, name); err != nil { // h.mu is free: this can take a while
		if ctx.Err() != nil {
			err = fmt.Errorf("no answer within %v", resetBusWait)
		}
		return "", fmt.Errorf("the bus cannot be used now (%s), and a new conversation would have no bus tools; nothing was reset, try again once it is back", oneLine(err.Error()))
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.mayReset(name, proof); err != nil { // by now
		return "", err
	}
	if h.stop != program { // another reset, asked for in the same turn, was faster
		return "", errors.New("the session has started anew meanwhile; nothing more was reset")
	}
	h.armed = &armedReset{id: rand.Text(), reason: oneLine(reason), account: account, until: time.Now().Add(resetArmWait)}
	return h.armed.id, nil
}

// mayReset says why the session cannot be reset now, or nil. The caller has h.mu.
func (h *Held) mayReset(name, proof string) error {
	mine := h.env["AGENT_BUS_RESET_PROOF"]
	switch {
	case h.ending():
		return errors.New("the launcher is stopping")
	case h.AskAI:
		return errors.New("an Ask AI session is not reset; start Ask AI again")
	case h.env["AGENT_BUS_LOST"] == "1":
		return errors.New(h.takenOver() + "; nothing was reset")
	case mine == "" || !same(name, h.name) || !same(proof, mine):
		return errors.New("only the session itself may reset it")
	case h.NoReset != nil:
		return fmt.Errorf("%w; nothing was reset", h.NoReset)
	case h.busy():
		return errors.New("a reset is already under way")
	case h.stop == nil:
		return errors.New("the session is between runs; nothing is running to reset")
	}
	return nil
}

// Commit resets what Arm made ready, a moment later.
func (h *Held) Commit(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	armed := h.armed
	switch {
	case h.ending():
		return errors.New("the launcher is stopping; nothing was reset")
	case armed == nil || !same(id, armed.id):
		return errors.New("no such reset is armed")
	}
	h.armed = nil
	if !time.Now().Before(armed.until) {
		return errors.New("the reset expired before its reply was written; nothing was reset")
	}
	h.committed = armed
	stop := h.stop // this Claude's: a later one has another
	time.AfterFunc(resetGrace, func() { close(stop) })
	return nil
}

// running says that a Claude is started now. What it gives is closed when a reset
// ends that one.
func (h *Held) running() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.resets, h.runs = resets{stop: make(chan struct{})}, make(chan struct{})
	return h.stop
}

// stopped says that this Claude has ended, and gives the reset that was committed
// for it, or nil. Until the next one runs, the name stays here.
func (h *Held) stopped() *armedReset {
	h.mu.Lock()
	defer h.mu.Unlock()
	reset := h.committed
	h.resets = resets{moving: reset != nil}
	if reset != nil {
		h.to = reset.account
	}
	return reset
}

// move gives the session a new conversation: its lock, its file and its binding
// name the new one, or all of them still the old one. The old one's bus tools have
// let go of the name when it returns, unless they serve the new one too. When the reset
// goes to another account, where says so; beside an error it says which one the old
// conversation is on again.
func (h *Held) move(ctx context.Context) (where string, err error) {
	h.Fresh()       // its program has ended, whatever comes next
	defer h.Fresh() // New brings the old conversation to rest, which reports once more
	h.rest(ctx, handReset)
	next, err := h.New(ctx, h.conversation())
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	account := h.to
	h.mu.Unlock()
	free, unsure := true, error(nil)
	switch {
	case h.Tools != ToolsEnd:
	case account == 0:
		h.letGoOf(ctx)
	default:
		free, unsure = h.surelyUnread(ctx, h.name, oldFaceWait)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	turn := func() error {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.turnTo(next.ID, "the new session id is already in use", false)
	}
	if account == 0 {
		return "", turn()
	}
	if unsure != nil {
		return "", fmt.Errorf("the bus does not say whether the previous session still reads %s; the account was not changed: %w", h.name, unsure)
	}
	if !free { // else the record would name the new account under the old reader
		return "", fmt.Errorf("the previous session still reads %s; the account was not changed", h.name)
	}
	moved, err := h.change(ctx, account)
	if err != nil {
		return fmt.Sprintf(" on account %d", moved.From), err
	}
	if err = ctx.Err(); err == nil {
		err = turn()
	}
	if err != nil {
		moved.Undo()
		return fmt.Sprintf(" on account %d", moved.From), err
	}
	return fmt.Sprintf(", account %d → %d: %s", moved.From, account, moved.Home), nil
}

// letGoOf waits until the old conversation's bus tools no longer read the name.
func (h *Held) letGoOf(ctx context.Context) {
	if !h.unread(ctx, h.name, oldFaceWait) && ctx.Err() == nil {
		h.Warn(fmt.Sprintf("the previous session still reads %s; the new one takes it over when it lets go", h.name))
	}
}

// Rebind is Place.Rebind.
func (h *Held) Rebind(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.name == "":
		return errors.New("the session has no name yet; try again")
	case h.ending():
		return errors.New("the launcher is stopping")
	case id == h.Session:
		return nil
	case h.moving || h.committed != nil:
		return errors.New("a reset of this session is under way")
	}
	if err := h.turnTo(id, "another launcher has that session", false); err != nil {
		return err
	}
	h.Fresh()
	return nil
}

// conversation is the session's now.
func (h *Held) conversation() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.Session
}

// turnTo makes id the session's conversation, all of it or nothing. A session that
// has lost its name binds nothing any more. The caller has h.mu.
func (h *Held) turnTo(id, held string, forgetOld bool) error {
	old, before := h.Session, h.env
	lock := func(id string) string { return h.Bindings.runtime + ":" + id }
	if ok, err := h.Locks.Lock(lock(id)); err != nil {
		return err
	} else if !ok {
		return errors.New(held)
	}
	env := maps.Clone(before)
	env["AGENT_BUS_SESSION_ID"] = id
	err := WriteSession(h.File(), env)
	if err == nil && env["AGENT_BUS_LOST"] != "1" {
		err = h.Bindings.Save(id, Binding{h.name, h.Base})
	}
	if err != nil {
		return errors.Join(err, WriteSession(h.File(), before), h.Locks.Unlock(lock(id)))
	}
	h.Session, h.env = id, env
	// A background move leaves two transcripts. Only the new one should
	// match a resume by name, even if the foreground wrote last.
	if forgetOld {
		if err := h.Bindings.Forget(old); err != nil {
			h.Warn(fmt.Sprintf("the previous session %s stays bound: %v", old, err))
		}
	}
	if err := h.Locks.Unlock(lock(old)); err != nil {
		h.Warn(fmt.Sprintf("the previous session %s stays locked: %v", old, err))
	}
	return nil
}

// oneLine is a reason as the terminal may show it: no control or direction
// characters, one line, not long.
func oneLine(reason string) string {
	reason = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return ' '
		}
		return r
	}, reason)
	text := []rune(strings.Join(strings.Fields(reason), " "))
	return string(text[:min(len(text), 200)])
}
