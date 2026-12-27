package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/cgroup"
	"github.com/parf/ai-agent-bus/internal/ports"
	"golang.org/x/sys/unix"
)

// Agents that serve themselves, wave M.9
// (Plans/R1.0-Release/TODO.md#runner-waves): `serves: itself` in agent.json.
// The runner claims the agent's token as for any agent, then keeps a fixed
// number of its processes running — each one reading its own inbox with that
// token through a client library — and restarts one that exits, with backoff.
// Unlike a one-message script, such a process is handed its token: serving
// itself is what it was written to do. It is not handed the bus secret, which
// it reads itself, as its own record's.

// The restart backoff: a process that ran for stable long is restarted at
// once the next time; one that keeps dying waits longer, up to backoffMost.
var (
	backoffFirst = time.Second
	backoffMost  = 30 * time.Second
	stable       = time.Minute
)

// stopWait is how long a stopping process has to finish before its cgroup is
// killed whole, unless agent.json gives a deadline.
const stopWait = 10 * time.Second

// socketCheck is how often a kept sandboxed process's bus socket is looked at.
var socketCheck = 2 * time.Second

// keeper keeps one self-serving agent's processes running.
type keeper struct {
	r      *runner
	s      *served
	token  string
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	hups atomic.Int64 // SIGHUPs sent: a process exiting after one is started again at once

	mu      sync.Mutex
	running map[*exec.Cmd]keptProcess // successful starts and their actual launch jails
	groups  map[*cgroup.Group]bool    // groups actually used, retained for retirement cleanup
	wake    chan struct{}             // open while a process is stopped for idleness; closed when a message waits
}

// keep starts an agent's processes and returns its keeper.
func (r *runner) keep(s *served, token string) *keeper {
	ctx, cancel := context.WithCancel(r.ctx)
	k := &keeper{r: r, s: s, token: token, ctx: ctx, cancel: cancel, running: map[*exec.Cmd]keptProcess{}, groups: map[*cgroup.Group]bool{}}
	n := s.in.Span.Max
	if n < 1 {
		n = 1
	}
	for i := 0; i < n; i++ {
		k.wg.Add(1)
		go k.loop()
	}
	fmt.Fprintf(r.say, "%s: keeping %s, %d process(es), sandbox %s\n", r.name, s.name, n, s.box.Name())
	return k
}

// A live process retains only its actual jail and current start time.
type keptProcess struct {
	jail      *jail
	startedAt time.Time
}

// snapshot counts live processes and their earliest known start.
func (k *keeper) snapshot() (int, *time.Time) {
	k.mu.Lock()
	defer k.mu.Unlock()
	var earliest time.Time
	for _, process := range k.running {
		if !process.startedAt.IsZero() && (earliest.IsZero() || process.startedAt.Before(earliest)) {
			earliest = process.startedAt
		}
	}
	if earliest.IsZero() {
		return len(k.running), nil
	}
	return len(k.running), &earliest
}

