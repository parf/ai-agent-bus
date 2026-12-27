package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/agentmeta"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// RT25(b): the runner reads asks, and only asks, for a name that has no
// ordinary reader of the runner's own: an entry that is refused or
// unconfigured and has a token, and a kept agent until its process starts. It
// answers `status` from what the runner observes and the help asks from the
// manifest, `unsupported: <ask>` for the rest, never runs the script and never
// takes an ordinary message. Once a kept agent's process runs, the process is
// the reader and the runner's goes, after the read it holds (RD118: a running
// agent's status reaches the script).

// asker is one name's asks-only reader, stopped by its cancel.
// asker is one asks-only reader. kept says it reads with a token from the
// runner's store, which it checks before its first read.
type asker struct {
	cancel context.CancelFunc
	kept   bool
}

// askPoll is how long one asks-only read is held. A process that starts does not
// cancel it, since a cancelled read can lose the ask already on its way: for
// this long the runner may still answer one beside the process.
const askPoll = 2 * time.Second

// askChecks is how many times a reader asks a daemon that does not answer
// whether its kept token is still its record's, askPoll apart and doubling.
const askChecks = 5

// readerless is the names this runner answers asks for, with their entries.
// It holds r.mu.
func (r *runner) readerless() map[string]installed {
	out := map[string]installed{}
	for _, in := range r.installed {
		if !in.enabled() {
			continue
		}
		name := r.agentName(in)
		if in.Refused != "" || in.Unconfigured {
			if _, err := os.Stat(r.tokenFile(name)); err == nil {
				out[name] = in
			}
			continue
		}
		if s := r.served[name]; s != nil && s.kept != nil {
			if n, _ := s.kept.snapshot(); n == 0 {
				out[name] = in
			}
		}
	}
	return out
}

// syncAskers starts a reader for each name that needs one and ends the rest.
// It holds r.mu.
func (r *runner) syncAskers(ctx context.Context) {
	if r.askers == nil {
		r.askers = map[string]*asker{}
	}
	want := r.readerless()
	for name, a := range r.askers {
		if _, ok := want[name]; ok {
			continue
		}
		if s := r.served[name]; s != nil && s.kept != nil {
			if n, _ := s.kept.snapshot(); n > 0 {
				continue // its process has started: askLoop ends after the read it holds
			}
		}
		a.cancel()
		delete(r.askers, name)
	}
	for name := range want {
		if r.askers[name] != nil {
			continue
		}
		as, kept := r.bus, false
		if s := r.served[name]; s != nil {
			as = s.bus
		} else if b, err := os.ReadFile(r.tokenFile(name)); err == nil {
			as, kept = r.bus.as(strings.TrimSpace(string(b))), true
		} else {
			continue
		}
		child, cancel := context.WithCancel(ctx)
		a := &asker{cancel: cancel, kept: kept}
		r.askers[name] = a
		go r.askLoop(child, name, a, as)
	}
}

// recheckAskers ends every reader that reads with a kept token, so the next
// syncAskers starts it again, checked afresh: at a reload, a record
// transferred away stops being read. It holds r.mu.
func (r *runner) recheckAskers() {
	for name, a := range r.askers {
		if a.kept {
			a.cancel()
			delete(r.askers, name)
		}
	}
}

