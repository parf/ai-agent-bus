package launcher

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"cmp"
	"encoding/json"
	"github.com/parf/ai-agent-bus/internal/version"
	"golang.org/x/sys/unix"
)

// screen is a launcher, today's or Go's, on a terminal of its own.
type screen struct {
	o      *office
	cmd    *exec.Cmd
	keys   *os.File // the terminal's other end
	tty    *os.File
	before unix.Termios
	home   string

	mu   sync.Mutex
	text bytes.Buffer
}

// open starts a launcher whose Claude is the shell script claude: $HOME/up is
// there once it runs, with its pid. shell, when set, is a script that starts the
// launcher as "$@".
func (o *office) open(kind, claude, shell string, env ...string) *screen {
	o.t.Helper()
	fatal := func(err error) {
		if err != nil {
			o.t.Helper()
			o.t.Fatal(err)
		}
	}
	s := &screen{o: o, home: o.t.TempDir()}
	keys, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0) // so that a read does not keep it open
	fatal(err)
	s.keys = os.NewFile(uintptr(keys), "ptmx")
	fatal(unix.IoctlSetPointerInt(keys, unix.TIOCSPTLCK, 0))
	n, err := unix.IoctlGetInt(keys, unix.TIOCGPTN)
	fatal(err)
	s.tty, err = os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|syscall.O_NOCTTY, 0)
	fatal(err)
	s.before = s.mode()
	bin := filepath.Join(s.home, "claude")
	fatal(writeProgram(bin, "#!/bin/sh\n[ \"$1\" = plugin ] && exit 0\nprintf '%s\\n' \"$@\" > '"+s.home+"/args'; cut -d' ' -f22 /proc/$$/stat > '"+s.home+"/born'; echo $$ > '"+s.home+"/pid'; mv '"+s.home+"/pid' '"+s.home+"/up'\n"+claude+"\n"))
	args := []string{os.Args[0]}
	if kind == "today" {
		args = []string{"bun", "--no-install", "--preload", "../../launchers/bus-guard.ts", "../../launchers/launcher.ts", "claude"}
	}
	if shell != "" {
		args = append([]string{"sh", "-c", shell, "sh"}, args...)
	}
	s.cmd = exec.Command(args[0], args[1:]...)
	s.cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + s.home, "TMPDIR=" + s.home, "NO_COLOR=1", "TERM=dumb", "CLAUDE_BIN=" + bin,
		"XDG_STATE_HOME=" + strings.TrimSuffix(o.dir, "/agent-bus/sessions"), "XDG_RUNTIME_DIR=" + s.home, "RUN_DIR=" + o.dir,
		"AGENT_BUS_ADDR=" + o.URL, "AB_TEST_BUS=" + o.URL, "AGENT_BUS_TOKEN=" + o.token, "AGENT_BUS_NAME=" + mine}, env...)
	if kind != "today" {
		s.cmd.Env = append(s.cmd.Env, "RUN_PEER="+o.URL)
		if o.programs == "" { // one that is new enough
			fatal(os.Mkdir(filepath.Join(s.home, "bin"), 0o700))
			fatal(writeProgram(filepath.Join(s.home, "bin/agent-bus"), "#!/bin/sh\necho "+version.String+"\n"))
		}
		s.cmd.Env = append(s.cmd.Env, "PATH="+cmp.Or(o.programs, filepath.Join(s.home, "bin"))+":"+os.Getenv("PATH"))
	}
	s.cmd.Stdin, s.cmd.Stdout, s.cmd.Stderr = s.tty, s.tty, s.tty
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	fatal(s.cmd.Start())
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := s.keys.Read(buf)
			if err != nil {
				return
			}
			s.mu.Lock()
			s.text.Write(buf[:n])
			s.mu.Unlock()
		}
	}()
	o.t.Cleanup(func() {
		s.cmd.Process.Kill()
		if s.alive() {
			syscall.Kill(s.pid("up"), syscall.SIGKILL)
		}
		s.tty.Close()
		s.keys.Close()
	})
	return s
}

func (s *screen) mode() unix.Termios {
	mode, err := unix.IoctlGetTermios(int(s.tty.Fd()), getMode)
	if err != nil {
		s.o.t.Error(err)
		return unix.Termios{}
	}
	return *mode
}

func (s *screen) said() string { s.mu.Lock(); defer s.mu.Unlock(); return s.text.String() }

func (s *screen) pid(file string) int {
	text, _ := os.ReadFile(filepath.Join(s.home, file))
	n, _ := strconv.Atoi(strings.TrimSpace(string(text)))
	return n
}

// alive says whether Claude still runs, and not another process with its number.
func (s *screen) alive() bool {
	born, _ := os.ReadFile(filepath.Join(s.home, "born"))
	pid, since := s.pid("up"), strings.TrimSpace(string(born)) // "" while the next one writes it
	return pid > 0 && since != "" && startTime(pid) == since
}

// up waits for a file that the stand-in Claude writes, and gives the pid in it.
func (s *screen) up(file string) int {
	s.o.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if pid := s.pid(file); pid > 0 {
			return pid
		}
	}
	s.o.t.Fatalf("Claude never wrote %s; the screen: %s", file, s.said())
	return 0
}

// code waits for the launcher's end. -1 is one that a signal ended.
func (s *screen) code() int {
	s.o.t.Helper()
	done := make(chan struct{})
	go func() { s.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		state, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", s.cmd.Process.Pid))
		s.o.t.Fatalf("it goes on: %s; the screen: %s", state, s.said())
	}
	return s.cmd.ProcessState.ExitCode()
}

// left is what a launcher that has ended must not leave behind.
func (s *screen) left() {
	s.o.t.Helper()
	s.o.noLocks()
	if runs, _ := os.ReadDir(filepath.Join(s.o.dir, "runs")); len(runs) != 0 {
		s.o.t.Error("run directories:", runs)
	}
	if s.alive() {
		s.o.t.Error("Claude goes on")
	}
}

