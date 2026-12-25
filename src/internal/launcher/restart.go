package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"golang.org/x/sys/unix"
)

// A program that fails this often without running for steadyRun in between is not
// started again.
const failMost = 10

// restartTimes are the longest wait and how long a program must run for its failures
// before that to be forgotten. A test waits less.
var restartTimes = struct{ most, steady time.Duration }{5 * time.Minute, time.Minute}

// crashes counts the failures of --restart, one after the other.
type crashes struct {
	first  time.Duration // the wait after one failure; 0: nothing is started again
	failed int
}

// again counts a failure after a run of that length, and gives the wait before the
// next start: twice the last one.
func (c *crashes) again(ran time.Duration) (wait time.Duration, err error) {
	if ran >= restartTimes.steady {
		c.failed = 0
	}
	c.failed++
	if c.failed >= failMost {
		return 0, fmt.Errorf("it failed %d times in a row before it had run for %s; it is not started again", failMost, spoken(restartTimes.steady))
	}
	wait = c.first
	for range c.failed - 1 {
		if wait >= restartTimes.most {
			break
		}
		wait *= 2
	}
	return min(wait, restartTimes.most), nil
}

func spoken(d time.Duration) string {
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return fmt.Sprintf("%gs", d.Seconds())
}

// ended is how a program ended, for a person: its code, or its signal's name.
func ended(cmd *exec.Cmd, code int) string {
	if cmd.ProcessState != nil {
		if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return unix.SignalName(status.Signal())
		}
	}
	return fmt.Sprint(code)
}

// errLost ends the wait of a session whose name went to another one.
var errLost = errors.New("the name was taken over")

// pause says that the program of name has crashed and waits. again is false when the
// person or a signal ended the wait. An error says why nothing is started any more:
// too many crashes, errLost once lost is closed, or errDown.
func (f *Foreground) pause(name string, c *crashes, how string, ran time.Duration, lost, down <-chan struct{}) (again bool, err error) {
	select {
	case <-lost:
		return false, errLost
	default:
	}
	wait, err := c.again(ran)
	if err != nil {
		return false, fmt.Errorf("%s exited (%s): %w", name, how, err)
	}
	f.phase.Store(inStart) // Ctrl-C ends the launcher
	if f.tty.out >= 0 && f.tty.foreground() {
		f.put(os.Stdout, normal) // the crashed program may have left Ctrl-C as text
	}
	f.Warn(Good(fmt.Sprintf("%s exited (%s); restarting in %s (attempt %d/%d) — Ctrl-C to stop", name, how, spoken(wait), c.failed, failMost)))
	select {
	case <-time.After(wait):
		return f.ctx.Err() == nil, nil
	case <-f.ctx.Done():
		return false, nil
	case <-lost:
		return false, errLost
	case <-down:
		return false, errDown
	}
}

// waitToRestart is pause for a session on the bus: its name, its record and the locks
// stay its own meanwhile, and its messages wait.
func (f *Foreground) waitToRestart(held *Held, c *crashes, how string, ran time.Duration, lost, down <-chan struct{}) (again bool, err error) {
	held.Fresh()
	again, err = f.pause(held.known(), c, how, ran, lost, down)
	switch {
	case errors.Is(err, errLost), errors.Is(err, errDown):
		return false, held.notAgain(err)
	case !again:
		return false, err
	}
	ctx, enough := context.WithCancel(f.ctx)
	defer enough()
	go func() { // nobody waits for the bus once this has ended
		select {
		case <-lost:
		case <-down:
		case <-ctx.Done():
		}
		enough()
	}()
	// A server of the runtime outlives the crash, and its bus tools with it: they read
	// the inbox, and may wait for any number of answers besides.
	served := held.Tools == ToolsServe || down != nil
	err = held.stillOurs(ctx, !served)
	select { // a take-over meanwhile is why, whatever the bus said
	case <-lost:
		return false, held.notAgain(errLost)
	case <-down:
		return false, held.notAgain(errDown)
	default:
	}
	switch {
	case f.ctx.Err() != nil:
		return false, nil
	case err != nil:
		return false, fmt.Errorf("not started again: %w; %s", err, held.resuming())
	}
	return true, nil
}

func (h *Held) notAgain(why error) error {
	if errors.Is(why, errLost) {
		return errors.New("not started again: " + h.takenOver() + "; under another name, " + h.resuming())
	}
	return fmt.Errorf("%w; %s", why, h.resuming())
}

// stillOurs asks the bus before the session is started again: its record is there,
// its token still speaks as it, and with unread nobody reads it any more. The
// crashed program's own bus tools get a moment to stop. A bus that does not
// answer, or not soon, says nothing against the start.
func (h *Held) stillOurs(ctx context.Context, unread bool) error {
	name := h.known()
	unsure := func(err error) error {
		var no *busclient.Refusal
		if errors.As(err, &no) && !busclient.AwayStatus(no.Status) {
			return err
		}
		if ctx.Err() == nil {
			h.Warn("the bus does not answer; " + name + " is started again without asking it")
		}
		return nil
	}
	for end := time.Now().Add(oldFaceWait); ; {
		asked, cancel := context.WithTimeout(ctx, resetBusWait)
		text, err := h.Owner.Lookup(asked, name)
		cancel()
		var no *busclient.Refusal
		if errors.As(err, &no) && no.Status == http.StatusNotFound {
			return errors.New(name + " is no longer on the bus")
		} else if err != nil {
			return unsure(err)
		}
		var r protocol.Record
		if err := json.Unmarshal(text, &r); err != nil {
			return err
		}
		if !unread || r.Readers == nil || *r.Readers == 0 {
			break
		}
		if time.Now().After(end) {
			return errors.New("another program reads " + name)
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return nil
		}
	}
	asked, cancel := context.WithTimeout(ctx, resetBusWait)
	defer cancel()
	if you, err := h.Self.Who(asked); err != nil {
		if err = unsure(err); err != nil {
			return fmt.Errorf("the bus no longer accepts the login of %s: %w", name, err)
		}
	} else if you != name {
		return errors.New("the login of " + name + " is no longer its own")
	}
	return nil
}

// lostOnce is Held.Lost, and what it closes.
func lostOnce() (func(), <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	return cancel, ctx.Done()
}
