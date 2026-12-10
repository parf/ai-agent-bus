// Package relay is the edge runner's byte relay (Plans/R1.2/runner.md#edge-runners):
// one socket the runner owns, bound into each sandboxed agent, whose every
// connection is carried, byte for byte, to the one bus the runner serves.
// It parses nothing and adds nothing: the agent's own token is the only
// identity on the wire, so the relay grants no more than a network path to
// that bus would.
package relay

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
)

// Defaults: the idle limit is well past the longest consume wait, so a
// quiet long poll is never cut.
const (
	DefaultMax  = 256
	DefaultIdle = 5 * time.Minute
)

// Dialer opens one connection to the bus.
type Dialer func(context.Context) (net.Conn, error)

// Target is the dialer for a bus address: http:// or https://, a host and
// port only. The relay cannot rewrite a request's path, so an address with
// a path, query or user part is refused rather than half-honoured.
func Target(addr string) (Dialer, error) {
	u, err := url.Parse(addr)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("the relay reaches a bus at an http:// or https:// address, not %q", addr)
	}
	if h := u.Hostname(); u.Scheme == "http" && h != "localhost" && (net.ParseIP(h) == nil || !net.ParseIP(h).IsLoopback()) {
		return nil, fmt.Errorf("the relay reaches a plain http:// bus on loopback only, not %q: the token would cross the network in the clear", addr)
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return nil, fmt.Errorf("the relay reaches a bus at its host and port only, not %q", addr)
	}
	return func(ctx context.Context) (net.Conn, error) { return api.DialConn(ctx, addr) }, nil
}

// Options bound the relay: at most Max connections at once, each closed
// after Idle with no byte either way.
type Options struct {
	Max  int
	Idle time.Duration
	Log  func(string)
}

// Relay is a listening relay. Close stops it and every connection it carries.
type Relay struct {
	ln    net.Listener
	path  string
	dial  Dialer
	opt   Options
	slots chan struct{}
	wg    sync.WaitGroup
	ctx   context.Context // cancelled by Close, so a dial in flight ends with it
	stop  context.CancelFunc

	mu     sync.Mutex
	closed bool
	conns  map[net.Conn]struct{}
}

// owner is the account the relay's directory must belong to.
var owner = os.Getuid

// Listen makes the relay's socket at path, mode 0600, in a directory that
// must be the caller's own and closed to everyone else (0700), so no other
// account on the box can reach the bus through it.
func Listen(path string, dial Dialer, opt Options) (*Relay, error) {
	if opt.Max <= 0 {
		opt.Max = DefaultMax
	}
	if opt.Idle <= 0 {
		opt.Idle = DefaultIdle
	}
	if opt.Log == nil {
		opt.Log = func(string) {}
	}
	dir := filepath.Dir(path)
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("the relay's directory: %w", err)
	}
	sys, _ := st.Sys().(*syscall.Stat_t)
	if !st.IsDir() || st.Mode().Perm()&0o077 != 0 || sys == nil || int(sys.Uid) != owner() {
		return nil, fmt.Errorf("the relay's directory %s must be this account's own, mode 0700", dir)
	}
	if old, err := os.Lstat(path); err == nil {
		if old.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket; the relay does not replace it", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	return &Relay{ln: ln, path: path, dial: dial, opt: opt, slots: make(chan struct{}, opt.Max), conns: map[net.Conn]struct{}{}, ctx: ctx, stop: stop}, nil
}

// Path is the socket an agent is given.
func (r *Relay) Path() string { return r.path }

// Serve accepts until Close. A connection over the cap is closed at once.
func (r *Relay) Serve() error {
	for {
		c, err := r.ln.Accept()
		if err != nil {
			r.mu.Lock()
			closed := r.closed
			r.mu.Unlock()
			if closed {
				return nil
			}
			return err
		}
		select {
		case r.slots <- struct{}{}:
		default:
			r.opt.Log(fmt.Sprintf("relay: %d connections already; one more refused", r.opt.Max))
			c.Close()
			continue
		}
		if !r.track(c, true) {
			<-r.slots
			continue
		}
		if afterTrack != nil {
			afterTrack()
		}
		go r.pipe(c)
	}
}

// Close stops accepting, closes every carried connection and waits for
// their copies to end; the listener removes the socket.
func (r *Relay) Close() error {
	r.stop()
	r.mu.Lock()
	r.closed = true
	for c := range r.conns {
		c.Close()
	}
	r.mu.Unlock()
	err := r.ln.Close()
	r.wg.Wait()
	return err
}

// afterTrack runs in Serve between tracking a connection and starting its
// pipe; nil but in a test.
var afterTrack func()

// track records c for Close; false, and c closed, once the relay is closed.
// An agent's connection counts in the wait group under the same lock, so a
// Close that sees it tracked also waits for its pipe.
func (r *Relay) track(c net.Conn, agent bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		c.Close()
		return false
	}
	r.conns[c] = struct{}{}
	if agent {
		r.wg.Add(1)
	}
	return true
}

func (r *Relay) untrack(cs ...net.Conn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range cs {
		delete(r.conns, c)
		c.Close()
	}
}

// pipe carries one agent connection to the bus and back until either side
// ends, the pair is idle for opt.Idle, or the relay closes.
func (r *Relay) pipe(c net.Conn) {
	defer r.wg.Done()
	defer func() { <-r.slots }()
	ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
	up, err := r.dial(ctx)
	cancel()
	if err != nil {
		r.opt.Log("relay: the bus: " + err.Error())
		r.untrack(c)
		return
	}
	if !r.track(up, false) {
		r.untrack(c)
		return
	}
	defer r.untrack(c, up)
	touch := func() {
		d := time.Now().Add(r.opt.Idle)
		c.SetDeadline(d)
		up.SetDeadline(d)
	}
	touch()
	done := make(chan struct{}, 2)
	go func() { carry(up, c, touch); done <- struct{}{} }()
	go func() { carry(c, up, touch); done <- struct{}{} }()
	<-done
}

// carry copies src to dst, pushing both deadlines on with every read.
func carry(dst io.Writer, src io.Reader, touch func()) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			touch()
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