const raw = "stty raw -echo; printf '\\033[?1049h\\033[?25l'; "

func ready(file, then string) string {
	return "echo $$ > \"$HOME/" + file + ".new\"; mv \"$HOME/" + file + ".new\" \"$HOME/" + file + "\"; " + then
}

// Every way for a session to end, on a terminal, with both launchers.
func TestASessionsEnd(t *testing.T) {
	kill := func(s syscall.Signal) func(*screen, int) {
		return func(c *screen, _ int) { c.cmd.Process.Signal(s) }
	}
	for _, c := range []struct {
		name, claude string
		act          func(s *screen, claude int)
		code         int
		alone        bool // Go's only: today's does otherwise
	}{
		{"Claude quits", "exit 0", nil, 0, false},
		{"Claude fails", "exit 7", nil, 7, false},
		{"Claude quits with its terminal in raw mode", raw + "exit 0", nil, 0, true},
		{"Claude is killed", raw + ready("raw", "exec sleep 50"), func(_ *screen, pid int) { syscall.Kill(pid, syscall.SIGKILL) }, 143, true},
		{"Claude is killed, its terminal as it was", ready("raw", "exec sleep 50"), func(_ *screen, pid int) { syscall.Kill(pid, syscall.SIGKILL) }, 143, false},
		{"Claude ends itself with INT", ready("raw", "kill -INT $$; sleep 50"), nil, 130, false},
		{"Ctrl-C that ends Claude", ready("raw", "exec sleep 50"), func(s *screen, pid int) {
			// The shell before it can pass over a Ctrl-C between two commands.
			for name := ""; name != "sleep\n"; time.Sleep(time.Millisecond) {
				text, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
				if name = string(text); err != nil {
					break
				}
			}
			s.keys.Write([]byte{3})
		}, 130, false},
		{"Ctrl-C that Claude keeps", "trap 'sleep 0.3; exit 5' INT; " + ready("raw", "while :; do sleep 0.05; done"), func(s *screen, _ int) { s.keys.Write([]byte{3}) }, 5, false},
		{"Ctrl-C three times", "trap 'exit 0' INT; " + ready("raw", "while :; do sleep 0.05; done"), func(s *screen, _ int) {
			for range 3 {
				s.keys.Write([]byte{3})
				time.Sleep(5 * time.Millisecond)
			}
		}, 0, true},
		{"TERM", ready("raw", "exec sleep 50"), kill(syscall.SIGTERM), 143, false},
		{"HUP", ready("raw", "exec sleep 50"), kill(syscall.SIGHUP), 129, false},
		{"QUIT", ready("raw", "exec sleep 50"), kill(syscall.SIGQUIT), 131, true},
		{"TERM, and Claude quits well", "trap 'exit 0' TERM; " + ready("raw", "while :; do sleep 0.05; done"), kill(syscall.SIGTERM), 143, false},
		{"TERM, and Claude does not hear it", "trap '' TERM; " + ready("raw", "exec sleep 50"), kill(syscall.SIGTERM), 143, false},
		{"HUP twice", ready("raw", "exec sleep 50"), func(s *screen, pid int) { kill(syscall.SIGHUP)(s, pid); kill(syscall.SIGHUP)(s, pid) }, 129, false},
	} {
		for _, kind := range []string{"today", "go"} {
			if c.alone && kind == "today" {
				continue
			}
			t.Run(c.name+"/"+kind, func(t *testing.T) {
				t.Parallel()
				o := newOffice(t)
				o.dir = filepath.Join(o.dir, "agent-bus/sessions")
				s := o.open(kind, c.claude, "")
				began := time.Now()
				if c.act != nil {
					s.up("up")
					pid := s.up("raw")
					began = time.Now()
					c.act(s, pid)
				}
				if code := s.code(); code != c.code {
					t.Errorf("exit code %d, want %d; the screen: %s", code, c.code, s.said())
				}
				if strings.Contains(c.name, "does not hear") {
					if took := time.Since(began); took < claudeEndWait || took > claudeEndWait+3*time.Second {
						t.Error("KILL came after", took)
					}
				}
				s.left()
				if _, there := o.records()[mine]; !there {
					t.Error("the name is gone")
				}
				if s.mode() != s.before {
					t.Error("the terminal reads otherwise than before")
				}
			})
		}
	}
}

func (o *office) whole(t *testing.T) *office {
	o.t, o.dir = t, filepath.Join(o.dir, "agent-bus/sessions")
	return o
}

// made says whether a start's own name, not the one from AGENT_BUS_NAME, is there.
func (o *office) made() bool {
	cwd, _ := os.Getwd()
	for name := range o.records() {
		if strings.HasPrefix(name, AutomaticName("claude", cwd, "", nil)) {
			return true
		}
	}
	return false
}

func (s *screen) says(what string) {
	s.o.t.Helper()
	for end := time.Now().Add(10 * time.Second); !strings.Contains(s.said(), what); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			s.o.t.Fatalf("never said %q; the screen: %q", what, s.said())
		}
	}
}

// Only a killed Claude leaves its screen to the launcher.
func TestAKilledClaudesScreen(t *testing.T) {
	t.Parallel()
	for _, killed := range []bool{true, false} {
		o := newOffice(t).whole(t)
		claude := raw + "exit 9"
		if killed {
			claude = raw + ready("raw", "exec sleep 50")
		}
		s := o.open("go", claude, "")
		if killed {
			s.up("up")
			syscall.Kill(s.up("raw"), syscall.SIGKILL)
		}
		s.code()
		if killed {
			s.says(normal)
		} else if time.Sleep(50 * time.Millisecond); strings.Contains(s.said(), normal) {
			t.Error("a Claude that quit has its screen changed:", s.said())
		}
		if killed && s.mode() != s.before {
			t.Error("the terminal is still raw")
		}
	}
}

