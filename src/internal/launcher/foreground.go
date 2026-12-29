package launcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/version"
)

// The exit codes of a launcher that a signal ends.
var endCodes = map[os.Signal]int{syscall.SIGINT: 130, syscall.SIGTERM: 143, syscall.SIGHUP: 129, syscall.SIGQUIT: 131}

const (
	claudeEndWait = 1500 * time.Millisecond // from TERM to KILL
	lastWords     = 500 * time.Millisecond  // for lines that a stopped terminal does not take
)

// What the launcher is doing decides what Ctrl-C means.
const (
	inStart  int32 = iota // ends the start; a second one, its waits for the bus too
	inClaude              // is Claude's alone
	inEnd                 // changes nothing any more
)

// Foreground is a launcher in its terminal: it takes the signals, runs Claude
// there and cleans up once.
type Foreground struct {
	ctx     context.Context // ends with the first signal that ends the launcher
	cancel  context.CancelFunc
	hurry   context.Context // ends with one more Ctrl-C before Claude runs
	rush    context.CancelFunc
	signals chan os.Signal
	phase   atomic.Int32
	code    atomic.Int32 // of that signal
	tty     terminal
	saying  sync.RWMutex
	mute    bool // lines is closed
	lines   chan line
	flushed chan struct{}
	close   sync.Once
}

type line struct {
	to    io.Writer
	text  string
	wrote chan struct{} // closed in its turn, instead of a text; or nil
}

// NewForeground takes the signals from now on, to the program's end. HUP and INT
// stay ignored, for Claude too, when this program was started to ignore them:
// nohup and a shell's background jobs ask for that. TERM and QUIT always end it.
func NewForeground() *Foreground {
	f := &Foreground{signals: make(chan os.Signal, 8), lines: make(chan line, 64), flushed: make(chan struct{})}
	f.ctx, f.cancel = context.WithCancel(context.Background())
	f.hurry, f.rush = context.WithCancel(context.Background())
	// A closed pipe behind the screen would end a Go program without its clean-up.
	for _, s := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGPIPE} {
		if (s == syscall.SIGHUP || s == syscall.SIGINT) && signal.Ignored(s) {
			continue
		}
		signal.Notify(f.signals, s)
	}
	f.tty = openTerminal(os.Stdin, os.Stdout)
	go f.listen()
	go f.write()
	return f
}

func (f *Foreground) listen() {
	for s := range f.signals {
		code, ends := endCodes[s]
		phase := f.phase.Load()
		switch {
		case !ends, phase == inEnd, s == syscall.SIGINT && phase == inClaude:
		case f.code.CompareAndSwap(0, int32(code)):
			f.cancel()
		case s == syscall.SIGINT:
			f.rush() // no exit here: Claude may just have started, and the session's file is there
		}
	}
}

// Warn says one line. It never waits: a terminal that was stopped with Ctrl-S
// must not hold up the session's end. A terminal set to `stty tostop` stops the
// whole launcher at a line from the background, as it does any program there; its
// locks stay until it goes on.
//
// Its square is orange. A line that Good made is green, and goes to stdout.
func (f *Foreground) Warn(line string) {
	if good, ok := strings.CutPrefix(line, goodNews); ok {
		f.say(os.Stdout, "32", good)
		return
	}
	f.say(os.Stderr, "38;5;208", line)
}

// Fail says what ends the session, or a part of it, with a red square.
func (f *Foreground) Fail(line string) { f.say(os.Stderr, "31", line) }

func (f *Foreground) say(to *os.File, colour, line string) {
	if os.Getenv("NO_COLOR") == "" && isTerminal(to) {
		f.put(to, "\x1b["+colour+"m\u25a0\x1b[0m \x1b[1magent-bus\x1b[0m: \x1b[90m"+line+"\x1b[0m\n")
		return
	}
	f.put(to, "agent-bus: "+line+"\n")
}

// Good is line for a Warn function that reaches the person: nothing to act on.
func Good(line string) string { return goodNews + line }

const goodNews = "\x06" // no text of a person or a program begins with it

func (f *Foreground) put(to io.Writer, text string) {
	f.saying.RLock()
	defer f.saying.RUnlock()
	if f.mute { // a request that came at the very end
		return
	}
	select {
	case f.lines <- line{to: to, text: text}:
	default: // nobody has read the last 64
	}
}

