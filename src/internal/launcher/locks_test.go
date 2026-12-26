package launcher

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
)

// The tests start this binary again as the other launcher, one that can be killed.
func TestMain(m *testing.M) {
	if os.Getenv("NO_START_TIMES") != "" { // as it is on a Mac, for the tests and the launchers they start
		proc = "/nonexistent"
	}
	if dir := os.Getenv("LOCK_PEER"); dir != "" {
		servePeer(dir)
		return
	}
	api.BlockHostSocketsForTests()
	// An old launcher needs letGoWait and what comes before it for its answer.
	if takeOverWait != 5*time.Second || takeOverWait < 3*letGoWait {
		panic("today's launcher waits 5 s for an answer (launchers/take-over.ts)")
	}
	takeOverWait = 2500 * time.Millisecond // still more than letGoWait
	if url := os.Getenv("CLAIM_PEER"); url != "" {
		claimPeer(url)
	}
	if url := os.Getenv("HOLD_PEER"); url != "" {
		holdPeer(url)
	}
	if url := os.Getenv("RUN_PEER"); url != "" {
		runPeer(url)
	}
	code := m.Run()
	if builtIn != "" {
		os.RemoveAll(builtIn)
	}
	os.Exit(code)
}

// needsBun passes over what compares with today's launcher where its bun is not
// installed, as on a Mac that only gets the test's program.
func needsBun(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("bun"); err != nil && runtime.GOOS != "linux" {
		t.Skip("NOT TESTED: today's launcher needs bun, and there is none here")
	}
}

// handsOver passes over what a launcher does only where processes have a start time
// to tell them apart by: to give a running session's name away.
func handsOver(t *testing.T) {
	t.Helper()
	if startTime(os.Getpid()) == "" {
		t.Skip("NOT TESTED: it needs the start time of a process, which this system does not tell")
	}
}

// nobodyWaits is what a running session says to a take-over that nobody waits for.
func nobodyWaits() string {
	if startTime(os.Getpid()) == "" {
		return "a running session cannot be told to let go on this system; end it first"
	}
	return "the session asked does not hold it any more, or nobody waits for it"
}

// builtIn is where realTools has put them, or "".
var builtIn string

// realTools builds this source's agent-bus, once for all tests.
var realTools = sync.OnceValues(func() (file string, err error) {
	if file = os.Getenv("AB_TEST_AGENT_BUS"); file != "" { // one built elsewhere, where there is no Go
		return file, nil
	}
	if builtIn, err = os.MkdirTemp("", "lcr-bin-"); err != nil {
		return "", err
	}
	file = filepath.Join(builtIn, "agent-bus")
	if out, err := exec.Command("go", "build", "-o", file, "../../cmd/agent-bus").CombinedOutput(); err != nil {
		return "", fmt.Errorf("%w: %s", err, out)
	}
	return file, nil
})

func servePeer(dir string) {
	time.AfterFunc(time.Minute, func() { os.Exit(3) }) // never outlives its test for long
	b, err := OpenBindings(dir, "claude")
	l, err2 := OpenLocks(b)
	if err != nil || err2 != nil {
		panic(fmt.Sprint(err, err2))
	}
	for in := bufio.NewScanner(os.Stdin); in.Scan(); {
		var o [3]string
		if err := json.Unmarshal(in.Bytes(), &o); err != nil {
			panic(err)
		}
		var said any
		var err error
		switch o[0] {
		case "pid":
			said = os.Getpid()
		case "lock":
			said, err = l.Lock(o[1])
		case "holds":
			said = l.Holds(o[1])
		case "holder":
			said, err = l.Holder(o[1])
		case "pass":
			said, err = l.Pass(o[1], o[2])
		case "settle":
			said, err = l.Settle(o[1], o[2])
		case "unlock":
			said, err = 0, l.Unlock(o[1])
		case "close":
			said, err = 0, l.Close()
		}
		if err != nil {
			said = err.Error()
		}
		text, _ := json.Marshal(said)
		fmt.Println(string(text))
	}
}

type peer struct {
	t    *testing.T
	kind string
	cmd  *exec.Cmd
	in   *json.Encoder
	out  *json.Decoder
	pid  int
}