// In the background the terminal is another program's: a launcher that touched
// it would be stopped there and never clean up.
func TestALauncherInTheBackground(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	s := o.open("go", ready("raw", "exec sleep 50"), `set -m; "$@" & stty -echo; echo $$ > "$HOME/shell"; wait $!; echo $? > "$HOME/code.new"; mv "$HOME/code.new" "$HOME/code"; exec sleep 50`)
	s.up("up")
	claude := s.up("raw")
	s.up("shell")
	set := s.mode()
	if set == s.before {
		t.Fatal("the shell did not change the terminal")
	}
	syscall.Kill(claude, syscall.SIGKILL)
	if code := s.up("code"); code != 143 {
		t.Error("exit code", code)
	}
	if s.mode() != set || strings.Contains(s.said(), "\x1b") {
		t.Errorf("the shell's terminal was changed: %q", s.said())
	}
	s.left()
}

// Ctrl-S stops everything that is written; the end does not wait for it.
func TestAStoppedTerminalDoesNotHoldUpTheEnd(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	s := o.open("go", ready("raw", "exec sleep 50"), "")
	s.up("up")
	claude := s.up("raw")
	s.keys.Write([]byte{19}) // Ctrl-S
	time.Sleep(50 * time.Millisecond)
	began := time.Now()
	syscall.Kill(claude, syscall.SIGKILL)
	if code, took := s.code(), time.Since(began); code != 143 || took < lastWords || took > lastWords+3*time.Second {
		t.Error("exit code", code, "after", took)
	}
	s.left()
}

func TestWarnNeverWaits(t *testing.T) {
	f := &Foreground{lines: make(chan line, 1)}
	done := make(chan struct{})
	go func() { f.Warn("one"); f.Warn("two"); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("it waits for a terminal that takes nothing")
	}
}

// Nor does it end the program by itself once Close is through.
func TestTheSignalsStayTaken(t *testing.T) {
	f := NewForeground()
	t.Cleanup(func() { signal.Stop(f.signals) })
	f.Close()
	syscall.Kill(os.Getpid(), syscall.SIGINT)
	time.Sleep(50 * time.Millisecond)
	if f.code.Load() != 0 {
		t.Error("it changes the exit code")
	}
}

// A Ctrl-C that comes late, as the third of three that ended Claude, does not
// cut the clean-up short.
func TestALateCtrlCChangesNothing(t *testing.T) {
	f := NewForeground()
	t.Cleanup(func() { signal.Stop(f.signals) })
	defer f.Close()
	f.phase.Store(inEnd)
	f.signals <- syscall.SIGINT
	time.Sleep(50 * time.Millisecond)
	if code := f.code.Load(); code != 0 || f.ctx.Err() != nil {
		t.Error("it ends the launcher with", code)
	}
}