func (f *Foreground) write() {
	defer close(f.flushed)
	for l := range f.lines {
		if l.wrote != nil {
			close(l.wrote)
			continue
		}
		io.WriteString(l.to, l.text)
	}
}

// said waits until every line so far is written, but no longer than lastWords: a
// terminal that was stopped with Ctrl-S holds nothing up.
func (f *Foreground) said() {
	f.saying.RLock()
	defer f.saying.RUnlock()
	if f.mute {
		return
	}
	enough, wrote := time.After(lastWords), make(chan struct{})
	select {
	case f.lines <- line{wrote: wrote}:
	case <-enough:
		return
	}
	select {
	case <-wrote:
	case <-enough:
	}
}

// Close is for the very end: a line after it is dropped. The signals stay taken, or
// one more Ctrl-C would end the program by itself and Claude's exit code be lost.
func (f *Foreground) Close() {
	f.close.Do(func() {
		f.phase.Store(inEnd)
		f.cancel()
		f.saying.Lock()
		f.mute = true
		close(f.lines)
		f.saying.Unlock()
		select {
		case <-f.flushed:
		case <-time.After(lastWords):
		}
	})
}

// Run is a session from its claim to its end, and gives the launcher's exit
// code. claim is ready but for Session, Saved and Warn, which are set here, and Run
// closes its Locks. face is what the session's file names as its MCP face, or BusTools.
//
// A reset ends the runtime's program alone, and starts it again in a new conversation.
// With --restart a program that crashes is started again in the same one.
//
// However the session ends, this is the order: no more requests, the program, the
// control address, the runtime, the locks, the run directory, the tab. The name stays registered.
func (f *Foreground) Run(claim *Claim, face string, runtime Runtime) int {
	claim.Warn, claim.hurry = f.Warn, f.hurry
	home, _ := os.UserHomeDir()
	tab := OpenTab(claim.Runtime, claim.Cwd, home, f.tty.out >= 0, os.Getenv, func(text string) { f.put(os.Stdout, text) })
	if claim.Account > 0 {
		tab.Account(claim.Account)
	}
	code, err := f.session(claim, face, runtime, tab)
	tab.Close()
	f.phase.Store(inEnd)
	if err != nil {
		f.Fail(err.Error())
	}
	if code < 0 {
		code = int(f.code.Load())
	}
	return code
}

