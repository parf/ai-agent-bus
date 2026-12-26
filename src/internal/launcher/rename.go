package launcher

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"
)

// renameWait is for a whole rename, but for its clean-up. The session's bus tools wait
// a minute for the answer.
const renameWait = 55 * time.Second

// Rename gives the running session the name that is made from title, or without one
// from what the conversation is called now. It is all of it or nothing: the new name's
// lock and record, the conversation's title, the binding, the session's file. The
// session's bus tools read nothing meanwhile, and come back as the file then says.
func (h *Held) Rename(title string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	from := h.Start
	switch {
	case h.ending():
		return "", errors.New("the launcher is stopping")
	case h.AskAI:
		return "", errors.New("an Ask AI session keeps the person's fixed Ask AI name; it is not renamed")
	case h.env["AGENT_BUS_LOST"] == "1":
		return "", errors.New(h.takenOver() + "; it is not renamed")
	case h.busy():
		return "", errors.New("a reset of this session is under way; rename after it")
	case from == nil || h.name == "":
		return "", errors.New("the session has no name yet; try again")
	case h.stop == nil: // the wait before a restart asks the bus about the name
		return "", errors.New("the session is between runs; nothing is running to rename")
	case from.Explicit != "":
		return "", errors.New("AGENT_BUS_NAME pins this address; remove it and restart the launcher before renaming")
	}
	ctx, cancel := h.asking(renameWait)
	defer cancel()

	title = oneLine(strings.TrimSpace(title))
	given, before := title != "", ""
	if h.Titles != nil {
		now, err := h.Titles.now(ctx, h.Session)
		if err != nil {
			return "", err
		}
		if before = now; !given {
			title = oneLine(now)
		}
	}
	if title == "" {
		return "", errors.New("Rename the session first, or pass a name to ab_rename")
	}

	had := Binding{h.name, h.Base}
	records, err := h.Owner.Records(ctx, "", "")
	if err != nil {
		return "", err
	}
	descr := h.env["AGENT_BUS_DESCR"]
	if r := find(records, had.Name); r != nil {
		descr = r.Descr // somebody may have changed it since the start
	}
	next := Named{Base: AutomaticName(from.Runtime, title, from.Realm, &had), Addr: h.env["AGENT_BUS_ADDR"]}
	// A number is needed only while the name without it is taken.
	keep := ""
	if next.Base == had.Base && (had.Name == next.Base || find(records, next.Base) != nil) {
		keep = had.Name
	}
	claim := &Claim{Owner: h.Owner, Dial: from.Dial, Locks: h.Locks, Bindings: h.Bindings, Warn: h.Warn, Runtime: from.Runtime, Cwd: from.Cwd, Realm: from.Realm,
		Session: Session{ID: h.Session, Title: title}, Saved: &had, Options: Options{Description: &descr}, own: had.Name}
	giveUp := func(err error) error { return h.takeBack(claim, next, err) }
	if err := claim.claim(ctx, &next, keep, &had); err != nil {
		return "", giveUp(err)
	}
	if err := claim.connect(ctx, &next); err != nil {
		return "", giveUp(err)
	}
	// The runtime may have taken the title although it did not say so.
	fail := func(err error) error {
		if given && before != "" && h.Titles != nil {
			ctx, cancel := context.WithTimeout(context.Background(), titleWait)
			defer cancel()
			_ = h.Titles.set(ctx, h.Session, before) // one try
		}
		return giveUp(err)
	}
	if given && h.Titles != nil {
		if err := h.Titles.set(ctx, h.Session, title); err != nil {
			return "", fail(err)
		}
	}
	env := maps.Clone(h.env)
	if env["AGENT_BUS_TAB_LABEL"] == busLabel(had.Name) {
		env["AGENT_BUS_TAB_LABEL"] = busLabel(next.Name)
	}
	env["AGENT_BUS_NAME"], env["AGENT_BUS_TOKEN"], env["AGENT_BUS_ADDR"], env["AGENT_BUS_DESCR"] = next.Name, next.Token, next.Addr, next.Descr
	if err := h.Bindings.Save(h.Session, Binding{next.Name, next.Base}); err != nil {
		return "", fail(err)
	}
	if err := WriteSession(h.File(), env); err != nil {
		return "", fail(errors.Join(err, h.Bindings.Save(h.Session, had)))
	}
	// From here on it has the new name.
	old, label := h.Self, h.Label
	h.name, h.Base, h.Label, h.Self, h.env = next.Name, next.Base, next.Label, next.Bus, env
	if old != nil {
		old.Close()
	}
	if h.Titles != nil {
		h.Titles.renamed(title)
	}
	if h.Renamed != nil {
		h.Renamed(next.Name, next.Label)
	}
	if label != next.Label {
		if err := h.Locks.Unlock("label:" + label); err != nil {
			h.Warn(fmt.Sprintf("the lock of the label %s: %v", oneLine(label), err))
		}
	}
	return fmt.Sprintf("registered as %s (%s); %s", next.Name, oneLine(next.Label), h.releaseOld(had.Name)), nil
}

// releaseOld drops the record of the session's old name, unless messages wait there.
// The bus can still count the read that has just ended, so it is asked again for half a
// second.
func (h *Held) releaseOld(name string) string {
	if name == h.name {
		return "address unchanged"
	}
	defer func() {
		if err := h.Locks.Unlock(nameLock(name)); err != nil {
			h.Warn(fmt.Sprintf("the lock of %s: %v", name, err))
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), giveBackWait)
	defer cancel()
	for try := 0; ; try++ {
		err := h.Owner.Unregister(ctx, name)
		if err == nil || refused(err, http.StatusNotFound) {
			return "released " + name
		}
		if refused(err, http.StatusConflict) && try < 25 {
			if records, err := h.Owner.Records(ctx, "", ""); err == nil {
				if r := find(records, name); r != nil && r.Queued == 0 {
					time.Sleep(20 * time.Millisecond)
					continue
				}
			}
		}
		return fmt.Sprintf("kept %s: %s", name, oneLine(err.Error()))
	}
}

// now is what the conversation is called, "" for nothing.
func (t *titles) now(ctx context.Context, conversation string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	asking, cancel := context.WithTimeout(ctx, titleAsked)
	defer cancel()
	title, err := t.of.Title(asking, conversation)
	for errors.Is(err, ErrSilent) && asking.Err() == nil { // it may only be slow
		select {
		case <-time.After(titleRetry):
			title, err = t.of.Title(asking, conversation)
		case <-asking.Done():
		}
	}
	switch {
	case err != nil && ctx.Err() == nil && asking.Err() != nil:
		return "", fmt.Errorf("the runtime did not say in %d seconds what the conversation is called; try again. Nothing was changed", int(titleAsked.Seconds()))
	case err != nil && asking.Err() != nil:
		return "", errors.New("the launcher is stopping, or the rename has taken too long. Nothing was changed")
	case errors.Is(err, ErrNotNow):
		return "", errors.New("the runtime has not opened this conversation yet; send its first message, then rename. Nothing was changed")
	case err != nil && !errors.Is(err, ErrMadeUp):
		return "", fmt.Errorf("the conversation's title cannot be read: %w", err)
	}
	return strings.TrimSpace(title), nil
}

func (t *titles) set(ctx context.Context, conversation, title string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.of.SetTitle(ctx, conversation, title); err != nil {
		return fmt.Errorf("the runtime did not take the title: %w", err)
	}
	return nil
}

// renamed: title is what the conversation is called, and later ones of the session.
func (t *titles) renamed(title string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.next, t.last, t.seen, t.own = "", title, title, title
}