// The end goes in one order: when Claude is told, the launcher takes no request
// any more, but its address, its lock and its session's file are still there.
// Afterwards the address is gone.
func TestTheOrderOfTheEnd(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	s := o.open("go", `cp "$AGENT_BUS_SESSION_FILE" "$HOME/env"; trap 'echo 1 > "$HOME/told"; while ! [ -e "$HOME/go" ]; do sleep 0.02; done; exit 0' TERM; `+ready("raw", "while :; do sleep 0.02; done"), "")
	s.up("up")
	s.up("raw")
	env := fileEnv(t, filepath.Join(s.home, "env"))
	h := &holding{control: &Control{addr: env["AGENT_BUS_CONTROL_ADDR"]}}
	ask := func() (int, string) {
		return h.post("/take-over", "Bearer "+env["AGENT_BUS_CONTROL_TOKEN"], `{"name":"`+mine+`"}`)
	}
	if code, text := ask(); code != 409 || !strings.Contains(text, "nobody waits for it") {
		t.Error("while Claude runs:", code, text)
	}
	s.cmd.Process.Signal(syscall.SIGTERM)
	s.up("told")
	if code, text := ask(); code != 409 || !strings.Contains(text, "is ending; try again") {
		t.Error("while Claude ends:", code, text)
	}
	if _, err := os.Stat(env["AGENT_BUS_SESSION_FILE"]); err != nil {
		t.Error("Claude still runs without its file:", err)
	}
	l, err := OpenLocks(Bindings{dir: o.dir})
	if err != nil {
		t.Fatal(err)
	}
	if holder, err := l.Holder(nameLock(mine)); holder != s.cmd.Process.Pid || err != nil {
		t.Error("while Claude ends, the name is held by", holder, err)
	}
	if err := os.WriteFile(filepath.Join(s.home, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := s.code(); code != 143 {
		t.Error("exit code", code)
	}
	s.left()
}

// A closed terminal tells both, and nothing can be written any more.
func TestAClosedTerminal(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"today", "go"} {
		o := newOffice(t).whole(t)
		s := o.open(kind, ready("raw", "exec sleep 50"), "")
		s.up("up")
		s.up("raw")
		s.tty.Close()
		s.keys.Close()
		if code := s.code(); code != 129 {
			t.Errorf("%s: exit code %d", kind, code)
		}
		s.left()
	}
}

// What the launcher was told to ignore, it and Claude ignore.
func TestNohup(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	s := o.open("go", ready("raw", "exec sleep 50"), `trap "" HUP; exec "$@"`)
	s.up("up")
	claude := s.up("raw")
	s.cmd.Process.Signal(syscall.SIGHUP)
	syscall.Kill(claude, syscall.SIGHUP)
	time.Sleep(200 * time.Millisecond)
	if syscall.Kill(claude, 0) != nil {
		t.Error("Claude is gone")
	}
	s.cmd.Process.Signal(syscall.SIGTERM)
	if code := s.code(); code != 143 {
		t.Error("exit code", code)
	}
	s.left()
}

// TERM and QUIT end it also where they were ignored.
func TestAnIgnoredTerm(t *testing.T) {
	t.Parallel()
	for signal, want := range map[syscall.Signal]int{syscall.SIGTERM: 143, syscall.SIGQUIT: 131} {
		o := newOffice(t).whole(t)
		s := o.open("go", ready("raw", "exec sleep 50"), `trap "" TERM QUIT; exec "$@"`)
		s.up("raw")
		s.cmd.Process.Signal(signal)
		if code := s.code(); code != want {
			t.Error(signal, "gives", code)
		}
		s.left()
	}
}

// Before Claude runs, Ctrl-C ends the start and gives the new name back; a second
// one does not wait for the bus, but the locks and the files still go.
func TestCtrlCBeforeClaude(t *testing.T) {
	t.Parallel()
	for _, twice := range []bool{false, true} {
		o := newOffice(t).whole(t)
		o.fail("/token", 0, stallHow)
		s := o.open("go", "exit 0", "", "AGENT_BUS_NAME=")
		select {
		case <-o.stall:
		case <-time.After(20 * time.Second):
			t.Fatal("it never asked for the token:", s.said())
		}
		if twice {
			o.fail("/ls", 0, stallHow) // it cannot give the name back either
		}
		began := time.Now()
		s.keys.Write([]byte{3})
		if twice {
			time.Sleep(200 * time.Millisecond)
			s.keys.Write([]byte{3})
		}
		if code, took := s.code(), time.Since(began); code != 130 || took > time.Second {
			t.Errorf("twice %v: exit code %d after %v", twice, code, took)
		}
		o.fail("", 0, "")
		if s.pid("up") != 0 {
			t.Error("Claude ran")
		}
		if there := o.made(); there != twice {
			t.Errorf("twice %v: registered %v", twice, there)
		}
		s.left()
		if !twice {
			if strings.Contains(s.said(), "agent-bus:") {
				t.Error("it says what the person did:", s.said())
			}
		}
	}
}

// Two signals while Claude is just starting: it ends with the launcher, and the
// first one's code counts.
func TestTwoSignalsAtClaudesStart(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	s := o.open("go", "exec sleep 50", "", "RUN_HOLD=started")
	s.up("up")
	s.up("started")
	s.cmd.Process.Signal(syscall.SIGTERM)
	time.Sleep(50 * time.Millisecond)
	s.cmd.Process.Signal(syscall.SIGINT)
	time.Sleep(50 * time.Millisecond)
	s.goOn("started")
	if code := s.code(); code != 143 {
		t.Error("exit code", code)
	}
	s.left()
}

// goOn lets a launcher go on that RUN_HOLD holds up.
func (s *screen) goOn(step string) {
	s.o.t.Helper()
	if err := os.WriteFile(filepath.Join(s.home, step+".go"), nil, 0o600); err != nil {
		s.o.t.Fatal(err)
	}
}

// Claude quits in the middle of a hand-over: the launcher finishes it first.
func TestClaudeQuitsDuringAHandOver(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	old := o.open("go", "trap 'exit 0' USR1; "+ready("raw", "while :; do sleep 0.02; done"), "", "RUN_HOLD=passing")
	old.up("up")
	claude := old.up("raw")
	next := o.open("go", ready("raw", "exec sleep 50"), `exec "$@" --fresh --take-over`)
	old.up("passing")
	syscall.Kill(claude, syscall.SIGUSR1)
	for end := time.Now().Add(10 * time.Second); old.alive() && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	l, err := OpenLocks(Bindings{dir: o.dir})
	if err != nil {
		t.Fatal(err)
	}
	if holder, err := l.Holder(nameLock(mine)); holder != old.cmd.Process.Pid || err != nil {
		t.Error("in the middle, the name is held by", holder, err)
	}
	if runs, _ := os.ReadDir(filepath.Join(o.dir, "runs")); len(runs) != 2 {
		t.Error("in the middle, run directories:", runs)
	}
	old.goOn("passing")
	next.up("raw")
	if code := old.code(); code != 0 {
		t.Error("exit code", code)
	}
	old.says(mine + " was taken over by another session (--take-over)")
	if holder, err := l.Holder(nameLock(mine)); holder != next.cmd.Process.Pid || err != nil {
		t.Error("afterwards, the name is held by", holder, err)
	}
	next.cmd.Process.Signal(syscall.SIGTERM)
	next.code()
	next.left()
}

// Without Claude the start fails and gives the name back, also when nobody can
// read why.
func TestAStartWithoutClaude(t *testing.T) {
	t.Parallel()
	broken := `mkfifo "$HOME/p"; true < "$HOME/p" & exec 4>"$HOME/p"; wait; exec "$@" 2>&4`
	for _, shell := range []string{"", broken, `"$@" </dev/null`} {
		o := newOffice(t).whole(t)
		s := o.open("go", "exit 0", shell, "CLAUDE_BIN=/nonexistent/claude", "AGENT_BUS_NAME=")
		if code := s.code(); code != 1 {
			t.Errorf("%q: exit code %d", shell, code)
		}
		if shell != broken {
			s.says("/nonexistent/claude")
		}
		s.left()
		if o.made() {
			t.Errorf("%q: the name stays", shell)
		}
	}
}

// Of launchers that want one name at once, one gets it.
func TestLaunchersAtOneInstant(t *testing.T) {
	t.Parallel()
	for _, kinds := range [][]string{{"go", "go"}, {"today", "go"}, {"go", "today"}} {
		o := newOffice(t).whole(t)
		var all []*screen
		for _, kind := range kinds {
			all = append(all, o.open(kind, ready("raw", "exec sleep 50"), ""))
		}
		runs := 0
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			runs = 0
			ended := 0
			for _, s := range all {
				if s.pid("raw") > 0 {
					runs++
				}
				if strings.Contains(s.said(), "already launched") {
					ended++
				}
			}
			if runs+ended == 2 {
				break
			}
		}
		if runs != 1 {
			t.Errorf("%v: %d run: %q, %q", kinds, runs, all[0].said(), all[1].said())
		}
		for _, s := range all {
			s.cmd.Process.Signal(syscall.SIGTERM)
			s.code()
		}
		all[0].left()
	}
}

