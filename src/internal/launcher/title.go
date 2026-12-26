package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// Titled is a Runtime whose conversations have titles, by which the person finds
// them in its own list.
type Titled interface {
	// Title is the conversation's, whoever gave it, or "". ErrNotNow: ask again.
	// ErrMadeUp: it has one that may be the runtime's own. ErrElsewhere: the ID stood
	// for the conversation that a reset began, and the session is in another one now.
	Title(ctx context.Context, conversation string) (string, error)
	// SetTitle gives it one, at the latest with the next Command. ErrNotNow: try again.
	SetTitle(ctx context.Context, conversation, title string) error
}

// ErrMadeUp is for a runtime that makes titles itself and does not say which.
var ErrMadeUp = errors.New("nobody can tell whether the person chose its title")

// ErrSilent is ErrNotNow from a runtime that leaves an earlier question unanswered.
var ErrSilent = fmt.Errorf("%w: it does not answer", ErrNotNow)

// ErrElsewhere has a title that waits for a conversation given up.
var ErrElsewhere = errors.New("the session has gone on to another conversation")

const (
	titleEvery = 2 * time.Second
	titleWait  = 2 * time.Second  // for one question
	titleAsked = 10 * time.Second // for one that a person waits for, in a rename: a take-over waits meanwhile
	titleRetry = 200 * time.Millisecond
)

// ownTitle is what a conversation without a title is called: the session's bus
// name, whole when it is explicit, the one asked for. Of an automatic name it is the
// part that such a name is made from: a later start makes the name from the title,
// and has to come to the same one.
func ownTitle(runtime, explicit string, n Named) string {
	if part, ok := strings.CutPrefix(n.Base, "#"+runtime+"/"); ok && explicit == "" {
		if at := strings.LastIndexByte(part, '@'); at >= 0 {
			part = part[:at]
		}
		return part
	}
	return n.Name
}

// titles gives each new conversation of a session its title, and has the tab follow
// one that the person gives later.
type titles struct {
	mu    sync.Mutex // over all of it once the session can be renamed
	of    Titled
	own   string // what one is called that has none; "": it stays without
	over  bool   // the runtime calls each one something: at a reset the title goes over that
	warn  func(string)
	label func(*string) (Labels, error)

	next string // the title that the conversation gets if it has none; "" when that is settled
	to   string // the conversation that the last reset began
	last string // what it is called, as far as the launcher knows
	seen string // the runtime's last answer
}

// begin is for the start: given is the title that the person has given already.
func (t *titles) begin(given string) {
	if t.last = given; given == "" {
		t.next = t.own
	}
}

// moved is for a reset: the new conversation, to, is called like the old one.
func (t *titles) moved(to string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.next, t.seen, t.to = t.last, "", to
	if t.next == "" {
		t.next = t.own
	}
}

func (t *titles) look(ctx context.Context, conversation string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, titleWait)
	defer cancel()
	over := t.over && t.next != ""
	if over { // never over the title of another one, which the person has opened since
		conversation = t.to
	}
	title, err := t.of.Title(ctx, conversation)
	if t.next == "" {
		// Only a new answer: a title given at the start takes a moment to arrive.
		if err == nil && title != "" && title != t.seen {
			if t.seen != "" && title != t.last || t.last == "" {
				t.label(&title) // one that cannot be shown changes nothing
				t.last = title
			}
			t.seen = title
		}
		return
	}
	switch {
	case errors.Is(err, ErrNotNow):
		return
	case errors.Is(err, ErrElsewhere):
		t.next, t.last, t.seen = "", "", "" // the other one has its own
		return
	case err == nil && title != "" && !over:
		t.last, t.seen = title, title
	case err == nil:
		err = t.of.SetTitle(ctx, conversation, t.next)
		if errors.Is(err, ErrNotNow) {
			return
		}
		if err == nil {
			t.last, t.seen = t.next, t.next
		}
	}
	if err != nil { // it never stops a start, and is said once
		t.warn(fmt.Sprintf("the conversation keeps its title and is not called %s: %v", oneLine(t.next), oneLine(err.Error())))
	}
	t.next = ""
}

// follow looks every two seconds until ctx ends.
func (t *titles) follow(ctx context.Context, conversation func() string) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(titleEvery):
			t.look(ctx, conversation())
		}
	}
}

// Title reads the conversation's file, of which only what is new since the last time.
func (c *Claude) Title(_ context.Context, id string) (string, error) {
	c.titling.Lock()
	defer c.titling.Unlock()
	if c.read.file != c.file(id) {
		c.read = titleRead{file: c.file(id)}
	}
	err := c.read.more()
	return c.read.title, err
}

// SetTitle has the next Command say it, and a conversation that has a file already
// gets it at once, as Claude itself writes one.
func (c *Claude) SetTitle(_ context.Context, id, title string) error {
	c.titling.Lock()
	defer c.titling.Unlock()
	line, err := json.Marshal(struct {
		Type  string `json:"type"`
		Title string `json:"customTitle"`
	}{"custom-title", title})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(c.file(id), os.O_WRONLY|os.O_APPEND, 0)
	if err == nil {
		_, err = f.Write(append(line, '\n')) // in one, between Claude's own lines
		err = errors.Join(err, f.Close())
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err == nil {
		c.called.id, c.called.title = id, title
	}
	return err
}

// titled puts the title before args, in the place of one from the first start.
func (c *Claude) titled(args []string, id string) []string {
	c.titling.Lock()
	defer c.titling.Unlock()
	if c.called.id != id {
		return args
	}
	out := []string{"--name=" + c.called.title} // in one: a title may begin with "-"
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--":
			return slices.Concat(out, args[i:])
		case c.start.title != "" && (args[i] == "--name="+c.start.title || args[i] == "-n="+c.start.title):
		case c.start.title != "" && (args[i] == "--name" || args[i] == "-n") && i+1 < len(args) && args[i+1] == c.start.title:
			i++
		default:
			out = append(out, args[i])
		}
	}
	return out
}
