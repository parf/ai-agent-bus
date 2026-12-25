package agy

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

var _ launcher.Titled = (*Runtime)(nil)

// titleWait is how long agy may give a new conversation no title of its own, and how
// long it may not answer, before that counts. A test has less.
var titleWait = time.Minute

// called is what the launcher knows of a conversation's title.
type called struct {
	conversation string
	// settled: the title is nobody's business any more but the person's, and agy does not
	// say whether a later one is theirs.
	settled      bool
	idle, silent time.Time // since when the first turn is over, and agy does not answer
}

// Title gives "" once for a conversation that this start has made, when its first turn is
// over and agy has made a title or has made none for a while: then the launcher calls it
// like the session. One that is opened again keeps what it has.
func (r *Runtime) Title(ctx context.Context, conversation string) (string, error) {
	of := r.inbox.to()
	if of.Conversation == "" || of.Conversation != conversation {
		return "", launcher.ErrNotNow
	}
	var c struct {
		State       struct{ RunState string }
		Annotations struct{ Title string }
	}
	said, err := rpc(ctx, of, "GetConversation", map[string]any{"conversationId": conversation})
	if err == nil && json.Unmarshal([]byte(said), &c) != nil {
		err = errors.New("its answer is not JSON")
	}
	title, now := strings.TrimSpace(c.Annotations.Title), time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.called.conversation != conversation { // another one than the first is the person's choice
		r.called = called{conversation: conversation, settled: r.called.conversation != ""}
	}
	is := &r.called
	since := func(t *time.Time) time.Duration {
		if t.IsZero() {
			*t = now
		}
		return now.Sub(*t)
	}
	switch {
	case is.settled && err != nil:
		return "", err
	case is.settled:
		return title, launcher.ErrMadeUp
	case err != nil:
		if since(&is.silent) < titleWait {
			return "", launcher.ErrNotNow
		}
		is.settled = true
		return "", err
	}
	is.silent = time.Time{}
	switch {
	case conversation != r.makes:
		is.settled = true
		return title, nil
	case c.State.RunState != "RUN_STATE_IDLE", title == "" && since(&is.idle) < titleWait:
		return "", launcher.ErrNotNow
	}
	return "", nil // agy's own title is not one
}

// SetTitle is also for a rename of the session.
func (r *Runtime) SetTitle(ctx context.Context, conversation, title string) error {
	of := r.inbox.to()
	if of.Conversation == "" || of.Conversation != conversation {
		return launcher.ErrNotNow
	}
	_, err := rpc(ctx, of, "UpdateConversation", map[string]any{"conversationId": conversation, "annotations": map[string]string{"title": title}})
	r.mu.Lock()
	defer r.mu.Unlock()
	r.called = called{conversation: conversation, settled: true}
	return err
}