// One launcher is killed. Its Claude goes on; the next launcher of either kind
// takes the name once Claude is gone.
func TestAfterAKilledLauncher(t *testing.T) {
	t.Parallel()
	for _, kinds := range [][2]string{{"go", "today"}, {"today", "go"}, {"go", "go"}} {
		o := newOffice(t).whole(t)
		// A shell leads the terminal, as it does a person's: else the terminal hangs up on Claude.
		first := o.open(kinds[0], ready("raw", "exec sleep 50"), `"$@" & echo $! > "$HOME/launcher"; wait $!; echo $$ > "$HOME/gone"; exec sleep 50`)
		first.up("up")
		claude := first.up("raw")
		syscall.Kill(first.up("launcher"), syscall.SIGKILL)
		first.up("gone")
		time.Sleep(50 * time.Millisecond)
		if syscall.Kill(claude, 0) != nil {
			t.Error("Claude went with its launcher")
		}
		syscall.Kill(claude, syscall.SIGKILL)
		next := o.open(kinds[1], "exit 6", "")
		if code := next.code(); code != 6 {
			t.Errorf("%v: %d, %s", kinds, code, next.said())
		}
		l, err := OpenLocks(Bindings{dir: o.dir})
		if err != nil {
			t.Fatal(err)
		}
		if holder, err := l.Holder(nameLock(mine)); holder != 0 || err != nil {
			t.Error(kinds, holder, err)
		}
	}
}

// A whole Go launcher whose name is taken over: its Claude goes on in its
// terminal, and at its end it touches nothing of the new session. Also when its
// terminal was stopped with Ctrl-S.
func TestAWholeSessionIsTakenOver(t *testing.T) {
	t.Parallel()
	for _, stopped := range []bool{false, true} {
		for _, kind := range []string{"today", "go"} {
			o := newOffice(t).whole(t)
			old := o.open("go", "trap 'exit 4' USR1; "+ready("raw", "while :; do sleep 0.05; done"), "")
			old.up("up")
			claude := old.up("raw")
			if stopped {
				old.keys.Write([]byte{19})
				time.Sleep(50 * time.Millisecond)
			}
			next := o.open(kind, ready("raw", "exec sleep 50"), `exec "$@" --fresh --take-over`)
			next.up("up")
			next.up("raw")
			if syscall.Kill(claude, 0) != nil {
				t.Error("the old Claude is gone")
			}
			if stopped {
				old.keys.Write([]byte{17})
			}
			old.says(mine + " was taken over by another session (--take-over)")
			if stopped {
				old.keys.Write([]byte{19})
			}
			syscall.Kill(claude, syscall.SIGUSR1)
			if code := old.code(); code != 4 {
				t.Errorf("%s: exit code %d", kind, code)
			}
			l, err := OpenLocks(Bindings{dir: o.dir})
			if err != nil {
				t.Fatal(err)
			}
			if holder, err := l.Holder(nameLock(mine)); holder != next.cmd.Process.Pid || err != nil {
				t.Errorf("%s: held by %d, %v", kind, holder, err)
			}
			next.cmd.Process.Signal(syscall.SIGTERM)
			next.code()
			next.left()
		}
	}
}

// args are what Claude was started with.
func (s *screen) args() []string {
	s.o.t.Helper()
	s.up("up")
	text, err := os.ReadFile(filepath.Join(s.home, "args"))
	if err != nil {
		s.o.t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(text), "\n"), "\n")
}

