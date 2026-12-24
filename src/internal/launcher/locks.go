package launcher

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// Locks are the ones this launcher holds in the bindings' directory: on a bus
// name, a label or a conversation, one launcher each. Both launchers take the
// same ones.
//
// A lock is a directory with its holder's owner file in it. It is published
// whole, so one that is being taken always names its owner; one that is being
// given up is empty for a moment, and free. A claimant removes only the owner
// files it has read, and every owner's has a new name, so it never removes a
// new holder's.
type Locks struct {
	dir  string
	mu   sync.Mutex
	held map[string]string // the lock's directory: our owner file in it
}

// OpenLocks takes none yet. Two values never share a lock, in one process either.
func OpenLocks(b Bindings) (*Locks, error) {
	if b.dir == "" {
		return nil, errors.New("the session bindings are not open")
	}
	return &Locks{dir: b.dir, held: map[string]string{}}, nil
}

func (l *Locks) path(key string) string { return filepath.Join(l.dir, hash(key)+".lock") }

// Lock says whether the lock is ours now. A dead launcher's is taken from it.
func (l *Locks) Lock(key string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	path := l.path(key)
	if l.held[path] != "" {
		return true, nil
	}
	whole, err := os.MkdirTemp(l.dir, filepath.Base(path)+".")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(whole) // gone when it became the lock
	own := ownerFile()
	if err := os.WriteFile(filepath.Join(whole, own), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return false, err
	}
	for {
		// Not os.Rename, which refuses any directory in the way: an empty one is
		// what a launcher left that died while it removed the lock.
		err := syscall.Rename(whole, path)
		if err == nil {
			l.held[path] = own
			return true, nil
		}
		if !taken(err) {
			return false, fmt.Errorf("lock %s: %w", path, err)
		}
		// A round goes on only when a dead launcher's is gone, by us or by
		// another claimant.
		if freed, err := retire(path); !freed {
			return false, err
		}
	}
}

// Holds says whether this value took the lock and has not given it up.
func (l *Locks) Holds(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held[l.path(key)] != ""
}

// Holder is the pid in the lock, or 0 when nobody has it or it is just being
// passed on. The process may be dead.
func (l *Locks) Holder(key string) (int, error) {
	in, err := owners(l.path(key))
	if len(in) != 1 {
		return 0, err
	}
	return in[0].pid, nil
}

// Pass gives a lock of ours to the living launcher that holds the lock offer,
// and says its pid, or 0 when nobody waits there any more: then nothing has
// changed. The pid decides, also beside an error: the lock is the other's then,
// and only our own file could not be removed. The other's own owner file moves
// over before ours goes, so the lock is never empty, and nobody has read the new
// name in it yet, so nobody can remove it.
func (l *Locks) Pass(key, offer string) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	path, waiting := l.path(key), l.path(offer)
	own := l.held[path]
	if own == "" {
		return 0, nil
	}
	in, err := owners(waiting)
	if len(in) != 1 || !in[0].living() {
		return 0, err
	}
	err = syscall.Rename(filepath.Join(waiting, in[0].file), filepath.Join(path, in[0].file))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil // it stopped waiting meanwhile
	}
	if err != nil {
		return 0, err
	}
	delete(l.held, path)
	return in[0].pid, remove(filepath.Join(path, own))
}

// Settle ends an offer of ours and says whether the lock was passed to it.
// Whoever moves the offer's owner file first decides: removed here, it can never
// be passed any more; gone already, it is in the lock, which is ours then. The
// answer true decides, also beside an error: only the old launcher's file or the
// offer's empty folder could not be removed. A false beside an error may not be
// the last word: the offer can still stand and be taken. Settle again or Close
// before giving up.
func (l *Locks) Settle(key, offer string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	path, waiting := l.path(key), l.path(offer)
	own := l.held[waiting]
	if own == "" {
		return false, nil
	}
	passed := false
	if err := os.Remove(filepath.Join(waiting, own)); errors.Is(err, fs.ErrNotExist) {
		_, err := os.Lstat(filepath.Join(path, own))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		passed = err == nil
	} else if err != nil {
		return false, err
	}
	delete(l.held, waiting)
	left := removeEmpty(waiting)
	if !passed {
		return false, left
	}
	l.held[path] = own
	// The old launcher removes its own; one that died in between left it to us.
	in, err := os.ReadDir(path)
	for _, f := range in {
		if f.Name() != own {
			err = errors.Join(err, remove(filepath.Join(path, f.Name())))
		}
	}
	return true, errors.Join(left, err)
}

