package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"cmp"
	"github.com/parf/ai-agent-bus/internal/busclient"
)

// runPeer is a whole Go launcher in a process of its own, with the stand-in
// Claude of the test.
func runPeer(url string) {
	time.AfterFunc(time.Minute, func() { os.Exit(3) })
	f := NewForeground()
	dir := os.Getenv("RUN_DIR")
	// Holds a step up: it says that it is there, and goes on when it is told to.
	hold := func(step string) {
		if os.Getenv("RUN_HOLD") == step {
			at := filepath.Join(os.Getenv("HOME"), step)
			os.WriteFile(at, []byte("1"), 0o600)
			for _, err := os.Stat(at + ".go"); err != nil; _, err = os.Stat(at + ".go") {
				time.Sleep(5 * time.Millisecond)
			}
		}
	}
	pass = func(l *Locks, key, offer string) (int, error) { hold("passing"); return l.Pass(key, offer) }
	startClaude = func(cmd *exec.Cmd) error { err := cmd.Start(); hold("started"); return err }
	dial := func(_, token string) (*busclient.Client, error) {
		return busclient.New(busclient.Options{Addr: url, Token: token})
	}
	if os.Getenv("RUN_PLAIN") != "" {
		_, why := FindBus(os.Getenv) // as every launcher does
		if why == nil {
			os.Exit(9) // the start with a bus
		}
		options, err := ParseOptions(os.Args[1:])
		cwd, err2 := Enter(".")
		p, err3 := PlainClaude(options, cwd, []string{os.Getenv("CLAUDE_BIN")}, options.Args, os.Environ(), os.Getenv("HOME"))
		if err = errors.Join(err, err2, err3); err != nil {
			f.Warn(err.Error())
			f.Close()
			os.Exit(1)
		}
		if p.Options.Restart > 0 {
			p.Options.Restart = 100 * time.Millisecond
		}
		code := f.RunPlain(p, why)
		f.Close()
		os.Exit(code)
	}
	b, err := OpenBindings(dir, cmp.Or(os.Getenv("RUN_RUNTIME"), "claude"))
	l, err2 := OpenLocks(b)
	owner, err3 := dial("", os.Getenv("AGENT_BUS_TOKEN"))
	if err != nil || err2 != nil || err3 != nil {
		panic("no launcher")
	}
	cwd, _ := os.Getwd()
	c := &Claim{Owner: owner, Dial: dial, Locks: l, Bindings: b, Runs: filepath.Join(dir, "runs"), Ready: func(context.Context) error { return nil },
		Runtime: cmp.Or(os.Getenv("RUN_RUNTIME"), "claude"), Cwd: cwd, Addr: url}
	args, err := c.Begin(os.Args[1:], os.Environ())
	var claude *Claude
	if err == nil {
		claude, err = NewClaude(c, []string{os.Getenv("CLAUDE_BIN")}, args, os.Environ(), nil, os.Getenv("HOME"))
	}
	code := 1
	if err != nil {
		f.Warn(errors.Join(err, l.Close()).Error())
	} else {
		var runtime Runtime = claude
		if os.Getenv("RUN_RESTART") != "" { // the shortest wait that can be asked for is a second
			c.Options.Restart = 100 * time.Millisecond
			restartTimes.most = 200 * time.Millisecond
			if os.Getenv("RUN_RESTART") == "slow" {
				c.Options.Restart, restartTimes.most = time.Minute, time.Minute
			}
		}
		if own := os.Getenv("RUN_OWN"); own != "" {
			ownProgram = func() string { return own }
		}
		if os.Getenv("RUN_READERS") != "" {
			readerTimes.every, readerTimes.most = 20*time.Millisecond, 200*time.Millisecond
		}
		if when := os.Getenv("RUN_SERVER"); when != "" {
			server := &served{Claude: claude, when: when, down: make(chan struct{}), locks: l}
			runtime, heard = server, func(m Message) { server.note("has " + m.ID) }
		}
		code = f.Run(c, "/face", runtime)
	}
	f.Close()
	os.Exit(code)
}

// served is Claude with a stand-in for a server beside it, which dies when it is
// told to. $HOME/server says what was asked of it.
type served struct {
	*Claude
	when  string
	down  chan struct{}
	locks *Locks
	place Place
}

