package launcher

import (
	"context"
	"encoding/json"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// readerTimes are for a look at whether the bus has a reader for the session's name.
// most has to stay above what a healthy light client waits between two tries, up to
// 30 s (retryMost and HeldRetry in internal/lightclient/backend). A test waits less.
var readerTimes = struct{ every, most time.Duration }{5 * time.Second, 45 * time.Second}

// startToolsWait is how long a runtime has to end the old bus tools and to start new
// ones. Its own end cuts it short.
const startToolsWait = time.Minute

// watchReaders tells the person when nobody has read the session's name for a while:
// the runtime has not started the bus tools, or has lost them, and says nothing of
// it. start, unless nil, asks the runtime for new ones, and the person is told only
// that; what to do they hear when it has not helped. It is for one run of the program,
// until ctx ends, and says each once until somebody reads again. While the bus does
// not answer nobody can tell.
func (h *Held) watchReaders(ctx context.Context, start func(context.Context) error, deaf func(bool)) {
	since, said, tried := time.Now(), false, start == nil
	deaf(false) // what was said of the program before
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(readerTimes.every):
		}
		from := time.Now()
		h.mu.Lock()
		if time.Since(from) >= readerTimes.every { // a rename: the bus tools read nothing meanwhile
			since = time.Now()
		}
		name, holds, lost := h.name, len(h.held) > 0, h.env["AGENT_BUS_LOST"] == "1"
		h.mu.Unlock()
		if lost { // it is another session's, and the person knows
			deaf(false)
			return
		}
		// The light client reads no further until the launcher is done with a message.
		read, known := true, true
		if !holds {
			read, known = h.isRead(ctx, name)
		}
		switch {
		case ctx.Err() != nil:
			return
		case !known:
			since = time.Now()
		case read:
			since = time.Now()
			if said || start != nil && tried {
				said, tried = false, start == nil
				deaf(false)
				h.Warn(Good(name + " is read again; its messages arrive"))
			}
		case time.Since(since) < readerTimes.most:
		case !tried:
			tried = true
			deaf(true)
			h.Warn("nobody reads " + name + "; its messages wait, and its bus tools are started again")
			ctx, cancel := context.WithTimeout(ctx, startToolsWait)
			if err := start(ctx); err != nil && ctx.Err() != context.Canceled {
				h.Warn("the bus tools are not started again: " + oneLine(err.Error()))
			}
			cancel()
			since = time.Now()
		case !said:
			said = true
			deaf(true)
			what := h.resuming()
			if h.Bindings.runtime == "claude" {
				what = "type /mcp and connect agent-bus, or " + what
			}
			h.Warn("nobody reads " + name + "; its messages wait, and this session may have no bus tools: " + what)
		}
	}
}

// isRead asks the bus. known is false when it does not say.
func (h *Held) isRead(ctx context.Context, name string) (read, known bool) {
	ctx, cancel := context.WithTimeout(ctx, readerTimes.every)
	defer cancel()
	text, err := h.Owner.Lookup(ctx, name)
	var r protocol.Record
	if err != nil || json.Unmarshal(text, &r) != nil || r.Readers == nil {
		return false, false
	}
	return *r.Readers > 0, true
}