// transcripts are two conversations of this directory in a home that launchers
// share; the first is the newest.
func transcripts(t *testing.T) (env string) {
	t.Helper()
	home := t.TempDir()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := ProjectDir(home, cwd)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{night, morning} {
		file := filepath.Join(dir, id+".jsonl")
		if err := os.WriteFile(file, []byte(`{"type":"custom-title","customTitle":"`+[]string{"night", "morning"}[i]+`"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-time.Duration(i+1) * time.Hour)
		if err := os.Chtimes(file, at, at); err != nil {
			t.Fatal(err)
		}
	}
	return "CLAUDE_CONFIG_DIR=" + home
}

// A conversation that a launcher of either kind holds is never opened twice: a
// start that asks for it is refused, and one that does not gets a new one.
func TestResumeWhileHeld(t *testing.T) {
	t.Parallel()
	const wait = "exec sleep 50"
	for _, kinds := range [][2]string{{"go", "go"}, {"today", "go"}, {"go", "today"}} {
		t.Run(kinds[0]+" then "+kinds[1], func(t *testing.T) {
			o, home := newOffice(t).whole(t), transcripts(t)
			first := o.open(kinds[0], ready("raw", wait), "", home)
			if args := first.args(); !strings.Contains(strings.Join(args, " "), "--resume "+night) {
				t.Fatal("the first has another session:", args)
			}
			first.up("raw")
			for _, ask := range []string{"--resume " + night, "--resume=" + night, "-r night", "--resume night --take-over", "--session-id " + night} {
				s := o.open(kinds[1], "exit 0", `exec "$@" `+ask, home)
				says := "session is already launched (or has a stale launcher lock)"
				if strings.HasPrefix(ask, "--session-id") {
					says = "session already has a launcher"
				}
				s.says(says)
				if code := s.code(); code != 1 || s.pid("up") != 0 {
					t.Errorf("%s: exit code %d, Claude %d", ask, code, s.pid("up"))
				}
			}
			// Without a name it does not wait, and does not take the older one either.
			for _, ask := range []string{"", "--continue"} {
				s := o.open(kinds[1], "exit 0", `exec "$@" `+ask, home, "AGENT_BUS_NAME=")
				args := strings.Join(s.args(), " ")
				if code := s.code(); code != 0 || !strings.Contains(args, "--session-id ") || strings.Contains(args, night) || strings.Contains(args, morning) || strings.Contains(args, "--continue") {
					t.Errorf("%q: exit code %d, %s", ask, code, args)
				}
			}
			// The name can go to a new conversation, the conversation stays.
			next := o.open(kinds[1], ready("raw", wait), `exec "$@" --take-over`, home)
			if args := strings.Join(next.args(), " "); !strings.Contains(args, "--session-id ") || strings.Contains(args, night) {
				t.Error("take-over:", args)
			}
			first.says("was taken over by another session (--take-over)")
			if syscall.Kill(first.pid("up"), 0) != nil {
				t.Error("the first Claude is gone")
			}
			for _, s := range []*screen{next, first} {
				s.cmd.Process.Signal(syscall.SIGTERM)
				s.code()
			}
			first.left()
			// Free again, it is resumed.
			last := o.open(kinds[1], "exit 0", `exec "$@" --resume night`, home, "AGENT_BUS_NAME=")
			if args := strings.Join(last.args(), " "); last.code() != 0 || !strings.Contains(args, "--resume "+night) {
				t.Error("afterwards:", args)
			}
		})
	}
}

// Two starts at one instant never open one conversation.
func TestOneConversationAtOneInstant(t *testing.T) {
	t.Parallel()
	for _, kinds := range [][2]string{{"go", "go"}, {"today", "go"}} {
		o, home := newOffice(t).whole(t), transcripts(t)
		a := o.open(kinds[0], ready("raw", "exec sleep 50"), "", home, "AGENT_BUS_NAME=")
		b := o.open(kinds[1], ready("raw", "exec sleep 50"), "", home, "AGENT_BUS_NAME=")
		had := 0
		for _, s := range []*screen{a, b} {
			if strings.Contains(strings.Join(s.args(), " "), "--resume "+night) {
				had++
			}
			s.up("raw")
		}
		if had != 1 {
			t.Errorf("%v: %d have the newest conversation", kinds, had)
		}
		for _, s := range []*screen{a, b} {
			s.cmd.Process.Signal(syscall.SIGTERM)
			s.code()
		}
		a.left()
	}
}

// Both launchers start Claude with the same arguments.
func TestClaudesArguments(t *testing.T) {
	t.Parallel()
	for _, ask := range []string{"", "--fresh", "--continue --model opus", "-r=morning --descr work", "--resume " + morning + " -- 'do --fresh this'", "-n evening --tag a,b --permission-mode plan", "--session-id " + newSessionID()} {
		home := transcripts(t)
		var all [2][]string
		var records [2]string
		for i, kind := range []string{"today", "go"} {
			o := newOffice(t).whole(t)
			s := o.open(kind, "exit 0", `exec "$@" `+ask, home, "AGENT_BUS_NAME=")
			all[i] = s.args()
			if code := s.code(); code != 0 {
				t.Errorf("%s %s: exit code %d", kind, ask, code)
			}
			for name, r := range o.records() {
				if strings.HasPrefix(name, "#claude/") {
					records[i] += fmt.Sprintln(name, r.Descr, r.Tags)
				}
			}
			if j := slices.Index(all[i], "--session-id"); j >= 0 && !strings.Contains(ask, "--session-id") {
				if !sessionID.MatchString(all[i][j+1]) {
					t.Error(kind, "makes the ID", all[i][j+1])
				}
				all[i][j+1] = "new"
			}
		}
		// The Go launcher's title is the only difference, for one that has none.
		called := slices.Contains([]string{"--fresh"}, ask) || strings.HasPrefix(ask, "--session-id")
		if called != strings.HasPrefix(all[1][0], "--name=") {
			t.Errorf("%s: a title of its own: %v", ask, !called)
		} else if called {
			all[1] = all[1][1:]
		}
		for _, args := range all { // the order of the allowed tools says nothing
			tools := strings.Split(args[1], ",")
			slices.Sort(tools)
			args[1] = strings.Join(tools, ",")
		}
		if !slices.Equal(all[0], all[1]) {
			t.Errorf("%s:\ntoday %q\n   go %q", ask, all[0], all[1])
		}
		if records[0] == "" || records[0] != records[1] {
			t.Errorf("%s:\ntoday %s\n   go %s", ask, records[0], records[1])
		}
	}
}

// The terminal gets the same from both launchers, and the runtime's program the same
// settings about it.
func TestTheTabIsLikeTodays(t *testing.T) {
	t.Parallel()
	const program = `env | grep -E '^(CLAUDE_CODE_DISABLE_TERMINAL_TITLE|OPENCODE_DISABLE_TERMINAL_TITLE|AB_TAB_TITLE)=' | sort > "$HOME/titles"; grep -o 'AGENT_BUS_TAB_LABEL[^,}]*' "$AGENT_BUS_SESSION_FILE" >> "$HOME/titles"; sleep 2; exit 0`
	for _, terminal := range []string{"KITTY_WINDOW_ID=42", "KONSOLE_DBUS_SERVICE=org.kde.konsole-1", ""} {
		t.Run(terminal, func(t *testing.T) {
			t.Parallel()
			var today, now []string
			t.Run("both", func(t *testing.T) {
				for kind, seen := range map[string]*[]string{"today": &today, "go": &now} {
					t.Run(kind, func(t *testing.T) {
						t.Parallel()
						o := newOffice(t).whole(t)
						o.programs = t.TempDir()
						calls := filepath.Join(o.programs, "calls")
						helper := "#!/bin/sh\n{ printf '%s' \"${0##*/}\"; printf ' [%s]' \"$@\"; echo; } >> '" + calls + "'\ncase \"$*\" in\n'@ ls') echo '[{\"tabs\":[{\"title\":\"mine\",\"windows\":[{\"id\":42,\"title\":\"zsh\"}]}]}]';;\n*tabTitleFormat*) echo '%d : %n';; esac\n"
						for name, text := range map[string]string{"kitty": helper, "konsoleprofile": helper, "qdbus6": helper, "agent-bus": "#!/bin/sh\necho " + version.String + "\n"} {
							if err := writeProgram(filepath.Join(o.programs, name), text); err != nil {
								t.Fatal(err)
							}
						}
						s := o.open(kind, program, "", "TERM=xterm-256color", "XDG_CACHE_HOME="+o.programs, "KONSOLE_DBUS_SESSION=/Sessions/7", "PATH="+o.programs+":"+os.Getenv("PATH"), terminal)
						if code := s.code(); code != 0 {
							t.Fatal(kind, "exit code", code, s.said())
						}
						var got []string
						for _, title := range regexp.MustCompile("\x1b\\]0;[^\a]*\a|\x1b\\[2[23];0t").FindAllString(s.said(), -1) {
							got = append(got, title)
						}
						env, _ := os.ReadFile(filepath.Join(s.home, "titles"))
						text, _ := os.ReadFile(calls)
						got = append(append(got, string(env)), strings.Split(string(text), "\n")...)
						*seen = got
					})
				}
			})
			// Go passes over a title that is out of date before its command has run.
			first := "] [✴️ launcher]"
			short := func(rows []string) []string {
				return slices.DeleteFunc(rows, func(row string) bool { return strings.HasSuffix(row, first) })
			}
			if today, now := short(today), short(now); !slices.Equal(today, now) || len(now) < 6 || !strings.Contains(strings.Join(now, ""), `TAB_LABEL":"mine"`) {
				t.Errorf("%s\ntoday: %q\nGo:    %q", terminal, today, now)
			}
		})
	}
}

