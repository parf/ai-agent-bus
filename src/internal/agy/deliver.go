package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher"
	"github.com/parf/ai-agent-bus/internal/loopback"
)

// What Deliver says of a message that is not surely in the conversation: these
// two of the launcher's, or ErrUnreached. There is no other error.
var (
	ErrNotNow  = launcher.ErrNotNow
	ErrUnknown = launcher.ErrUnknown
	// ErrUnreached: nothing was sent, because its command did not start.
	ErrUnreached = errors.New("agy could not be reached")
)

const (
	// argumentMax is well below what Linux allows one argument, 128 KiB.
	argumentMax = 100 << 10
	stateMax    = 32 << 20
)

// Inbox puts messages into one agy session. Set the fields before its use.
type Inbox struct {
	Program string
	Env     []string          // agy's
	Dir     string            // a private one, for messages too long to be an argument
	Warn    func(line string) // one line for the person

	// The usual ones, unless a test says otherwise.
	firstTurn, sendWait, doubtWait time.Duration
	certain                        func(ctx context.Context, address string) error

	mu    sync.Mutex
	bound Bound
	open  bool      // the first turn is over
	doubt time.Time // since when agy's server is not surely agy's
	told  bool      // the person knows of it
	since time.Time // when the first message had to wait for it
}

// Bind sends every later message to b. A conversation that is bound again, as
// after a reconnect, is not held again.
func (i *Inbox) Bind(b Bound) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if b.Conversation != i.bound.Conversation {
		i.open, i.since = false, time.Time{}
	}
	i.bound, i.doubt, i.told = b, time.Time{}, false
}

func (i *Inbox) conversation() string { return i.to().Conversation }

// to is where messages go now.
func (i *Inbox) to() Bound {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.bound
}

// Unbind holds every message until the next Bind: agy has ended, or will.
func (i *Inbox) Unbind() {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.bound, i.open, i.since = Bound{}, false, time.Time{}
}

// Deliver puts text, a message as the session shall read it, into the
// conversation. id is the message's own. It is called for one message at a time.
func (i *Inbox) Deliver(ctx context.Context, id, title, text string) error {
	to, err := i.ready(ctx)
	if err != nil {
		return err
	}
	if len(text) <= argumentMax {
		return i.send(ctx, to, title, text)
	}
	file, short, err := i.spill(id, text)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreached, err)
	}
	if err = i.send(ctx, to, title, short); errors.Is(err, ErrNotNow) || errors.Is(err, ErrUnreached) {
		_ = os.Remove(file) // nobody will read it
	}
	return err
}

// ready gives the conversation once its first turn, the one that runs Bind, is
// over: agy gives a conversation its bus tools only from the second turn on. A
// message that waited a minute goes in all the same.
func (i *Inbox) ready(ctx context.Context) (Bound, error) {
	i.mu.Lock()
	to, open := i.bound, i.open
	if to.Conversation != "" && i.since.IsZero() {
		i.since = time.Now()
	}
	since := i.since
	i.mu.Unlock()
	if to.Conversation == "" {
		return to, ErrNotNow
	}
	if open {
		return to, nil
	}
	state, err := runState(ctx, to)
	if ctx.Err() != nil {
		return to, ErrNotNow
	}
	noAnswer, waits := errors.Is(err, errNoAnswer), time.Since(since) < or(i.firstTurn, time.Minute)
	if !noAnswer {
		i.sure()
	}
	warn := ""
	switch {
	case noAnswer && waits:
		return to, i.unsure(err)
	case noAnswer: // send finds out whether agy is there, and says so
	case errors.Is(err, context.DeadlineExceeded) && waits:
		return to, ErrNotNow // it did not get to the end, which says nothing
	case err != nil:
		warn = fmt.Sprintf("agy: cannot read whether the first turn is still running (%v); delivering bus messages now", err)
	case state == "RUN_STATE_IDLE":
	case waits: // an unknown state counts as running
		return to, ErrNotNow
	default:
		warn = "agy: the first turn has not ended in time; delivering bus messages now, and the session may have no bus tools until its next turn"
	}
	i.mu.Lock()
	same := i.bound == to // or else it was bound anew meanwhile, or has ended
	i.open = i.open || same
	i.mu.Unlock()
	if !same {
		return to, ErrNotNow
	}
	if warn != "" {
		i.Warn(warn)
	}
	return to, nil
}

