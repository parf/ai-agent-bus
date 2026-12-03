// Package upstream holds the daemon's outbound connections to its upstream
// mounts, behind ports.Upstream: one pinned HTTP/2 connection per mount, to
// that mount's own address and nowhere else, checked by a probe that carries
// the mount's token, dialled again with backoff while it is down, and closed
// for good once the mount is gone (Plans/R1.0-Release/federation.md).
package upstream

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

// HeaderToken is the bus's credential header (internal/api.HeaderToken): the
// one place a mount's token is ever written.
const HeaderToken = "X-Agent-Bus-Token"

// probePath is what a probe asks the remote: its status, which only an
// authenticated caller is answered, so an answer proves the token.
const probePath = "/status"

// Options tunes an Upstream; a zero field takes its default.
type Options struct {
	// Roots decide a mount with no pin; nil is the system's.
	Roots *x509.CertPool
	// Every is how often an online connection is probed: 30s.
	Every time.Duration
	// MinWait and MaxWait bound the backoff after a failed probe: 1s, doubled
	// up to 1m.
	MinWait, MaxWait time.Duration
	// Timeout bounds one probe: 10s.
	Timeout time.Duration
	// Report is the journal; nil is silent.
	Report func(ports.Severity, string)
}

// Upstream is the adapter. Its zero value is not usable; call New.
type Upstream struct {
	opt   Options
	mu    sync.Mutex
	links map[string]*link
	done  sync.WaitGroup
	shut  bool
}

type link struct {
	m      ports.Mount
	client *http.Client
	cancel context.CancelFunc
	online atomic.Bool
	// conns are the connections this mount dialled and has not closed; a
	// stopped link dials no more.
	mu      sync.Mutex
	conns   map[*conn]bool
	stopped bool
}

// stop ends the mount's probes and closes its connections at once, in-flight
// ones included: a closed mount keeps nothing open. It never blocks.
func (l *link) stop() {
	l.cancel()
	l.mu.Lock()
	l.stopped = true
	conns := l.conns
	l.conns = nil
	l.mu.Unlock()
	for c := range conns {
		c.Conn.Close()
	}
}

var errStopped = errors.New("the mount is no longer held")

// dial reaches the mount's own address, which is the only one its requests
// name: the transport asks for nothing else.
func (l *link) dial(d *net.Dialer) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := d.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.stopped {
			c.Close()
			return nil, errStopped
		}
		tc := &conn{Conn: c, l: l}
		if l.conns == nil {
			l.conns = map[*conn]bool{}
		}
		l.conns[tc] = true
		return tc, nil
	}
}

type conn struct {
	net.Conn
	l *link
}

func (c *conn) Close() error {
	c.l.mu.Lock()
	delete(c.l.conns, c)
	c.l.mu.Unlock()
	return c.Conn.Close()
}

func New(o Options) *Upstream {
	if o.Every <= 0 {
		o.Every = 30 * time.Second
	}
	if o.MinWait <= 0 {
		o.MinWait = time.Second
	}
	if o.MaxWait < o.MinWait {
		o.MaxWait = max(time.Minute, o.MinWait)
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	return &Upstream{opt: o, links: map[string]*link{}}
}

// Hold keeps exactly ms connected (ports.Upstream). A mount whose fields
// changed is closed and dialled again; one no longer listed is closed, and
// nothing dials it again. It never blocks on the network.
func (u *Upstream) Hold(ms []ports.Mount) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.shut {
		return
	}
	want := make(map[string]ports.Mount, len(ms))
	for _, m := range ms {
		want[m.Prefix] = m
	}
	for prefix, l := range u.links {
		if m, ok := want[prefix]; !ok || m != l.m {
			l.stop()
			delete(u.links, prefix)
		}
	}
	for prefix, m := range want {
		if _, ok := u.links[prefix]; !ok {
			u.links[prefix] = u.start(m)
		}
	}
}

// State says whether a held mount's last probe was answered.
func (u *Upstream) State(prefix string) ports.MountState {
	u.mu.Lock()
	l := u.links[prefix]
	u.mu.Unlock()
	if l != nil && l.online.Load() {
		return ports.MountOnline
	}
	return ports.MountOffline
}

// Close closes every connection and returns once each is closed; nothing is
// held after it.
func (u *Upstream) Close() {
	u.mu.Lock()
	u.shut = true
	for prefix, l := range u.links {
		l.stop()
		delete(u.links, prefix)
	}
	u.mu.Unlock()
	u.done.Wait()
}

func (u *Upstream) start(m ports.Mount) *link {
	l := &link{m: m}
	t := &http.Transport{
		DialContext: l.dial(&net.Dialer{Timeout: u.opt.Timeout, KeepAlive: 30 * time.Second}),
		// The pin, or the roots, decide in the handshake, before a byte of
		// the request is written (tlsdir.ClientConfig).
		TLSClientConfig:   tlsdir.ClientConfig(m.Pin, u.opt.Roots, "mount/"+m.Prefix+"'s pin"),
		ForceAttemptHTTP2: true,
		// One connection per mount. No Proxy: the mount dials its own
		// address, never one an environment variable names.
		MaxConnsPerHost: 1,
		// Kept between probes, however long: a delete closes it. A peer that
		// goes silent is found by a ping rather than by the OS.
		HTTP2: &http.HTTP2Config{SendPingTimeout: u.opt.Timeout, PingTimeout: u.opt.Timeout},
	}
	l.client = &http.Client{
		Transport: t,
		// A redirect names another address, and following it would carry
		// the token there: the answer is taken as it is, and is no success.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel
	u.done.Add(1)
	go func() {
		defer u.done.Done()
		u.run(ctx, l, t)
	}()
	return l
}

// run probes a mount until it is stopped: every Every while it answers, and
// after a failure again with backoff. The journal hears each change between
// online and offline, with the reason, which never holds the token.
func (u *Upstream) run(ctx context.Context, l *link, t *http.Transport) {
	defer t.CloseIdleConnections()
	defer l.online.Store(false)
	wait, said := u.opt.MinWait, ""
	for {
		err := u.probe(ctx, l)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			l.online.Store(false)
			// The next attempt dials anew rather than reusing what failed.
			t.CloseIdleConnections()
			if why := err.Error(); why != said {
				u.report(ports.Warning, fmt.Sprintf("mount %s is offline: %s", l.m.Prefix, why))
				said = why
			}
			if !sleep(ctx, wait) {
				return
			}
			wait = backoff(wait, u.opt.MaxWait)
			continue
		}
		if !l.online.Swap(true) {
			u.report(ports.Warning, fmt.Sprintf("mount %s is online", l.m.Prefix))
			said = ""
		}
		wait = u.opt.MinWait
		if !sleep(ctx, u.opt.Every) {
			return
		}
	}
}

// probe asks the remote's status as the mount's user. Only a 200 is online.
func (u *Upstream) probe(ctx context.Context, l *link) error {
	ctx, cancel := context.WithTimeout(ctx, u.opt.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.m.Addr+probePath, nil)
	if err != nil {
		return err
	}
	req.Header.Set(HeaderToken, l.m.Token)
	resp, err := l.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("the remote refused the mount's token: %s", resp.Status)
	default:
		return fmt.Errorf("the remote answered %s", resp.Status)
	}
}

func (u *Upstream) report(sev ports.Severity, line string) {
	if u.opt.Report != nil {
		u.opt.Report(sev, line)
	}
}

// backoff doubles a wait, up to most.
func backoff(wait, most time.Duration) time.Duration {
	return min(2*wait, most)
}

// sleep waits d, or until ctx ends; it says whether d passed.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
