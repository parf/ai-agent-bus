package connector

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

// The only other face is our own child. It reports every SIGUSR2 it
// receives through a pipe. No launcher or ambient bus files are used.
func TestTakeoverSignalsOnlyAVerifiedHolder(t *testing.T) {
	if os.Getenv("TEST_OLD_FACE") == "1" {
		signals := make(chan os.Signal, 2)
		signal.Notify(signals, syscall.SIGUSR2)
		defer signal.Stop(signals)
		os.Stdout.Write([]byte("r"))
		for range signals {
			os.Stdout.Write([]byte("s"))
		}
		return
	}
	if startTime() == "" {
		t.Skip("requires /proc")
	}
	exe, err := os.Executable()
	check(t, err)
	cmd := exec.Command(exe, "-test.run=^TestTakeoverSignalsOnlyAVerifiedHolder$")
	cmd.Env = []string{"TEST_OLD_FACE=1"}
	rx, tx, err := os.Pipe()
	check(t, err)
	defer rx.Close()
	defer tx.Close()
	cmd.Stdout = tx
	check(t, cmd.Start())
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	read := func(want byte) {
		t.Helper()
		d := 2 * time.Second
		if want == 0 {
			d = 100 * time.Millisecond
		}
		check(t, rx.SetReadDeadline(time.Now().Add(d)))
		var got [1]byte
		_, err := rx.Read(got[:])
		if want == 0 && os.IsTimeout(err) {
			return
		}
		check(t, err)
		if got[0] != want {
			t.Fatalf("unexpected child response %q, wanted %q", got, want)
		}
	}
	read('r')
	root := t.TempDir()
	old, mine := filepath.Join(root, "old"), filepath.Join(root, "new")
	check(t, os.Mkdir(old, 0700))
	check(t, os.Mkdir(mine, 0700))
	pid := cmd.Process.Pid
	start := processStart(pid)
	if start == "" {
		t.Fatal("no start time for fixture")
	}
	for _, tc := range []struct {
		name, runtime, mark string
		take, signal        bool
	}{
		{"#other", "bound", start, true, false},
		{"#parent", "bound", "wrong", true, false},
		{"#parent", "bound", "", true, false},
		{"#parent", ownID, start, true, false},
		{"#parent", "bound", start, false, false},
		{"#parent", "bound", start, true, true},
	} {
		snapshot(t, filepath.Join(old, "bus-env.json"), tc.name, token, false)
		check(t, os.WriteFile(filepath.Join(old, "face-"+strconv.Itoa(pid)), []byte(tc.mark), 0600))
		file := filepath.Join(mine, "bus-env.json")
		snapshot(t, file, "#parent", token, tc.take)
		ctx, cancel := context.WithCancel(t.Context())
		in, w := io.Pipe()
		dialed := make(chan struct{}, 2)
		s := session{file: file, runtimeID: tc.runtime, out: io.Discard, dial: func() (net.Conn, error) {
			dialed <- struct{}{}
			return nil, io.EOF
		}}
		done := make(chan error, 1)
		go func() { done <- s.run(ctx, in) }()
		for range 2 {
			select {
			case <-dialed:
			case <-time.After(2 * time.Second):
				cancel()
				t.Fatal("no dial")
			}
		}
		cancel()
		w.Close()
		check(t, <-done)
		if tc.signal {
			read('s')
		}
		read(0)
	}
}