// Unlock gives up a lock of ours, and leaves anybody else's alone.
func (l *Locks) Unlock(key string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.release(l.path(key))
}

// Close gives up all of them.
func (l *Locks) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var err error
	for path := range l.held {
		err = errors.Join(err, l.release(path))
	}
	return err
}

func (l *Locks) release(path string) error {
	own := l.held[path]
	if own == "" {
		return nil
	}
	delete(l.held, path)
	if err := remove(filepath.Join(path, own)); err != nil {
		return err
	}
	return removeEmpty(path)
}

// retire removes a lock whose owners are all dead, and only the owner files it
// has read: another claimant's have other names. There are two when both sides
// of a take-over died in its middle.
func retire(path string) (bool, error) {
	in, err := owners(path)
	if len(in) == 0 || slices.ContainsFunc(in, owner.living) {
		return false, err
	}
	for _, o := range in {
		err = errors.Join(err, remove(filepath.Join(path, o.file)))
	}
	err = errors.Join(err, removeEmpty(path))
	return err == nil, err
}

// An owner is what a lock says of a launcher: its pid, and when that process
// started, so that another program with its pid now is not taken for it. The
// time counts only in the pid namespace it was read in; elsewhere, and where a
// file does not say it, the pid alone decides.
type owner struct {
	file    string
	pid     int
	started string
}

var (
	ownerName = regexp.MustCompile(`^pid\.[a-f0-9-]+$`)
	// The rest is in the name because an older launcher reads the text as the pid and nothing else.
	ownerStart = regexp.MustCompile(`^pid\.[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}-([0-9]+)-([0-9]+)$`)
	digits     = regexp.MustCompile(`[0-9]+`)
)

func ownerFile() string {
	id := make([]byte, 16)
	rand.Read(id) // never fails
	name := fmt.Sprintf("pid.%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	if started, space := startTime(os.Getpid()), pidSpace(); started != "" && space != "" {
		name += "-" + started + "-" + space
	}
	return name
}

// owners are all of a lock's, or none when it is gone, just changing, or holds
// anything that no launcher wrote.
func owners(path string) ([]owner, error) {
	files, err := os.ReadDir(path)
	var in []owner
	for _, f := range files {
		if !ownerName.MatchString(f.Name()) {
			return nil, nil
		}
		text, err := os.ReadFile(filepath.Join(path, f.Name()))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		pid, err := strconv.ParseInt(strings.TrimSpace(string(text)), 10, 32)
		if err != nil || pid <= 0 {
			return nil, nil
		}
		o := owner{file: f.Name(), pid: int(pid)}
		if says := ownerStart.FindStringSubmatch(o.file); says != nil && says[2] == pidSpace() {
			o.started = says[1]
		}
		in = append(in, o)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return in, err
}

func (o owner) living() bool {
	if now := startTime(o.pid); o.started != "" && now != "" {
		return now == o.started
	}
	// Another account's process is there too, though it is not ours to signal.
	return !errors.Is(syscall.Kill(o.pid, 0), syscall.ESRCH)
}

// Where this folder is missing (macOS), nothing can be read and the pid alone
// decides.
var proc = "/proc"

// startTime is field 22 of a process's stat, counted from the last ")": its name
// may have any characters.
func startTime(pid int) string {
	text, _ := os.ReadFile(filepath.Join(proc, strconv.Itoa(pid), "stat"))
	stat := string(text)
	if fields := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:]); len(fields) > 19 {
		return fields[19]
	}
	return ""
}

// pidSpace is the number of the pid namespace that this process counts in.
func pidSpace() string {
	link, _ := os.Readlink(filepath.Join(proc, "self/ns/pid"))
	return digits.FindString(link)
}

func taken(err error) bool {
	return errors.Is(err, syscall.EEXIST) || errors.Is(err, syscall.ENOTEMPTY)
}

func remove(file string) error {
	if err := os.Remove(file); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// removeEmpty leaves a directory that somebody else is in.
func removeEmpty(dir string) error {
	if err := remove(dir); !taken(err) {
		return err
	}
	return nil
}