// askLoop reads asks for one name until it is not wanted any more.
func (r *runner) askLoop(ctx context.Context, name string, self *asker, as *client) {
	defer self.cancel() // its context stays with the runner's until then
	defer func() {
		r.mu.Lock()
		if r.askers[name] == self {
			delete(r.askers, name)
		}
		r.mu.Unlock()
	}()
	// A kept token of a refused or unconfigured entry reads asks only as the
	// record it is kept for, and only while that is the runner's person's:
	// the check claim makes, never skipped here. Asked here, holding no
	// lock, so a slow daemon holds up this reader alone; a failed check ends it.
	// A daemon that does not answer is asked again, a few times, further
	// apart; its answer that the token is not this record's ends it at once.
	for attempt, wait := 1, askPoll; self.kept; attempt, wait = attempt+1, 2*wait {
		who, err := as.whoamiIn(ctx)
		if err == nil {
			var theirs bool
			var why string
			if theirs, why, err = r.recordCheck(ctx, as, who, name); err == nil {
				if ctx.Err() != nil {
					return
				}
				if theirs || why != "" {
					if theirs {
						why = "its kept token answers as " + who
					}
					fmt.Fprintf(r.say, "%s: answers no asks: %s\n", name, why)
					return
				}
				break
			}
		}
		if ctx.Err() != nil {
			return
		}
		if attempt == askChecks {
			fmt.Fprintf(r.say, "%s: answers no asks until the next reload: its kept token could not be checked: %v\n", name, err)
			return
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
	}
	for ctx.Err() == nil {
		r.mu.Lock()
		_, wanted := r.readerless()[name]
		if !wanted && r.askers[name] == self {
			delete(r.askers, name) // under the same lock, so syncAskers never counts on a reader that is ending
		}
		r.mu.Unlock()
		if !wanted {
			return
		}
		e, got, err := as.nextAsks(ctx, askPoll)
		if err != nil {
			select {
			case <-time.After(askPoll):
			case <-ctx.Done():
			}
			continue
		}
		if got {
			r.answerReaderless(name, as, e)
		}
	}
}

// answerReaderless answers one ask for a name with no running process of its own.
func (r *runner) answerReaderless(name string, as *client, e protocol.Envelope) {
	if e.Receipt != "" || e.IsAnswer() || e.Ask == "" || e.TooLate(time.Now()) {
		return
	}
	r.mu.Lock()
	var in installed
	for _, candidate := range r.installed {
		if r.agentName(candidate) == name {
			in = candidate
			break
		}
	}
	kept := r.served[name]
	handlers := map[string]agentmeta.AskHandler{}
	manifest := agentmeta.Manifest(in.Agent)
	if manifest.Check() == nil {
		dir := r.codeDir(in)
		handlers = manifest.AskHandlers(dir, e.Roles, name)
		if manifest.Help == "native" {
			// The manifest describes the package. Only the process knows
			// which methods its active Configuration and scope expose.
			fallback := manifest
			fallback.Methods, fallback.Asks = nil, nil
			fallback.Image = ""
			if handlers[protocol.AskImage] != nil {
				fallback.Asks = append(fallback.Asks, protocol.AskImage)
			}
			if manifest.AnswersAsk(protocol.AskStatus) {
				fallback.Asks = append(fallback.Asks, protocol.AskStatus)
			}
			handlers[protocol.AskHelp] = func() (string, error) {
				return fallback.Answer(dir, protocol.AskHelp, e.Roles, false, name)
			}
		}
	}
	failed := in.Refused != "" || in.Unconfigured
	r.mu.Unlock()
	state := "starting: waiting for reader"
	switch {
	case failed:
		state = failedStatus(in)
	case kept != nil:
		if state = r.observedStatus(kept); state == "" {
			state = "ok: running"
		}
	}
	if manifest.AnswersAsk(protocol.AskStatus) {
		handlers[protocol.AskStatus] = func() (string, error) { return state, nil }
	}
	body, _, err := agentmeta.DispatchAsk(e.Ask, handlers)
	if err != nil {
		body = "error: " + err.Error()
	}
	r.answerAs(as, e, body)
}

// syncAskersNow is syncAskers once an entry has just become refused. It holds r.mu.
func (r *runner) syncAskersNow() {
	if r.ctx != nil && r.ctx.Err() == nil {
		r.syncAskers(r.ctx)
	}
}

// askersAgain is syncAskers for a kept process that has just exited: until it
// starts again the runner answers asks for the name.
func (r *runner) askersAgain() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx != nil && r.ctx.Err() == nil {
		r.syncAskers(r.ctx)
	}
}