// startPeer is a launcher of its own, "go" or "bun", with its locks in dir.
func startPeer(t *testing.T, kind, dir string) *peer {
	t.Helper()
	if kind == "bun" {
		needsBun(t)
	}
	cmd := exec.CommandContext(t.Context(), "bun", "--no-install", "testdata/locks.ts", dir)
	if kind == "go" {
		cmd = exec.CommandContext(t.Context(), os.Args[0])
		cmd.Env = append(os.Environ(), "LOCK_PEER="+dir)
	}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &peer{t: t, kind: kind, cmd: cmd, in: json.NewEncoder(in), out: json.NewDecoder(out), pid: cmd.Process.Pid}
	t.Cleanup(p.kill)
	p.out.UseNumber() // a pid may have seven digits
	p.is(p.pid, "pid")
	return p
}

func (p *peer) kill() { _ = p.cmd.Process.Kill(); _ = p.cmd.Wait() }

// is gives an order and compares the answer.
func (p *peer) is(want any, order ...string) {
	p.t.Helper()
	if err := p.in.Encode(append(order, "", "")[:3]); err != nil {
		p.t.Fatal(err)
	}
	var said any
	if err := p.out.Decode(&said); err != nil {
		p.t.Fatalf("%s %v: %v", p.kind, order, err)
	}
	if fmt.Sprint(said) != fmt.Sprint(want) {
		p.t.Errorf("%s %v: %v, want %v", p.kind, order, said, want)
	}
}

func lockDir(dir, key string) string { return filepath.Join(dir, hash(key)+".lock") }

func filesIn(dir string) (names []string) {
	in, _ := os.ReadDir(dir)
	for _, f := range in {
		names = append(names, f.Name())
	}
	return names
}

func owned(t *testing.T, dir, key string, want ...string) {
	t.Helper()
	if got := filesIn(lockDir(dir, key)); !slices.Equal(got, want) {
		t.Errorf("the lock %s has %v, want %v", key, got, want)
	}
}