func (k *keeper) loop() {
	defer k.wg.Done()
	wait := backoffFirst
	for k.ctx.Err() == nil {
		began, ended, hups := time.Now(), time.Time{}, k.hups.Load()
		cmd, j, err := k.command()
		var sock *boundSocket
		if err == nil {
			sock, err = k.socketToWatch()
		}
		if err == nil {
			k.mu.Lock()
			if k.ctx.Err() != nil {
				err = k.ctx.Err()
			} else {
				err = cmd.Start()
				if err == nil {
					k.running[cmd] = keptProcess{jail: j, startedAt: time.Now().UTC()}
					if j.group != nil {
						k.groups[j.group] = true
					}
				}
			}
			k.mu.Unlock()
			if err == nil {
				k.r.askersAgain() // the process is the reader now: the runner's asks-only read is its last
				k.r.event(k.s, levelNotice, "process started")
			}
		}
		if cmd != nil {
			// The filter's pipe is the child's now, or nobody's.
			for _, f := range cmd.ExtraFiles {
				f.Close()
			}
		}
		if err != nil && k.ctx.Err() == nil {
			k.r.event(k.s, levelAlert, "process failed to start")
		}
		if err == nil {
			var exited, watched chan struct{}
			if sock != nil {
				exited, watched = make(chan struct{}), make(chan struct{})
				go func() {
					defer close(watched)
					k.watchSocket(cmd, j, sock, exited)
				}()
			}
			err = cmd.Wait()
			ended = time.Now()
			if exited != nil {
				// The watcher ends before this process's turn does, so stop,
				// which waits for the loops, outlives every watcher too.
				close(exited)
				<-watched
			}
			k.mu.Lock()
			delete(k.running, cmd)
			k.mu.Unlock()
		}
		if cmd != nil {
			for _, out := range []io.Writer{cmd.Stdout, cmd.Stderr} {
				if filtered, ok := out.(*stderrLine); ok {
					filtered.flush()
				}
			}
		}
		k.r.recordExit(k.s, k, cmd)
		// It ended by itself, idle: exit 0, asked by nobody, after at least its
		// idle time. A sooner one is restarted with backoff, as any other exit.
		idle := k.idle()
		wentIdle := idle > 0 && !ended.IsZero() && err == nil && k.ctx.Err() == nil && k.hups.Load() == hups &&
			(sock == nil || !sock.replaced.Load()) && ended.Sub(began) >= idle
		// Asked to end, idle, or restarted because it did not handle SIGHUP, is not a failure.
		k.r.exitEvent(k.s, cmd, k.ctx.Err() != nil || k.hups.Load() != hups || wentIdle)
		if reason, unconfigured := configurationExit(cmd, err); unconfigured && k.ctx.Err() == nil {
			k.r.notConfigured(k.s, k, reason)
			return
		}
		if j != nil && k.ctx.Err() == nil {
			k.r.checkDisk(k.s, j)
		}
		if k.ctx.Err() != nil {
			return
		}
		if wentIdle {
			k.r.event(k.s, levelNotice, "process ended, idle")
			k.untilMessage()
			wait = backoffFirst
			continue
		}
		if time.Since(began) >= stable {
			wait = backoffFirst
		}
		if k.hups.Load() != hups {
			// It did not handle SIGHUP: a fresh start reads the configuration.
			fmt.Fprintf(k.r.say, "%s: %s exited after SIGHUP (%v); restarting\n", k.r.name, k.s.name, err)
			wait = backoffFirst
			continue
		}
		fmt.Fprintf(k.r.say, "%s: %s exited (%v); restarting in %s\n", k.r.name, k.s.name, err, wait)
		k.r.askersAgain()
		select {
		case <-time.After(wait):
		case <-k.ctx.Done():
			return
		}
		if wait *= 2; wait > backoffMost {
			wait = backoffMost
		}
	}
}

// idle is how long the agent's processes run without work before they end by
// themselves, or 0 for an agent that always runs.
func (k *keeper) idle() time.Duration {
	a := k.r.launchSettings(k.s).agent
	if a.Start == "" {
		return 0
	}
	if d, err := time.ParseDuration(a.Idle); err == nil && d > 0 {
		return d
	}
	return idleDefault
}

// idling is whether a process ended for idleness and no message waits.
func (k *keeper) idling() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.wake != nil
}

// lookWait is how long one look at the inbox is held.
const lookWait = 55 * time.Second

// untilMessage returns when a message waits that no process was free to take,
// or the agent stops. However many processes have ended, one look waits for
// them all, and all start again. A message that came while the process was
// ending is still queued: it had taken nothing, so the look returns at once.
func (k *keeper) untilMessage() {
	k.mu.Lock()
	wake := k.wake
	if wake == nil {
		wake = make(chan struct{})
		k.wake = wake
		k.wg.Add(1)
		go k.look(wake)
	}
	k.mu.Unlock()
	k.r.askersAgain()
	<-wake
}

func (k *keeper) look(wake chan struct{}) {
	defer k.wg.Done()
	for k.ctx.Err() == nil {
		waits, err := k.s.bus.waiting(k.ctx, lookWait)
		if waits {
			break
		}
		if err != nil {
			select {
			case <-time.After(2 * time.Second):
			case <-k.ctx.Done():
			}
		}
	}
	k.mu.Lock()
	k.wake = nil
	k.mu.Unlock()
	close(wake)
}

