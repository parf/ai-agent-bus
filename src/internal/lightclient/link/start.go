package link

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Place is the private directory of one backend: its socket, its lock and its
// log.
type Place struct{ Dir string }

// ListenerFD is where a started backend finds its listening socket.
const ListenerFD = 3

const (
	// LockWait is long enough for a backend to start or leave.
	LockWait  = 10 * time.Second
	socketMax = 103 // macOS's bound on a socket path; Linux allows a little more
)

// VersionPlace is where the sessions that began with one release share a backend.
// After an update they go on with it, and new sessions get one that knows all
// that their launcher asks for: an older one would drop it unsaid.
func VersionPlace(release string) (Place, error) {
	p, err := DefaultPlace()
	if err == nil {
		p.Dir += "-" + release
	}
	return p, err
}

// DefaultPlace is the one place of releases up to 1.1.31. It depends on the
// account alone, never on the environment: two sessions with different
// environments still share one backend.
func DefaultPlace() (Place, error) {
	uid := os.Geteuid()
	if runtime.GOOS == "linux" {
		run := "/run/user/" + strconv.Itoa(uid)
		if st, err := os.Lstat(run); err == nil && st.IsDir() && owner(st) == uid {
			return Place{run + "/agent-bus/client"}, nil
		}
	}
	u, err := user.LookupId(strconv.Itoa(uid))
	if err != nil {
		return Place{}, err
	}
	if runtime.GOOS == "darwin" {
		return Place{filepath.Join(u.HomeDir, "Library/Caches/agent-bus/client")}, nil
	}
	return Place{filepath.Join(u.HomeDir, ".local/state/agent-bus/client")}, nil
}

func (p Place) Socket() string { return filepath.Join(p.Dir, "client.sock") }
func (p Place) Log() string    { return filepath.Join(p.Dir, "backend.log") }

func owner(st fs.FileInfo) int {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return int(s.Uid)
	}
	return -1
}

// check makes the directory when it is absent, and refuses one that is not a
// real directory of this account closed to everyone else. It repairs nothing:
// a directory somebody else could write may hold somebody else's socket.
func (p Place) check() error {
	if len(p.Socket()) > socketMax {
		return fmt.Errorf("the backend's socket path is over %d bytes: %s", socketMax, p.Socket())
	}
	if err := os.MkdirAll(p.Dir, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(p.Dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || owner(st) != os.Geteuid() || st.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("%s must be a directory of this account with mode 0700, not a link", p.Dir)
	}
	return nil
}

// Lock is the start lock. It is held while a backend starts and while one
// leaves, so neither ever meets the other halfway. Release it by closing.
func (p Place) Lock(within time.Duration) (*os.File, error) {
	if err := p.check(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(p.Dir, "client.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	got := make(chan error, 1)
	go func() {
		for {
			err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
			if err != syscall.EINTR {
				got <- err
				return
			}
		}
	}()
	select {
	case err := <-got:
		if err != nil {
			f.Close()
			return nil, err
		}
		return f, nil
	case <-time.After(within):
		go func() { <-got; f.Close() }()
		return nil, fmt.Errorf("the backend's start lock %s has been held for %s", f.Name(), within.Round(time.Millisecond))
	}
}

// Dial reaches this account's backend, starting command as one when none
// answers. Connectors that race get the same backend: only the one holding the
// lock starts it, and the socket already listens when the lock is released, so
// nobody waits for the new process to be ready.
func (p Place) Dial(command ...string) (*net.UnixConn, error) {
	if err := p.check(); err != nil {
		return nil, err
	}
	conn, err := p.dial()
	if err == nil || !absent(err) {
		return conn, err
	}
	lock, err := p.Lock(LockWait)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if conn, err = p.dial(); err == nil || !absent(err) {
		return conn, err
	}
	if err := p.start(command); err != nil {
		return nil, fmt.Errorf("start the backend: %w", err)
	}
	return p.dial()
}

func absent(err error) bool {
	return errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED)
}

func (p Place) dial() (*net.UnixConn, error) {
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: p.Socket(), Net: "unix"})
	if err != nil {
		return nil, err
	}
	if uid, err := PeerUID(c); err != nil || uid != os.Geteuid() {
		c.Close()
		return nil, fmt.Errorf("%s is served by another account", p.Socket())
	}
	return c, nil
}

// start binds the socket and hands it to a detached command. The caller holds
// the lock. Nothing of this session reaches the backend: its environment is
// empty, its directory is /, and it inherits no other open file.
func (p Place) start(command []string) error {
	if len(command) == 0 || !filepath.IsAbs(command[0]) {
		return errors.New("no absolute path to start it from")
	}
	if st, err := os.Lstat(p.Socket()); err == nil {
		if st.Mode()&fs.ModeSocket == 0 {
			return fmt.Errorf("%s is not a socket", p.Socket())
		}
		if err := os.Remove(p.Socket()); err != nil {
			return err
		}
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: p.Socket(), Net: "unix"})
	if err != nil {
		return err
	}
	defer l.Close()
	l.SetUnlinkOnClose(false)
	fail := func(err error) error {
		os.Remove(p.Socket())
		return err
	}
	if err := os.Chmod(p.Socket(), 0600); err != nil { // the 0700 directory covers the moment before
		return fail(err)
	}
	file, err := l.File()
	if err != nil {
		return fail(err)
	}
	defer file.Close()
	_ = os.Rename(p.Log(), p.Log()+".1") // the last backend's, which may say why it ended
	log, err := os.OpenFile(p.Log(), os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return fail(err)
	}
	defer log.Close()
	if err := closeOnExec(); err != nil {
		return fail(err)
	}
	cmd := exec.Command(command[0], command[1:]...)
	// Nothing of this session is passed on. The one entry says nothing and
	// nobody reads it: the C code that sets agent-bus's process title crashes
	// before main when there is none.
	cmd.Env = []string{"AGENT_BUS_BACKEND=1"}
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = log, log
	cmd.ExtraFiles = []*os.File{file} // ListenerFD
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fail(err)
	}
	go cmd.Wait() // leave no zombie while this connector lives
	return nil
}

// closeOnExec keeps files this process itself inherited, a runtime's or a
// terminal's, from reaching the backend.
func closeOnExec() error {
	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if n, err := strconv.Atoi(e.Name()); err == nil && n > 2 {
			unix.CloseOnExec(n)
		}
	}
	return nil
}