// Two verified pids share a launcher's run directory. Route the test
// signal into each session's actual handler without touching any launcher.
func TestParentAndForkTakeovers(t *testing.T) {
	if startTime() == "" {
		t.Skip("requires /proc")
	}
	for _, target := range []string{"parent", "fork"} {
		t.Run(target, func(t *testing.T) {
			parent := start(t, "bound", false)
			pc := parent.live()
			fork := start(t, ownID, true)
			initial, _ := fork.accept()
			base := "fork-" + ownID + ".json"
			dir := filepath.Dir(fork.file)
			snapshot(t, filepath.Join(dir, base), "#fork", token, false)
			check(t, initial.Refused(link.Refused{Code: link.CodeForked}))
			fc, a := fork.accept()
			if a.Name != "#fork" || a.TakeOver {
				t.Fatal("wrong fork identity")
			}
			side := forkMark(fork.file)
			info, err := os.Stat(side)
			check(t, err)
			data, err := os.ReadFile(side)
			check(t, err)
			if info.Mode().Perm() != 0600 || string(data) != startTime()+"\n"+base+"\n" {
				t.Fatal("fork mark at attach")
			}
			fc.restore()
			fork.handshake(fc, false)
			root := t.TempDir()
			old := filepath.Join(root, "old")
			check(t, os.Mkdir(old, 0700))
			snapshot(t, filepath.Join(old, "bus-env.json"), "#parent", token, false)
			snapshot(t, filepath.Join(old, base), "#fork", token, false)
			faces := map[int]*fixture{}
			var forkPath, stamp string
			for _, f := range []*fixture{parent, fork} {
				cmd := exec.Command("sleep", "30")
				cmd.Env = []string{}
				check(t, cmd.Start())
				defer func() { cmd.Process.Kill(); cmd.Wait() }()
				pid := cmd.Process.Pid
				faces[pid] = f
				suffix := strconv.Itoa(pid)
				when := processStart(pid)
				check(t, os.WriteFile(filepath.Join(old, "face-"+suffix), []byte(when), 0600))
				if f == fork {
					forkPath, stamp = filepath.Join(old, "fork-face-"+suffix), when
					check(t, os.WriteFile(forkPath, []byte(when+"\n"+base), 0600))
				}
			}
			file := filepath.Join(root, "mine", "bus-env.json")
			var signalled []*fixture
			evictHolders(file, link.Attach{Name: "#" + target}, func(pid int, sig syscall.Signal) error {
				signalled = append(signalled, faces[pid])
				faces[pid].evict <- sig
				return nil
			})
			stopped, stays, off, on := parent, fork, pc, fc
			if target == "fork" {
				stopped, stays, off, on = fork, parent, fc, pc
			}
			if len(signalled) != 1 || signalled[0] != stopped {
				t.Fatal("wrong holder signalled")
			}
			off.next(link.TypeDetach)
			told := strings.Replace(parentTaken, "parent", target, 1)
			stopped.contains(told)
			stopped.send(call)
			stopped.want(refused(call, told))
			stays.send(another)
			on.expect(another)
			check(t, on.Answer([]byte("2"), []byte(reply)))
			stays.want(reply + "\n")
			for _, bad := range []string{"", "old\n" + base, stamp + "\n../" + base, stamp + "\n" + base + "\nunexpected"} {
				check(t, os.WriteFile(forkPath, []byte(bad), 0600))
				suffix := filepath.Base(forkPath)[len("fork-face-"):]
				if holderIdentity(old, suffix, "#parent") != "" || holderIdentity(old, suffix, "#fork") != "" {
					t.Fatal("ambiguous mark accepted")
				}
			}
			check(t, fork.input.Close())
			check(t, <-fork.done)
			if _, err := os.Stat(side); !os.IsNotExist(err) {
				t.Fatal("fork mark left on exit")
			}
		})
	}
}

func TestAReusedPIDClearsThePreviousForkMark(t *testing.T) {
	f := startWith(t, "bound", false, func(s *session) {
		check(t, os.WriteFile(forkMark(s.file), []byte("stale\nfork-"+ownID+".json\n"), 0600))
	})
	f.live()
	if _, err := os.Lstat(forkMark(f.file)); !os.IsNotExist(err) {
		t.Fatalf("expected no fork mark for the new parent, got %v", err)
	}
}

// Of two sessions started with --take-over one keeps the name: before it is
// attached a taker is not asked to let go, and after that it is like any other.
func TestATakerLetsGoOnlyOnceItHasTheName(t *testing.T) {
	f := start(t, "bound", true)
	f.evict <- syscall.SIGUSR2
	for len(f.evict) > 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // it has been judged, too
	c := f.live()
	f.send(another)
	c.expect(another)
	check(t, c.Answer([]byte("2"), []byte(reply)))
	f.want(reply + "\n")
	f.evict <- syscall.SIGUSR2
	c.next(link.TypeDetach)
	f.contains(parentTaken)
	f.send(call)
	f.want(refused(call, parentTaken))
}

// The session's file goes on saying take-over. A second runtime in its shell reads
// it too, and must not take the name from the session itself.
func TestASecondRuntimeTakesNothingFromItsOwnSession(t *testing.T) {
	if startTime() == "" {
		t.Skip("requires /proc")
	}
	other := exec.Command("sleep", "50")
	check(t, other.Start())
	gone := make(chan struct{})
	go func() { other.Wait(); close(gone) }()
	defer func() { other.Process.Kill(); <-gone }()
	pid := strconv.Itoa(other.Process.Pid)
	for _, tc := range []struct {
		what string
		mark string // of the other one, in this session's directory
		fork bool   // it is a fork's
		take bool
	}{
		{"alone", "", false, true},
		{"beside the session's own", processStart(other.Process.Pid), false, false},
		{"beside a dead one's mark", "1", false, true},
		{"beside a fork", processStart(other.Process.Pid), true, true},
	} {
		f := startWith(t, ownID, true, func(s *session) {
			dir := filepath.Dir(s.file)
			// Only a session that is certain of its id tells others to let go.
			env, err := os.ReadFile(s.file)
			check(t, err)
			check(t, os.WriteFile(s.file, bytes.Replace(env, []byte(`"bound"`), []byte(`"`+ownID+`"`), 1), 0600))
			if tc.mark != "" {
				check(t, os.WriteFile(filepath.Join(dir, "face-"+pid), []byte(tc.mark), 0600))
			}
			if tc.fork {
				base := "fork-" + ownID + ".json"
				snapshot(t, filepath.Join(dir, base), "#parent", token, false)
				check(t, os.WriteFile(filepath.Join(dir, "fork-face-"+pid), []byte(tc.mark+"\n"+base+"\n"), 0600))
			}
		})
		if _, a := f.accept(); a.TakeOver != tc.take {
			t.Errorf("%s: take over %v", tc.what, a.TakeOver)
		}
		if !tc.take {
			select {
			case <-gone:
				t.Fatalf("%s: that one was told to let go", tc.what)
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
}