// command is one process of the agent, confined as a script is, with the bus
// socket mounted in and its own identity in its environment.
func (k *keeper) command() (*exec.Cmd, *jail, error) {
	s := k.s
	launch := k.r.launchSettings(s)
	if _, err := k.r.workPath(launch.key); err != nil {
		return nil, nil, err
	}
	j := launch.jail
	if j.group != nil {
		if err := j.group.Prepare(); err != nil {
			return nil, nil, fmt.Errorf("its cgroup: %w", err)
		}
	}
	env, err := configuration(context.Background(), s.bus, s.name, launch.env)
	if err != nil {
		return nil, nil, err
	}
	env, dirRead, dirWhy := k.r.bindDir(launch.agent, launch.roots, env)
	if dirWhy != "" {
		return nil, nil, errors.New(dirWhy)
	}
	job := ports.Job{
		Argv: []string{"/bin/sh", "-c", "exec " + launch.cmd},
		Work: s.work, Read: append(launch.read, dirRead...), Over: launch.over, Net: launch.net, TmpSize: j.tmp, Seccomp: len(j.seccomp) > 0,
	}
	addr := k.r.childAddr()
	if strings.HasPrefix(addr, "/") {
		job.Bind = []string{addr}
	}
	argv := launch.box.Wrap(job)
	if j.files > 0 {
		argv = append([]string{"prlimit", fmt.Sprintf("--nofile=%d:%d", j.files, j.files), "--"}, argv...)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = s.work
	attr := &syscall.SysProcAttr{Setpgid: true}
	if j.group != nil {
		useCgroup(attr, j.group)
	}
	cmd.SysProcAttr = attr
	base := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + s.work, "LANG=C.UTF-8"}
	cmd.Env = mergeEnv(base, env, []string{
		"AGENT_BUS_NAME=" + s.name, "AGENT_BUS_TOKEN=" + k.token, "AGENT_BUS_ADDR=" + addr, "AGENT_BUS_WORK=" + s.work})
	if idle := k.idle(); idle > 0 {
		cmd.Env = mergeEnv(cmd.Env, []string{"AGENT_BUS_IDLE=" + strconv.FormatFloat(idle.Seconds(), 'f', -1, 64)})
	}
	private := append(append([]string{}, launch.secretEnv...), "AGENT_BUS_TOKEN="+k.token)
	cmd.Stdout = secretStderr(prefixed{k.r.say, s.name + ": "}, private)
	cmd.Stderr = k.r.stderrOf(s, private)
	if len(j.seccomp) > 0 {
		rd, wr, err := os.Pipe()
		if err != nil {
			return nil, nil, err
		}
		_, werr := wr.Write(j.seccomp)
		wr.Close()
		if werr != nil {
			rd.Close()
			return nil, nil, werr
		}
		cmd.ExtraFiles = []*os.File{rd}
	}
	return cmd, j, nil
}

// hangup tells each process its configuration changed: SIGHUP, to reread it
// and keep serving (Plans/R1.0-Release/runner.md#stop-and-reload). One that
// does not handle it exits, and is started again at once.
func (k *keeper) hangup() {
	k.hups.Add(1)
	k.signal(syscall.SIGHUP)
	fmt.Fprintf(k.r.say, "%s: %s: its configuration changed; sent SIGHUP\n", k.r.name, k.s.name)
}

// stop ends the agent: no more restarts, SIGTERM to its own processes — not
// to bubblewrap, which would take them down without their drain — then, after
// the deadline, the whole cgroup killed. It returns when every loop is done.
func (k *keeper) stop() {
	k.cancel()
	wait := k.deadline()
	k.signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() { k.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(wait):
		k.signal(syscall.SIGKILL)
		<-done
	}
	fmt.Fprintf(k.r.say, "%s: %s stopped\n", k.r.name, k.s.name)
}

// deadline is how long a process asked to stop has before it is killed.
func (k *keeper) deadline() time.Duration {
	if d, err := time.ParseDuration(k.r.launchSettings(k.s).agent.Deadline); err == nil && d > 0 {
		return d
	}
	return stopWait
}

// A sandbox mounts the bus socket as a file, and the mount keeps the inode it
// found. A daemon that restarts makes a new socket at the same path, which a
// running process cannot see: it would retry the dead one forever (J30). So a
// kept sandboxed process is restarted when the socket at that path is replaced.
// The socket's directory is not mounted instead: it also holds the account
// sockets, and the runner account's would hand the agent the runner's identity.
type boundSocket struct {
	path     string
	id       socketID
	replaced atomic.Bool // the process was stopped for a new socket
}

// socketID tells one socket file from the next at the same path: its device,
// its inode and its change time, all from one stat. The change time is there
// because a filesystem on disk hands a freed inode number straight to the next
// file, so a daemon's new socket can carry the old one's (J188). Nothing
// changes mode or owner of a socket that is live, so the time moves only when
// the file is made, with one window: the daemon binds a socket and then sets
// its mode and owner, and an identity read between the two differs from the
// next one. That costs one extra restart. A replacement that gets the same
// inode within the filesystem's timestamp step would go unseen; a daemon does
// not restart that fast.
type socketID struct {
	dev, ino    uint64
	csec, cnsec int64
}

func socketIdentity(path string) (socketID, bool) {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return socketID{}, false
	}
	return socketID{dev: uint64(st.Dev), ino: uint64(st.Ino), csec: int64(st.Ctim.Sec), cnsec: int64(st.Ctim.Nsec)}, true
}