// unsure is for a server that does not answer or may be another account's by now. The
// message waits: agy may come back, and at the end the launcher names what is left.
func (i *Inbox) unsure(err error) error {
	i.mu.Lock()
	if i.doubt.IsZero() {
		i.doubt = time.Now()
	}
	tell := !i.told && time.Since(i.doubt) >= or(i.doubtWait, 10*time.Second) // not when agy just ends
	i.told = i.told || tell
	i.mu.Unlock()
	if tell {
		i.Warn(fmt.Sprintf("agy: its server cannot be reached for certain (%v); bus messages wait", err))
	}
	return ErrNotNow
}

func (i *Inbox) sure() {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.doubt, i.told = time.Time{}, false
}

func or(set, usual time.Duration) time.Duration {
	if set > 0 {
		return set
	}
	return usual
}

var errNoAnswer = errors.New("no answer")

// reachMax is for asking agy's server. On macOS alone the listener's owner may take 5 seconds.
var reachMax = 10 * time.Second // a test has less

// runState asks agy's own server what the conversation is doing. errNoAnswer: it is
// not even certain that this was agy's.
func runState(ctx context.Context, of Bound) (string, error) {
	said, err := rpc(ctx, of, "GetConversation", map[string]any{"conversationId": of.Conversation})
	if err != nil {
		return "", err
	}
	var is struct{ State struct{ RunState string } }
	if json.Unmarshal([]byte(said), &is) != nil {
		return "", errors.New("its answer is not JSON")
	}
	return is.State.RunState, nil
}

// rpc asks agy's own server. Its errors are runState's, and quote nothing.
func rpc(ctx context.Context, of Bound, method string, body map[string]any) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, reachMax)
	defer cancel()
	text, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+of.server+"/product.v1.ConversationService/"+method, bytes.NewReader(text))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("X-Antigravity-Csrf-Token", of.key)
	status, said, err := ask(req, stateMax)
	if status == 0 {
		return "", fmt.Errorf("%w: %w", errNoAnswer, err)
	} else if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("status %d", status)
	}
	return said, nil
}

var notInName = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// spill puts a long message into a file, which the session reads, and gives what
// goes in instead: all before the first empty line, which says who sent it and
// how to answer, and where the file is.
func (i *Inbox) spill(id, text string) (file, short string, err error) {
	id = notInName.ReplaceAllString(id, "_")
	f, err := os.CreateTemp(i.Dir, "msg-"+id[:min(len(id), 48)]+"-*.txt") // 0600
	if err != nil {
		return "", "", err
	}
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", "", errors.Join(err, os.Remove(f.Name()))
	}
	head, _, _ := strings.Cut(text, "\n\n")
	return f.Name(), fmt.Sprintf("%s\n\nMessage body (%d bytes) exceeds CLI argument limit; read the full message from: %s", head, len(text), f.Name()), nil
}

// send runs agy's own command for it. Only its exit with 0 means that the
// message is in the conversation. The command connects by itself and carries the
// key, so the listener is checked just before; what stays is the moment between.
func (i *Inbox) send(ctx context.Context, to Bound, title, text string) error {
	certain := i.certain
	if certain == nil {
		certain = loopback.Certain
	}
	asked, done := context.WithTimeout(ctx, reachMax)
	err := certain(asked, to.server)
	done()
	if ctx.Err() != nil {
		return ErrNotNow
	} else if err != nil {
		return i.unsure(err)
	}
	i.sure()
	started, cancel := context.WithTimeout(ctx, or(i.sendWait, 15*time.Second))
	defer cancel()
	cmd := exec.CommandContext(started, i.Program, "agentapi", "send-message", "--title="+title, "--", to.Conversation, text)
	cmd.Env = append(append([]string{}, i.Env...), "ANTIGRAVITY_LS_ADDRESS="+to.server, "ANTIGRAVITY_CSRF_TOKEN="+to.key)
	if err := cmd.Start(); ctx.Err() != nil && err != nil {
		return ErrNotNow
	} else if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreached, err)
	}
	// Neither a code nor the end of its time says whether agy has the message. Its
	// own words are not shown: they may repeat the message.
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("%w: %w", ErrUnknown, err)
	}
	return nil
}