func (s *served) note(line string) {
	f, _ := os.OpenFile(filepath.Join(os.Getenv("HOME"), "server"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	defer f.Close()
	f.WriteString(line + "\n")
}

func (s *served) die(when string) {
	if s.when == when {
		close(s.down)
	}
}

func (s *served) Open(ctx context.Context, place Place) error {
	s.note("open " + strings.Join(place.Settings, " "))
	s.place = place
	if err := place.Rebind(night); err == nil {
		return errors.New("a session without a name got a conversation")
	}
	switch s.when {
	case "never ready":
		return errors.New("the server is not ready")
	case "slow":
		s.note("waits")
		<-ctx.Done()
		return ctx.Err()
	}
	s.die("open")
	return nil
}

func (s *served) New(ctx context.Context, old string) (Session, error) {
	session, err := s.Claude.New(ctx, old)
	if old != "" {
		s.note("new after " + old)
		s.die("reset")
	}
	return session, err
}

func (s *served) Command(session Session, settings []string, first bool) (*exec.Cmd, error) {
	if settings != nil && s.when == "run" {
		time.AfterFunc(300*time.Millisecond, func() { s.die("run") })
	}
	if settings != nil && s.when == "late" { // it tells its conversation only now
		time.AfterFunc(300*time.Millisecond, func() {
			env, err := s.env()
			if err != nil {
				s.note(err.Error())
				return
			}
			r, _ := http.NewRequest(http.MethodPost, env["AGENT_BUS_CONTROL_ADDR"]+"/bind", strings.NewReader(`"`+night+`"`))
			r.Header.Set("Authorization", "Bearer "+env["AGENT_BUS_CONTROL_TOKEN"])
			a, err := http.DefaultClient.Do(r)
			if err != nil {
				s.note(err.Error())
				return
			}
			defer a.Body.Close()
			says, _ := io.ReadAll(a.Body)
			s.note(string(says))
		})
	}
	return s.Claude.Command(session, settings, first)
}

func (s *served) Tools() Tools {
	if s.when == "tools serve on" {
		return ToolsServe
	}
	return s.Claude.Tools()
}

// Answers has the end wait for no message that is with the runtime already.
func (s *served) Answers() time.Duration {
	if s.when == "deliver" {
		return time.Millisecond
	}
	return 0
}

// Deliver takes nothing before $HOME/free is there. With $HOME/hangs it says nothing
// before it is told to stop.
func (s *served) Deliver(ctx context.Context, session string, m Message) error {
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), "hangs")); err == nil {
		s.note("hangs")
		<-ctx.Done()
		return ErrUnknown
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), "free")); err != nil {
		s.note("not now, " + session)
		return ErrNotNow
	}
	s.note("took " + m.ID + " in " + session)
	return nil
}

// env is the session's file, where its setting says that it is.
func (s *served) env() (env map[string]string, err error) {
	path, _ := strings.CutPrefix(s.place.Settings[0], "AGENT_BUS_SESSION_FILE=")
	text, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(text, &env)
	}
	return env, err
}

func (s *served) Bind(sent []byte) (string, error) {
	var id string
	if err := json.Unmarshal(sent, &id); err != nil {
		return "", err
	}
	return "bound", s.place.Rebind(id)
}

func (s *served) Down() <-chan struct{} { return s.down }

func (s *served) Close() error {
	if s.locks.Holds(nameLock(mine)) {
		s.note("close, the name still locked")
	} else {
		s.note("close")
	}
	return nil
}

func TestTheExitCode(t *testing.T) {
	quit := func(code int) syscall.WaitStatus { return syscall.WaitStatus(code << 8) }
	for _, c := range []struct {
		claude        syscall.WaitStatus
		told, stopped bool
		want          int
	}{
		{quit(0), false, false, 0}, {quit(7), false, false, 7},
		{syscall.WaitStatus(syscall.SIGINT), false, false, 130}, {syscall.WaitStatus(syscall.SIGHUP), false, false, 143}, {syscall.WaitStatus(syscall.SIGKILL), false, false, 143},
		{quit(0), false, true, 0}, {quit(7), false, true, 7}, // it quit just before
		{syscall.WaitStatus(syscall.SIGHUP), false, true, -1}, // the terminal was closed
		{quit(0), true, true, -1}, {syscall.WaitStatus(syscall.SIGKILL), true, true, -1},
	} {
		if got := exitCode(c.claude, c.told, c.stopped); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}
}

// A name that was passed on is not this start's to drop, though it made it.
func TestANameThatIsGoneIsNotGivenBack(t *testing.T) {
	for _, gone := range []bool{false, true} {
		o := newOffice(t)
		b := o.begin("s", "")
		n, err := b.Take(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if gone {
			if err := b.Locks.Unlock(nameLock(n.Name)); err != nil {
				t.Fatal(err)
			}
		}
		b.Abandon(nil)
		if _, there := o.records()[n.Name]; there != gone {
			t.Errorf("gone %v: registered %v", gone, there)
		}
		n.Bus.Close()
		b.Locks.Close()
	}
}