// socketToWatch is the bus socket a process about to start gets mounted, or
// nil: no socket path, or no sandbox, whose process opens the path afresh.
// It is read just before the start, so a socket replaced in between costs one
// extra restart. With no socket at the path the start is refused, and the loop
// retries with backoff: one that appeared before the mount would otherwise run
// unwatched for good.
func (k *keeper) socketToWatch() (*boundSocket, error) {
	addr := k.r.childAddr()
	if !strings.HasPrefix(addr, "/") || k.r.launchSettings(k.s).box.Name() == "off" {
		return nil, nil
	}
	id, ok := socketIdentity(addr)
	if !ok {
		return nil, fmt.Errorf("no bus socket at %s yet", addr)
	}
	return &boundSocket{path: addr, id: id}, nil
}

// watchSocket stops one process, as stop does, once another socket is at the
// path it was given; the loop then starts it again with the live one. A path
// with no socket yet is a daemon still starting, and is waited out.
func (k *keeper) watchSocket(cmd *exec.Cmd, j *jail, sock *boundSocket, exited <-chan struct{}) {
	tick := time.NewTicker(socketCheck)
	defer tick.Stop()
	for {
		select {
		case <-exited:
			return
		case <-k.ctx.Done():
			return
		case <-tick.C:
		}
		id, ok := socketIdentity(sock.path)
		if !ok || id == sock.id {
			continue
		}
		fmt.Fprintf(k.r.say, "%s: %s: the bus socket was replaced; restarting it\n", k.r.name, k.s.name)
		sock.replaced.Store(true)
		k.signalOne(cmd, j, syscall.SIGTERM)
		select {
		case <-exited:
		case <-k.ctx.Done():
		case <-time.After(k.deadline()):
			k.signalOne(cmd, j, syscall.SIGKILL)
		}
		return
	}
}

// signalOne sends sig to one process and what it started, never to the rest
// of the agent's cgroup: its siblings share it, and one may already run on the
// new socket (J30b). As in stop, TERM skips bubblewrap so the agent can drain;
// KILL takes bubblewrap too, and its --die-with-parent ends the sandbox.
func (k *keeper) signalOne(cmd *exec.Cmd, j *jail, sig syscall.Signal) {
	if cmd.Process == nil {
		return
	}
	if j == nil || j.group == nil {
		syscall.Kill(-cmd.Process.Pid, sig)
		return
	}
	for _, pid := range descendants(cmd.Process.Pid) {
		if sig != syscall.SIGKILL {
			if comm, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid)); strings.TrimSpace(string(comm)) == "bwrap" {
				continue
			}
		}
		syscall.Kill(pid, sig)
	}
}

// descendants is root and every process below it, from /proc. A sandbox's own
// processes stay its descendants: bubblewrap's new session and namespaces
// change neither their parent nor what this namespace sees of them.
func descendants(root int) []int {
	entries, _ := os.ReadDir("/proc")
	children := map[int][]int{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			continue
		}
		// pid (comm) state ppid ...: comm may hold spaces and parentheses.
		i := strings.LastIndexByte(string(stat), ')')
		fields := strings.Fields(string(stat[i+1:]))
		if i < 0 || len(fields) < 2 {
			continue
		}
		if ppid, err := strconv.Atoi(fields[1]); err == nil {
			children[ppid] = append(children[ppid], pid)
		}
	}
	out := []int{root}
	for n := 0; n < len(out); n++ {
		out = append(out, children[out[n]]...)
	}
	return out
}

// signal sends sig to the agent's own processes: those in its cgroup that are
// not bubblewrap, or, with the sandbox off, each process group it started.
func (k *keeper) signal(sig syscall.Signal) {
	k.mu.Lock()
	defer k.mu.Unlock()
	seen := make(map[*cgroup.Group]bool)
	for cmd, process := range k.running {
		j := process.jail
		if j.group != nil {
			if !seen[j.group] {
				signalGroup(j.group, sig)
				seen[j.group] = true
			}
		} else {
			syscall.Kill(-cmd.Process.Pid, sig)
		}
	}
}

func signalGroup(g *cgroup.Group, sig syscall.Signal) {
	if sig == syscall.SIGKILL {
		_ = g.Kill()
		return
	}
	b, _ := os.ReadFile(filepath.Join(g.Path(), "cgroup.procs"))
	for _, f := range strings.Fields(string(b)) {
		pid, err := strconv.Atoi(f)
		if err != nil {
			continue
		}
		if comm, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid)); strings.TrimSpace(string(comm)) == "bwrap" {
			continue
		}
		syscall.Kill(pid, sig)
	}
}