// Each scenario with both launchers in every place, bun beside bun too: that is what today's do.
func TestLocksAreSharedWithTodaysLauncher(t *testing.T) {
	const name, offer = "bus:#claude/ä@h", "take-over:#claude/ä@h"
	for _, s := range []struct {
		name string
		run  func(t *testing.T, dir string, a, b, c *peer)
	}{
		{"a living launcher's lock is refused, and an ended one's is gone", func(t *testing.T, dir string, a, b, c *peer) {
			b.is(0, "holder", name)
			a.is(true, "lock", name)
			a.is(true, "lock", name)
			b.is(false, "lock", name)
			b.is(a.pid, "holder", name)
			b.is(0, "unlock", name) // not b's
			b.is(0, "close")
			a.is(true, "holds", name)
			b.is(false, "holds", name)
			b.is(true, "lock", offer) // another key
			a.is(0, "unlock", name)
			a.is(false, "holds", name)
			b.is(true, "lock", name)
			b.is(0, "close")
			if left := filesIn(dir); len(left) != 0 {
				t.Errorf("left behind: %v", left)
			}
		}},
		{"a killed launcher's lock is free", func(t *testing.T, dir string, a, b, c *peer) {
			a.is(true, "lock", name)
			a.kill()
			b.is(a.pid, "holder", name)
			b.is(true, "lock", name)
			b.is(b.pid, "holder", name)
			c.is(false, "lock", name)
		}},
		{"a lock is passed on", func(t *testing.T, dir string, a, b, c *peer) {
			a.is(true, "lock", name)
			b.is(true, "lock", offer)
			theirs := filesIn(lockDir(dir, offer))
			c.is(0, "pass", name, offer) // not c's to give
			a.is(b.pid, "pass", name, offer)
			a.is(false, "holds", name)
			owned(t, dir, name, theirs...)
			c.is(false, "lock", name)
			b.is(true, "settle", name, offer)
			b.is(false, "holds", offer)
			if _, err := os.Lstat(lockDir(dir, offer)); err == nil {
				t.Error("the offer is still there")
			}
			c.is(b.pid, "holder", name)
			a.is(0, "close") // the old launcher's end leaves it alone
			c.is(false, "lock", name)
			b.is(0, "unlock", name)
			c.is(true, "lock", name)
		}},
		{"who waits no more gets nothing", func(t *testing.T, dir string, a, b, c *peer) {
			a.is(true, "lock", name)
			mine := filesIn(lockDir(dir, name))
			a.is(0, "pass", name, offer)
			b.is(true, "lock", offer)
			b.is(false, "settle", name, offer)
			b.is(false, "settle", name, offer)
			a.is(0, "pass", name, offer)
			b.is(true, "lock", offer)
			b.kill()
			a.is(0, "pass", name, offer)
			owned(t, dir, name, mine...)
			a.is(true, "holds", name)
		}},
		{"the old launcher died before it removed its own", func(t *testing.T, dir string, a, b, c *peer) {
			a.is(true, "lock", name)
			b.is(true, "lock", offer)
			theirs := filesIn(lockDir(dir, offer))
			if err := os.Rename(filepath.Join(lockDir(dir, offer), theirs[0]), filepath.Join(lockDir(dir, name), theirs[0])); err != nil {
				t.Fatal(err)
			}
			c.is(0, "holder", name)
			c.is(false, "lock", name)
			a.kill()
			c.is(false, "lock", name)
			b.is(true, "settle", name, offer)
			owned(t, dir, name, theirs...)
		}},
		{"the old launcher ends before it removed its own", func(t *testing.T, dir string, a, b, c *peer) {
			a.is(true, "lock", name)
			b.is(true, "lock", offer)
			theirs := filesIn(lockDir(dir, offer))
			if err := os.Rename(filepath.Join(lockDir(dir, offer), theirs[0]), filepath.Join(lockDir(dir, name), theirs[0])); err != nil {
				t.Fatal(err)
			}
			a.is(0, "close")
			owned(t, dir, name, theirs...)
			c.is(false, "lock", name)
		}},
		{"both died in the middle", func(t *testing.T, dir string, a, b, c *peer) {
			a.is(true, "lock", name)
			b.is(true, "lock", offer)
			theirs := filesIn(lockDir(dir, offer))
			if err := os.Rename(filepath.Join(lockDir(dir, offer), theirs[0]), filepath.Join(lockDir(dir, name), theirs[0])); err != nil {
				t.Fatal(err)
			}
			b.kill()
			c.is(false, "lock", name)
			a.kill()
			c.is(true, "lock", name)
			c.is(true, "lock", offer)
		}},
		{"what a launcher left that died while it took or gave up a lock", func(t *testing.T, dir string, a, b, c *peer) {
			if err := os.Mkdir(lockDir(dir, name), 0o700); err != nil {
				t.Fatal(err)
			}
			a.is(true, "lock", name)
			// No launcher of today wrote these: nobody touches them.
			for file, text := range map[string]string{"pid": "999999999", "pid.0": "", "pid.1": "0", "pid.2": "1 2", "pid.3": "-999999", "other": "1"} {
				key := "odd " + file
				if err := os.MkdirAll(lockDir(dir, key), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(lockDir(dir, key), file), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
				a.is(false, "lock", key)
				a.is(0, "holder", key)
				owned(t, dir, key, file)
			}
		}},
	} {
		for _, kinds := range []string{"go go go", "go bun go", "bun go go", "bun go bun", "go go bun", "go bun bun", "bun bun go", "bun bun bun"} {
			t.Run(s.name+": "+kinds, func(t *testing.T) {
				t.Parallel()
				dir, k := filepath.Join(t.TempDir(), "sessions"), strings.Fields(kinds)
				s.run(t, dir, startPeer(t, k[0], dir), startPeer(t, k[1], dir), startPeer(t, k[2], dir))
			})
		}
	}
}

func openLocks(t *testing.T, dir string) *Locks {
	t.Helper()
	b, err := OpenBindings(dir, "claude")
	if err != nil {
		t.Fatal(err)
	}
	l, err := OpenLocks(b)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func putOwner(t *testing.T, dir, key, file string, pid int) {
	t.Helper()
	if err := os.MkdirAll(lockDir(dir, key), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lockDir(dir, key), file), []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func deadPid(t *testing.T) int {
	t.Helper()
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	return gone.Process.Pid
}

func TestAnotherProgramWithADeadLaunchersPidHoldsNothing(t *testing.T) {
	if _, err := OpenLocks(Bindings{}); err == nil {
		t.Error("locks in no directory")
	}
	dir := t.TempDir()
	l, id := openLocks(t, dir), "pid.00000000-0000-4000-8000-000000000000"
	if ok, err := l.Lock("mine"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	mine, other := filesIn(lockDir(dir, "mine")), os.Getppid()
	if startTime(os.Getpid()) == "" {
		if !ownerName.MatchString(mine[0]) || ownerStart.MatchString(mine[0]) {
			t.Errorf("wrote %v", mine)
		}
		return
	}
	now, space := startTime(other), pidSpace()
	if !strings.HasSuffix(mine[0], "-"+startTime(os.Getpid())+"-"+space) || !ownerStart.MatchString(mine[0]) || !ownerName.MatchString(mine[0]) || now == "" || space == "" {
		t.Fatalf("wrote %v; start time %q in %q", mine, now, space)
	}
	for says, free := range map[string]bool{
		"-" + now + "-" + space:                 false,
		"-" + now + "0-" + space:                true,
		"-" + now[:len(now)-1] + "-" + space:    true,
		"-1-" + space:                           true,
		"-" + now + "0-" + space + "0":          false, // another container's
		"-" + now + "0-" + space[:len(space)-1]: false,
		"-" + now + "0":                         false, // says not where it counts
		"":                                      false, // an older launcher's
		"-" + now + "0-" + space + "-1":         false, // a later one's
	} {
		putOwner(t, dir, "x"+says, id+says, other)
		if pid, err := l.Holder("x" + says); pid != other || err != nil {
			t.Errorf("%q: held by %d, %v", says, pid, err)
		}
		if ok, err := l.Lock("x" + says); ok != free || err != nil {
			t.Errorf("%q: taken %v, %v; want %v", says, ok, err, free)
		}
		// Nor is a lock passed to it.
		putOwner(t, dir, "offer"+says, id+says, other)
		if _, err := l.Lock("given" + says); err != nil {
			t.Fatal(err)
		}
		if pid, err := l.Pass("given"+says, "offer"+says); pid != 0 == free || err != nil {
			t.Errorf("%q: passed to %d, %v", says, pid, err)
		}
	}
	for _, says := range []string{"", "-1-" + space, "-1-1"} {
		putOwner(t, dir, "dead"+says, id+says, deadPid(t))
		if ok, err := l.Lock("dead" + says); !ok || err != nil {
			t.Errorf("a dead launcher's, %q: %v, %v", says, ok, err)
		}
	}
	// Another account's process, which this one may not signal, is there all the same.
	putOwner(t, dir, "root", id, 1)
	if ok, err := l.Lock("root"); ok || err != nil {
		t.Errorf("a lock with a living pid of another account: %v, %v", ok, err)
	}
	// A program may be called anything.
	odd := filepath.Join(t.TempDir(), "a) b (c) 1 2")
	if err := os.Symlink("/bin/sleep", odd); err != nil {
		t.Fatal(err)
	}
	sleep := exec.CommandContext(t.Context(), odd, "60")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sleep.Process.Kill(); _ = sleep.Wait() })
	mineAt, _ := strconv.Atoi(startTime(os.Getpid()))
	if at, err := strconv.Atoi(startTime(sleep.Process.Pid)); err != nil || at < mineAt || at > mineAt+60000 {
		t.Errorf("%s started at %d, %v; this test at %d", odd, at, err, mineAt)
	}
	// One living owner is enough.
	putOwner(t, dir, "two", id+"-1-"+space, other)
	putOwner(t, dir, "two", "pid.f0000000-0000-4000-8000-000000000000", other)
	if ok, err := l.Lock("two"); ok || err != nil {
		t.Errorf("a lock with a living owner beside a dead one: %v, %v", ok, err)
	}
}

// macOS has no /proc, and one may hide its processes.
func TestWithoutAStartTimeThePidAloneDecides(t *testing.T) {
	space := pidSpace()
	defer func(was string) { proc = was }(proc)
	proc = t.TempDir()
	dir, id := t.TempDir(), "pid.00000000-0000-4000-8000-000000000000"
	l := openLocks(t, dir)
	if ok, err := l.Lock("mine"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	mine := filesIn(lockDir(dir, "mine"))[0]
	if !ownerName.MatchString(mine) || len(mine) != len(id) {
		t.Errorf("wrote %s", mine)
	}
	if st, err := os.Stat(filepath.Join(lockDir(dir, "mine"), mine)); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("an owner file is the person's alone: %v, %v", st.Mode(), err)
	}
	if space == "" {
		return
	}
	if err := os.MkdirAll(filepath.Join(proc, "self/ns"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("pid:["+space+"]", filepath.Join(proc, "self/ns/pid")); err != nil {
		t.Fatal(err)
	}
	putOwner(t, dir, "hidden", id+"-1-"+space, os.Getppid())
	if ok, err := l.Lock("hidden"); ok || err != nil {
		t.Errorf("a living launcher whose start time is hidden: %v, %v", ok, err)
	}
}

// The offer is withdrawn just as the lock is passed on: both sides say the same
// of it, and one of them has the lock.
func TestAnOfferIsWithdrawnOrTaken(t *testing.T) {
	dir := t.TempDir()
	a, b, c := openLocks(t, dir), openLocks(t, dir), openLocks(t, dir)
	seen := map[bool]int{}
	for round := range 2000 {
		if ok, err := a.Lock("name"); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if ok, err := b.Lock("offer"); !ok || err != nil {
			t.Fatal(ok, err)
		}
		var pid int
		var passErr error
		start, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			<-start
			pid, passErr = a.Pass("name", "offer")
		}()
		close(start)
		for range round % 40 * 25 {
			runtime.Gosched()
		}
		got, err := b.Settle("name", "offer")
		<-done
		if err != nil || passErr != nil || got != (pid != 0) || a.Holds("name") == got || b.Holds("name") != got || b.Holds("offer") {
			t.Fatalf("round %d: passed to %d, %v; settled %v, %v", round, pid, passErr, got, err)
		}
		if ok, err := c.Lock("name"); ok || err != nil {
			t.Fatalf("round %d: a third claimant: %v, %v", round, ok, err)
		}
		seen[got]++
		if err := errors.Join(a.Close(), b.Close()); err != nil {
			t.Fatal(err)
		}
	}
	if seen[true] == 0 || seen[false] == 0 {
		t.Errorf("taken and withdrawn: %v", seen)
	}
	// An offer that somebody removed was passed to nobody.
	if ok, err := b.Lock("offer"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := os.RemoveAll(lockDir(dir, "offer")); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Settle("name", "offer"); got || err != nil {
		t.Errorf("an offer that is gone: %v, %v", got, err)
	}
}

// A lock that cannot be cleaned up has still changed hands.
func TestTheAnswerDecidesBesideAnError(t *testing.T) {
	dir := t.TempDir()
	a, b := openLocks(t, dir), openLocks(t, dir)
	if ok, err := a.Lock("name"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := b.Lock("offer"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	// A folder with something in it, in the place of a's owner file.
	mine := filepath.Join(lockDir(dir, "name"), filesIn(lockDir(dir, "name"))[0])
	if err := errors.Join(os.Remove(mine), os.MkdirAll(filepath.Join(mine, "x"), 0o700)); err != nil {
		t.Fatal(err)
	}
	if pid, err := a.Pass("name", "offer"); pid != os.Getpid() || err == nil || a.Holds("name") {
		t.Errorf("passed to %d, %v; still ours: %v", pid, err, a.Holds("name"))
	}
	if ok, err := b.Settle("name", "offer"); !ok || err == nil || !b.Holds("name") {
		t.Errorf("settled %v, %v; ours: %v", ok, err, b.Holds("name"))
	}
	if os.Geteuid() == 0 {
		return // root may remove from any folder
	}
	// The offer's folder stays: nothing can be removed from the one it is in.
	dir = t.TempDir()
	a, b = openLocks(t, dir), openLocks(t, dir)
	if ok, err := a.Lock("name"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := b.Lock("offer"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if pid, err := a.Pass("name", "offer"); pid == 0 || err != nil {
		t.Fatal(pid, err)
	}
	within := filepath.Dir(lockDir(dir, "offer"))
	if err := os.Chmod(within, 0o500); err != nil {
		t.Fatal(err)
	}
	ok, err := b.Settle("name", "offer")
	if err := os.Chmod(within, 0o700); err != nil {
		t.Fatal(err)
	}
	if !ok || err == nil || !b.Holds("name") {
		t.Errorf("settled beside a folder that stays: %v, %v; ours: %v", ok, err, b.Holds("name"))
	}
	// Who has the lock cannot be seen: that is no "no", and can be asked again.
	c := openLocks(t, dir)
	if ok, err := c.Lock("offer"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if pid, err := b.Pass("name", "offer"); pid == 0 || err != nil {
		t.Fatal(pid, err)
	}
	name := lockDir(dir, "name")
	if err := os.Chmod(name, 0); err != nil {
		t.Fatal(err)
	}
	ok, err = c.Settle("name", "offer")
	if err := os.Chmod(name, 0o700); err != nil {
		t.Fatal(err)
	}
	if ok || err == nil {
		t.Errorf("settled without a look into the lock: %v, %v", ok, err)
	}
	if ok, err := c.Settle("name", "offer"); !ok || err != nil || !c.Holds("name") {
		t.Errorf("settled again: %v, %v", ok, err)
	}
}

func TestOneLaunchersLocksServeSeveralGoroutines(t *testing.T) {
	l := openLocks(t, t.TempDir())
	var all sync.WaitGroup
	for n := range 8 {
		all.Go(func() {
			for range 200 {
				ok, err := l.Lock(strconv.Itoa(n))
				if err := errors.Join(err, l.Unlock(strconv.Itoa(n))); !ok || err != nil {
					t.Errorf("%v, %v", ok, err)
					return
				}
			}
		})
	}
	all.Wait()
}

func TestALockThatIsNoneIsLeftAsItIs(t *testing.T) {
	dir := t.TempDir()
	l := openLocks(t, dir)
	if err := os.WriteFile(lockDir(dir, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := l.Lock("file"); ok || err == nil || !strings.HasPrefix(err.Error(), "lock ") {
		t.Errorf("a file in the lock's place: %v, %v", ok, err)
	}
	if _, err := os.Stat(lockDir(dir, "file")); err != nil {
		t.Error(err)
	}
	putOwner(t, dir, "huge", "pid.0", 1<<40)
	if ok, err := l.Lock("huge"); ok || err != nil {
		t.Errorf("a pid that no process can have: %v, %v", ok, err)
	}
	if left := filesIn(dir); len(left) != 2 {
		t.Errorf("left behind: %v", left)
	}
}

func TestADeadLaunchersLockGoesToOneClaimant(t *testing.T) {
	dir, dead := t.TempDir(), deadPid(t)
	for round := range 300 {
		key := fmt.Sprint("stale ", round)
		if round%2 == 0 {
			putOwner(t, dir, key, "pid.00000000-0000-4000-8000-000000000000", dead)
		}
		var won atomic.Int32
		var all sync.WaitGroup
		start := make(chan struct{})
		for range 6 {
			l := openLocks(t, dir)
			all.Go(func() {
				<-start
				for range 3 {
					if ok, err := l.Lock(key); err != nil {
						t.Error(err)
					} else if ok {
						won.Add(1)
						return
					}
				}
			})
		}
		close(start)
		all.Wait()
		if won.Load() != 1 || len(filesIn(lockDir(dir, key))) != 1 {
			t.Fatalf("round %d: %d claimants got the lock, which has %v", round, won.Load(), filesIn(lockDir(dir, key)))
		}
	}
	if left := filesIn(dir); len(left) != 300 {
		t.Errorf("%d entries for 300 locks", len(left))
	}
}

func TestALockIsNeverFreeWhileItIsPassedOn(t *testing.T) {
	dir := t.TempDir()
	a, b := openLocks(t, dir), openLocks(t, dir)
	if ok, err := a.Lock("name"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	var stop atomic.Bool
	var tries atomic.Int64
	var all sync.WaitGroup
	for range 3 {
		c := openLocks(t, dir)
		all.Go(func() {
			for !stop.Load() {
				tries.Add(1)
				if ok, err := c.Lock("name"); ok || err != nil {
					t.Errorf("a third claimant: %v, %v", ok, err)
					return
				}
			}
		})
	}
	for range 1500 {
		if ok, err := b.Lock("offer"); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if pid, err := a.Pass("name", "offer"); pid != os.Getpid() || err != nil {
			t.Fatal(pid, err)
		}
		if ok, err := b.Settle("name", "offer"); !ok || err != nil {
			t.Fatal(ok, err)
		}
		a, b = b, a
	}
	stop.Store(true)
	all.Wait()
	if tries.Load() < 1500 {
		t.Errorf("only %d tries in between", tries.Load())
	}
}
