package launcher

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"time"
)

// forkWait is for the name of a fork: its bus tools wait ten seconds for the answer.
const forkWait = 9 * time.Second

// forked is a fork of the session, a conversation that the runtime made from it, with
// a name of its own.
type forked struct {
	key   string // of its binding
	file  string // as Held.File
	label string
	env   map[string]string
}

// Fork gives the fork with the runtime's id a name, and writes its session file beside
// the session's own. A fork that is resumed gets the name that it had.
func (h *Held) Fork(id string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	from := h.Start
	switch {
	case h.ending():
		return "", errors.New("the launcher is stopping")
	case h.AskAI:
		return "", errors.New("an Ask AI session keeps the person's fixed Ask AI name; it is not forked")
	case h.env["AGENT_BUS_LOST"] == "1":
		return "", errors.New(h.takenOver() + "; nothing was forked")
	case h.busy():
		return "", errors.New("a reset of this session is under way; nothing was forked")
	case from == nil || h.name == "":
		return "", errors.New("the session has no name yet; try again")
	}
	ctx, cancel := h.asking(forkWait)
	defer cancel()

	key := h.Session + "+" + id
	previous, err := h.Bindings.Saved(key)
	if err != nil {
		return "", err
	}
	saved, descr := "", h.env["AGENT_BUS_DESCR"]
	if previous != nil {
		saved = previous.Name
	}
	next := Named{Base: ForkName(h.Base), Addr: h.env["AGENT_BUS_ADDR"]}
	claim := &Claim{Owner: h.Owner, Dial: from.Dial, Locks: h.Locks, Bindings: h.Bindings, Warn: h.Warn, Runtime: from.Runtime, Cwd: from.Cwd, Realm: from.Realm,
		Session: Session{ID: key, Title: h.Label + " fork"}, Saved: previous, Options: Options{Description: &descr, Tags: from.Options.Tags, TagsSet: from.Options.TagsSet}}
	if err := claim.claim(ctx, &next, saved, previous); err != nil {
		return "", h.takeBack(claim, next, err)
	}
	if err := claim.connect(ctx, &next); err != nil {
		return "", h.takeBack(claim, next, err)
	}
	next.Bus.Close() // the fork's own bus tools speak as it
	next.Bus = nil
	f := &forked{key: key, file: filepath.Join(h.Dir, "fork-"+id+".json"), label: next.Label, env: maps.Clone(h.env)}
	// The parent's name is never taken with it, and no launcher takes its proof for a reset.
	delete(f.env, "AGENT_BUS_TAKEOVER")
	f.env["AGENT_BUS_RESET_PROOF"] = rand.Text()
	f.env["AGENT_BUS_NAME"], f.env["AGENT_BUS_TOKEN"], f.env["AGENT_BUS_ADDR"], f.env["AGENT_BUS_DESCR"] = next.Name, next.Token, next.Addr, next.Descr
	err = h.Bindings.Save(key, Binding{next.Name, next.Base})
	if err == nil {
		err = WriteSession(f.file, f.env)
	}
	if err != nil {
		if previous != nil {
			err = errors.Join(err, h.Bindings.Save(key, *previous))
		}
		return "", h.takeBack(claim, next, err)
	}
	if h.forks == nil {
		h.forks = map[string]*forked{}
	}
	h.forks[next.Name] = f
	return next.Name, nil
}

// asking is the context of a request that asks the bus while it has h.mu. It ends with
// the launcher and with the program, which both wait for h.mu then.
func (h *Held) asking(most time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), most)
	gone := h.runs
	go func() {
		select {
		case <-h.over():
		case <-gone:
		case <-ctx.Done():
		}
		cancel()
	}()
	return ctx, cancel
}

// exited says that the program has ended. Only the session's own loop calls it, once
// after each running and before stopped.
func (h *Held) exited() { close(h.runs) }

// takeBack returns what claim has got for next, but nothing that the session or a fork
// of it has already.
func (h *Held) takeBack(claim *Claim, next Named, err error) error {
	err = claim.Abandon(err)
	name, label := next.Name != "" && next.Name != h.name && h.forks[next.Name] == nil, next.Label != "" && next.Label != h.Label
	for _, f := range h.forks {
		label = label && f.label != next.Label
	}
	if name {
		err = errors.Join(err, h.Locks.Unlock(nameLock(next.Name)))
	}
	if label {
		err = errors.Join(err, h.Locks.Unlock("label:"+next.Label))
	}
	if next.Bus != nil {
		next.Bus.Close()
	}
	return fmt.Errorf("%w; the session keeps the name %s", err, h.name)
}