// session is Run without its last words. A code below 0 leaves it to the signal.
func (f *Foreground) session(claim *Claim, face string, runtime Runtime, tab *Tab) (code int, err error) {
	dir := ""
	defer func() {
		err = errors.Join(err, claim.Locks.Close())
		if dir != "" {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	// The program has not run.
	fail := func(err error) (int, error) {
		stopped := f.ctx.Err() != nil
		if stopped {
			err = errors.New("stopped")
		}
		err = claim.Abandon(err)
		if stopped && claim.taken == "" {
			return -1, nil // the person knows
		} else if stopped {
			return -1, err
		}
		return 1, err
	}
	if dir, err = NewRun(claim.Runs, claim.Runtime); err != nil {
		return fail(err)
	}
	lose, lost := lostOnce()
	defer lose()
	held := &Held{Owner: claim.Owner, Locks: claim.Locks, Bindings: claim.Bindings, AskAI: claim.AskAI, Dir: dir, Cwd: claim.Cwd, Warn: f.Warn, Lost: lose, Fresh: func() { tab.State(MarkNone) }, New: runtime.New, Give: runtime.Deliver, Tools: runtime.Tools()}
	if of, ok := runtime.(Answering); ok {
		held.Answers = of.Answers()
	}
	defer func() { err = errors.Join(err, runtime.Close()) }()
	direct := loopbackDirect(os.Environ())
	var tools, path string
	if claim.AskAI {
		tools = os.Getenv("ASK_AI_CLI")
	} else {
		tools, path, err = busTools(f.ctx, ClaudeEnv(os.Environ(), nil), claim.Runtime, version.String, dir, f.Warn) // without a token
	}
	if err != nil {
		return fail(err)
	}
	if path != "" {
		direct = append(direct, "PATH="+path)
	}
	if face == BusTools {
		face = tools
	}
	place := Place{Tools: tools, State: tab.State, Settings: append([]string{"AGENT_BUS_SESSION_FILE=" + held.File(), "AGENT_BUS_ADDR=" + claim.Addr, lightRelease + "=" + version.String}, direct...), Rebind: held.Rebind}
	if _, err := claim.Owner.Who(f.ctx); err != nil { // else a server would run already, with a conversation that nobody asked for
		return fail(err)
	}
	if err := runtime.Open(f.ctx, place); err != nil {
		return fail(err)
	}
	if err := claim.pick(f.ctx, runtime); err != nil {
		return fail(err)
	}
	_, held.NoReset = runtime.Command(claim.Session, nil, false)
	if of, ok := runtime.(interface{ NoReset() error }); ok { // it can be started again, and yet not in a new conversation
		held.NoReset = of.NoReset()
	}
	named, err := claim.Take(f.ctx)
	if err != nil {
		return fail(err)
	}
	held.Session, held.Base, held.Self = claim.Session.ID, named.Base, named.Bus // nobody asks for them before Hold
	held.Label, held.Start = named.Label, claim
	held.Renamed = func(name, label string) { tab.Bus(name); tab.Label(&label) }
	defer func() { held.Self.Close() }() // a rename changes it
	held.Mover, _ = runtime.(Mover)
	held.Account = tab.Account
	var naming *titles
	if of, ok := runtime.(Titled); ok && !claim.AskAI {
		naming = &titles{of: of, own: ownTitle(claim.Runtime, claim.Explicit, named), warn: f.Warn, label: tab.Label}
		if claim.Untitled {
			naming.own, naming.over = "", true
		}
		naming.begin(claim.Session.Title)
	}
	held.Titles = naming
	var bind func([]byte) (string, error)
	if b, ok := runtime.(Binder); ok {
		bind = b.Bind
	} else if c, ok := runtime.(*Claude); ok {
		bind = func(sent []byte) (string, error) { return held.bindBackground(c, sent) }
	}
	var state func([]byte)
	hooked, reports := runtime.(Hooked)
	if reports = reports && tab.active; reports {
		state = func(sent []byte) {
			if mark, changes := hooked.State(sent); changes {
				tab.State(mark)
			}
		}
	}
	control, err := Serve(Answers{held.HandOver, held.Arm, held.Commit, held.Deliver, f.Warn, tab.Label, state, bind, held.Rename, held.Fork})
	if err != nil {
		return fail(err)
	}
	defer control.Close()
	defer held.nameHeld()
	defer held.End()
	env := claim.SessionEnv(named, os.Environ(), held.File(), face)
	if held.Mover != nil && !claim.AskAI {
		env["AGENT_BUS_RESET_ACCOUNT"] = "1" // ab_reset takes an account only then
	}
	control.Tell(env)
	tab.Bus(named.Name)
	if claim.AskAI {
		label := "Ask AI · Claude"
		tab.Label(&label)
	}
	labels, _ := tab.Label(nil)
	env["AGENT_BUS_TAB_LABEL"] = labels.Recommended
	if err := held.Hold(named.Name, env); err != nil {
		return fail(err)
	}
	f.Warn(Good(oneLine(named.Label) + " → " + named.Name))
	around := append(tab.Env(), direct...)
	if reports {
		hooked.Hook(control.addr)
		around = append(around, control.StateEnv())
	}
	program := called(claim.Runtime)
	var startTools func(context.Context) error
	if of, ok := runtime.(ToolStarter); ok {
		startTools = of.StartTools
	}
	failures := crashes{first: claim.Options.Restart}
	for session, first := claim.Session, true; ; first = false {
		if naming != nil {
			naming.look(f.ctx, session.ID)
		}
		cmd, err := runtime.Command(session, slices.Concat(held.settings(), around), first)
		if err != nil && first {
			held.End()
			return fail(err)
		} else if err != nil {
			return 1, err
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		following, enough := context.WithCancel(f.ctx)
		var followed sync.WaitGroup
		if naming != nil {
			followed.Go(func() { naming.follow(following, held.conversation) })
		}
		if !claim.AskAI {
			followed.Go(func() { held.watchReaders(following, startTools, tab.Deaf) })
		}
		began := time.Now()
		tab.Again()
		run := f.program(cmd, held.running(), runtime.Down(), held.End)
		enough()
		held.exited() // first: those below can be waiting for a rename
		followed.Wait()
		reset := held.stopped()
		switch {
		case !run.started && first:
			held.End()
			return fail(run.err)
		case f.ctx.Err() != nil && (!run.started || run.reset):
			return -1, nil
		case !run.started && !errors.Is(run.err, errDown) && failures.first > 0: // an update may be replacing its file
			again, err := f.waitToRestart(held, &failures, "it did not start: "+oneLine(run.err.Error()), 0, lost, runtime.Down())
			if again {
				session = Session{ID: held.conversation()}
				continue
			}
			if f.ctx.Err() != nil {
				return -1, nil
			}
			return 1, err
		case !run.started:
			return 1, fmt.Errorf("%s did not start again: %w; %s", program, run.err, held.resuming())
		case run.err != nil:
			return 1, fmt.Errorf("%w; %s", run.err, held.resuming())
		case reset == nil && run.code != 0 && failures.first > 0 && f.ctx.Err() == nil:
			again, err := f.waitToRestart(held, &failures, ended(cmd, run.code), time.Since(began), lost, runtime.Down())
			if again {
				session = Session{ID: held.conversation()}
				continue
			}
			if f.ctx.Err() != nil {
				return -1, nil
			}
			return run.code, err
		case reset == nil || f.ctx.Err() != nil:
			return run.code, nil
		case run.code == 0 && !run.reset:
			f.Warn(Good(held.known() + " quit before its reset; the reset is dropped"))
			return 0, nil
		}
		f.phase.Store(inStart) // Ctrl-C is the launcher's until the program runs
		old := held.conversation()
		if where, err := held.move(f.ctx); f.ctx.Err() != nil {
			return -1, nil
		} else if err != nil {
			f.Fail(fmt.Sprintf("reset of %s FAILED: %v; resuming the previous session %s%s, not a new one", held.known(), err, old, where))
		} else {
			why := ""
			if reset.reason != "" {
				why = " (" + reset.reason + ")"
			}
			if naming != nil {
				naming.moved(held.conversation())
			}
			f.Warn(Good(fmt.Sprintf("%s reset%s: new session %s, was %s%s", held.known(), why, held.conversation(), old, where)))
		}
		session = Session{ID: held.conversation()}
	}
}

// errDown is why a session ends whose runtime's server has died.
var errDown = errors.New("the server behind this session has stopped")

// ran is one run of the runtime's program.
type ran struct {
	code    int // the launcher's, or -1 for the code of the signal that ended it
	started bool
	reset   bool  // a reset has ended it
	err     error // why it did not start, or errDown
}

// startClaude is Cmd.Start, but for a test.
var startClaude = (*exec.Cmd).Start

// program runs cmd to its end, or until stop or down is closed. When a signal
// ends the launcher, or down does, end is called first; after a signal the code is -1.
func (f *Foreground) program(cmd *exec.Cmd, stop, down <-chan struct{}, end func()) ran {
	f.said() // the screen is the program's from here on
	if err := f.ctx.Err(); err != nil {
		return ran{err: err}
	}
	select {
	case <-down:
		return ran{err: errDown}
	default:
	}
	mode := f.tty.mode()
	if err := startClaude(cmd); err != nil {
		return ran{err: err}
	}
	f.phase.Store(inClaude) // a Ctrl-C just before ends the launcher, and Claude with it
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }() // its error is in the state
	quit := func() {
		cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(claudeEndWait):
			cmd.Process.Kill()
			<-done
		}
	}
	told, reset, died := false, false, error(nil)
	select {
	case <-done:
	case <-stop:
		reset = true
		quit()
	case <-down:
		died = errDown
		end()
		quit()
	case <-f.ctx.Done():
		select {
		case <-done: // both at one moment
		default:
			told = true
			end()
			quit()
		}
	}
	stopped := f.ctx.Err() != nil
	status, _ := cmd.ProcessState.Sys().(syscall.WaitStatus)
	f.tty.restore(mode, status.Signaled(), func(text string) { f.put(os.Stdout, text) })
	return ran{code: exitCode(status, told, stopped), started: true, reset: reset, err: died}
}

// exitCode is the launcher's after Claude's end, or -1 for the code of the signal
// that ended the launcher: when it has told Claude to end, or when one signal has
// killed both, as a closed terminal does. A Claude that quit by itself has its own.
func exitCode(claude syscall.WaitStatus, told, stopped bool) int {
	switch {
	case told, stopped && claude.Signaled():
		return -1
	case !claude.Signaled():
		return claude.ExitStatus()
	case claude.Signal() == syscall.SIGINT:
		return 130
	}
	return 143
}