// Claude's hooks move the marker, with a key that is in its environment alone.
func TestClaudeMovesTheMarker(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl")
	}
	var proxied atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { proxied.Add(1) }))
	defer proxy.Close()
	const program = `cat "$AGENT_BUS_SESSION_FILE" > "$HOME/file"; env > "$HOME/env"
tell() { curl -s -o /dev/null -w '%{http_code} ' -H "Authorization: Bearer $AGENT_BUS_STATE_TOKEN" -d "$2" "$AGENT_BUS_CONTROL_ADDR/$1" >> "$HOME/codes"; }
tell state '{"hook_event_name":"Notification","notification_type":"permission_prompt"}'
tell label '{"label":"x"}'
tell state '{"hook_event_name":"UserPromptSubmit"}'
tell state '{"hook_event_name":"Stop","last_assistant_message":"Yours 🟥🟥🟥"}'
`
	o := newOffice(t).whole(t)
	s := o.open("go", program+ready("ready", "exec sleep 50"), "", "TERM=xterm", "AGENT_BUS_STATE_TOKEN=outer", "http_proxy="+proxy.URL, "ALL_PROXY="+proxy.URL, "no_proxy=corp")
	pid := s.up("up")
	s.up("ready")
	s.says("\x1b]0;✴️ ❓ mine\a\x1b]0;✴️ mine\a\x1b]0;✴️ 🟥 mine\a")
	read := func(file string) string { text, _ := os.ReadFile(filepath.Join(s.home, file)); return string(text) }
	if codes := read("codes"); codes != "204 401 204 204 " {
		t.Error("answers:", codes)
	}
	env := regexp.MustCompile(`(?m)^AGENT_BUS_STATE_TOKEN=(\w+)$`).FindAllStringSubmatch(read("env"), -1)
	if len(env) != 1 || env[0][1] == "outer" {
		t.Fatal("Claude has", len(env), "keys, or the outer launcher's")
	}
	key := env[0][1]
	if control := s.session()["AGENT_BUS_CONTROL_TOKEN"]; control == "" || control == key || strings.Contains(read("env"), control) {
		t.Error("the control key is Claude's too")
	}
	line, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", s.cmd.Process.Pid))
	for what, text := range map[string]string{"session's file": read("file"), "arguments": read("args"), "screen": s.said(), "launcher's": string(line)} {
		if strings.Contains(text, key) || strings.Contains(text, "STATE_TOKEN") && what != "arguments" {
			t.Error("the key is in the", what)
		}
	}
	s.reset("")
	s.again(pid)
	s.says(normal + "\x1b]0;✴️ mine\a") // the new Claude has not said anything yet
	for end := time.Now().Add(10 * time.Second); len(read("codes")) < 32 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if codes := read("codes"); codes != "204 401 204 204 204 401 204 204 " {
		t.Error("answers after a reset:", codes)
	}
	if text := read("env"); !strings.Contains(text, "AGENT_BUS_STATE_TOKEN="+key+"\n") || strings.Contains(text, s.session()["AGENT_BUS_CONTROL_TOKEN"]) {
		t.Error("the keys in the environment are others after a reset")
	}
	if n := proxied.Load(); n != 0 || !strings.Contains(read("env"), "no_proxy=corp,127.0.0.1,") {
		t.Error(n, "requests went to the proxy")
	}

	// Without a tab nobody reports, and the outer launcher's key goes no further, in
	// today's launcher either.
	for _, kind := range []string{"go", "today"} {
		o = newOffice(t).whole(t)
		s = o.open(kind, `env > "$HOME/env"; exit 0`, "", "AGENT_BUS_STATE_TOKEN=outer")
		s.code()
		if text, args := read("env"), read("args"); text == "" || strings.Contains(text, "STATE_TOKEN") || strings.Contains(args, "/state") {
			t.Error(kind, "without a tab:", args)
		}
	}
}

// A conversation that got its title from the launcher keeps its bus name at every
// later start, of either launcher: also the second one of a name, whose title is the
// first one's, and also while the first one does not run.
func TestATitleLeadsBackToTheName(t *testing.T) {
	t.Parallel()
	o, home := newOffice(t).whole(t), transcripts(t)
	cwd, _ := os.Getwd()
	dir := ProjectDir(strings.TrimPrefix(home, "CLAUDE_CONFIG_DIR="), cwd)
	for i, id := range []string{night, morning} {
		file := filepath.Join(dir, id+".jsonl")
		write(t, file, "{}\n") // no title yet
		at := time.Now().Add(-time.Duration(i+1) * time.Hour)
		os.Chtimes(file, at, at)
	}
	program := `echo "$AGENT_BUS_NAME" > "$HOME/name"; ` + ready("ready", "exec sleep 50")
	called := func(s *screen) string {
		s.up("ready")
		text, _ := os.ReadFile(filepath.Join(s.home, "name"))
		return strings.TrimSpace(string(text))
	}
	names := map[string]string{}
	var open []*screen
	for _, id := range []string{night, morning} {
		s := o.open("go", program, `exec "$@" --resume `+id, home, "AGENT_BUS_NAME=")
		args := s.args()
		names[id] = called(s)
		if !strings.HasPrefix(args[0], "--name=") || !strings.HasPrefix(names[id], "#claude/") {
			t.Fatal(names[id], args)
		}
		text, _ := json.Marshal(map[string]string{"type": "custom-title", "customTitle": strings.TrimPrefix(args[0], "--name=")})
		write(t, filepath.Join(dir, id+".jsonl"), "{}\n"+string(text)+"\n") // as Claude does
		open = append(open, s)
	}
	if !strings.HasSuffix(names[morning], ".2") || names[night] == names[morning] {
		t.Fatal("the names:", names)
	}
	for _, s := range open {
		s.cmd.Process.Signal(syscall.SIGTERM)
		s.code()
	}
	before := o.records()
	for _, kind := range []string{"today", "go", "today"} {
		for _, id := range []string{morning, night} { // each alone
			s := o.open(kind, program, `exec "$@" --resume `+id, home, "AGENT_BUS_NAME=")
			args := s.args()
			if name := called(s); name != names[id] {
				t.Errorf("%s calls it %s, not %s", kind, name, names[id])
			}
			if kind == "go" && strings.Contains(strings.Join(args, " "), "--name") {
				t.Error("it gets a title again:", args)
			}
			s.cmd.Process.Signal(syscall.SIGTERM)
			s.code()
		}
	}
	after := o.records()
	if len(after) != len(before) || len(after) != 2 {
		t.Error("the records:", len(before), "and then", len(after))
	}
}

// A line's square says how bad it is; without a colour the line is the same text.
func TestTheColoursOfALine(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	square := func(colour, line string) string {
		return "\x1b[" + colour + "m\u25a0\x1b[0m \x1b[1magent-bus\x1b[0m: \x1b[90m" + line
	}
	s := o.open("go", "exit 0", "", "NO_COLOR=")
	if code := s.code(); code != 0 {
		t.Fatal(code, s.said())
	}
	s.says(square("32", ""))
	s.says(" → " + mine + "\x1b[0m")
	s = o.open("go", "exit 0", "", "NO_COLOR=", "AGENT_BUS_TOKEN=wrong")
	if code := s.code(); code != 1 {
		t.Error(code)
	}
	s.says(square("31", ""))
	s = o.open("go", "exit 0", "")
	s.code()
	s.says("agent-bus: ")
	if s.says(" → " + mine); strings.Contains(s.said(), "\u25a0") {
		t.Error("NO_COLOR:", s.said())
	}
}

// A conversation's title can hold anything, and the start prints it.
func TestATitleCannotDriveTheTerminal(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	s := o.open("go", "exit 0", `exec "$@" --name "$(printf 'one\033[31mtwo\nthree')"`, "AGENT_BUS_NAME=")
	if code := s.code(); code != 0 {
		t.Fatal(code, s.said())
	}
	s.says("agent-bus: one [31mtwo three → #claude/")
	if strings.Contains(s.said(), "\x1b[31m") {
		t.Errorf("%q", s.said())
	}
}

type writes func()

func (w writes) Write(text []byte) (int, error) { w(); return len(text), nil }

// What the launcher has said is on the screen before the program draws there. A
// terminal that takes nothing does not hold the program up.
func TestTheLinesComeBeforeTheProgram(t *testing.T) {
	t.Parallel()
	begin := func() *Foreground {
		f := &Foreground{ctx: t.Context(), tty: terminal{-1, -1}, lines: make(chan line, 2), flushed: make(chan struct{})}
		go f.write()
		return f
	}
	f, file := begin(), filepath.Join(t.TempDir(), "written")
	f.put(writes(func() { time.Sleep(100 * time.Millisecond); os.WriteFile(file, nil, 0o600) }), "a line")
	for _, when := range []string{"the first", "the next"} {
		if ran := f.program(exec.Command("test", "-e", file), nil, nil, func() {}); !ran.started || ran.code != 0 {
			t.Error(when, "program came before the line:", ran)
		}
		os.Remove(file)
		f.put(writes(func() { time.Sleep(100 * time.Millisecond); os.WriteFile(file, nil, 0o600) }), "one more")
	}

	stopped := make(chan struct{})
	defer close(stopped)
	f = begin()
	for range 4 { // one is being written, two wait and one finds no room
		f.put(writes(func() { <-stopped }), "a line")
	}
	from := time.Now()
	if ran := f.program(exec.Command("true"), nil, nil, func() {}); !ran.started {
		t.Error("not started:", ran)
	}
	if took := time.Since(from); took > lastWords+2*time.Second {
		t.Error("a stopped terminal holds the program up for", took)
	}
}
