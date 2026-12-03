// Package upstream holds the daemon's outbound connections to its upstream
// mounts, behind ports.Upstream: one pinned HTTP/2 connection per mount, to
// that mount's own address and nowhere else, checked by a probe that carries
// the mount's token, dialled again with backoff while it is down, and closed
// for good once the mount is gone (Plans/R1.0-Release/federation.md).
package upstream

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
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
	m ports.Mount
	// probe is the URL a probe asks, built from the mount's parsed address,
	// and hostport the one address its connection may reach; probe is nil
	// for an address that does not parse, which is never dialled.
	probe    *url.URL
	hostport string
	tls      *tls.Config
	timeout  time.Duration
	// life ends when the mount is no longer held, and a dial in progress
	// ends with it.
	life   context.Context
	cancel context.CancelFunc
	rt     *http.Transport
	client *http.Client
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

var (
	errAddress   = errors.New("the mount's address is not https://host")
	errElsewhere = errors.New("a mount dials its own address alone")
	errProtocol  = errors.New("the remote does not speak h2")
)

// target is the probe URL and the one host:port of a mount's address. Core
// holds only an address its rule allows (core.mountURL); anything else is
// refused here too, and never dialled.
func target(addr string) (*url.URL, string, error) {
	u, err := url.Parse(addr)
	if err != nil || u.Opaque != "" || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(addr, "?#") {
		return nil, "", errAddress
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return u.JoinPath(probePath), net.JoinHostPort(u.Hostname(), port), nil
}

// dial is the mount's only way out: the one address its record names, a TLS
// handshake the pin or the roots decide, and h2 alone, refused before a
// request is written. It runs on the link's life, not the transport's
// context, which outlives a request: a delete ends a dial in progress.
func (l *link) dial(_ context.Context, network, addr string) (net.Conn, error) {
	if !strings.EqualFold(addr, l.hostport) {
		return nil, errElsewhere
	}
	ctx, cancel := context.WithTimeout(l.life, l.timeout)
	defer cancel()
	d := net.Dialer{KeepAlive: 30 * time.Second}
	raw, err := d.DialContext(ctx, network, l.hostport)
	if err != nil {
		return nil, err
	}
	c := &conn{Conn: raw, l: l}
	tc := tls.Client(c, l.tls)
	if err := tc.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, err
	}
	if tc.ConnectionState().NegotiatedProtocol != "h2" {
		tc.Close()
		return nil, errProtocol
	}
	l.mu.Lock()
	if l.stopped {
		l.mu.Unlock()
		tc.Close()
		return nil, errStopped
	}
	if l.conns == nil {
		l.conns = map[*conn]bool{}
	}
	l.conns[c] = true
	l.mu.Unlock()
	return tc, nil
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
	l := &link{m: m, timeout: u.opt.Timeout}
	l.life, l.cancel = context.WithCancel(context.Background())
	if probe, hostport, err := target(m.Addr); err == nil {
		l.probe, l.hostport = probe, hostport
	}
	// The pin, or the roots, decide in the handshake, before a byte of the
	// request is written (tlsdir.ClientConfig); h2 is the only protocol
	// offered.
	l.tls = tlsdir.ClientConfig(m.Pin, u.opt.Roots, "mount/"+m.Prefix+"'s pin")
	if l.probe != nil {
		l.tls.ServerName = l.probe.Hostname()
	}
	l.tls.NextProtos = []string{"h2"}
	l.rt = &http.Transport{
		DialTLSContext:    l.dial,
		ForceAttemptHTTP2: true,
		// One connection per mount. No Proxy: the mount dials its own
		// address, never one an environment variable names.
		MaxConnsPerHost: 1,
		// Kept between probes, however long: a delete closes it. A peer that
		// goes silent is found by a ping rather than by the OS.
		HTTP2: &http.HTTP2Config{SendPingTimeout: u.opt.Timeout, PingTimeout: u.opt.Timeout},
	}
	l.client = &http.Client{
		Transport: l.rt,
		// A redirect names another address, and following it would carry
		// the token there: the answer is taken as it is, and is no success.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	u.done.Add(1)
	go func() {
		defer u.done.Done()
		u.run(l)
	}()
	return l
}

// run probes a mount until it is stopped: every Every while it answers, and
// after a failure again with backoff. The journal hears each change between
// online and offline, with the reason, which never holds the token.
func (u *Upstream) run(l *link) {
	defer l.rt.CloseIdleConnections()
	defer l.online.Store(false)
	ctx := l.life
	if l.probe == nil {
		u.report(ports.Warning, fmt.Sprintf("mount %s is offline: %v", l.m.Prefix, errAddress))
		<-ctx.Done()
		return
	}
	wait, said := u.opt.MinWait, ""
	for {
		err := u.probe(ctx, l)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			l.online.Store(false)
			// The next attempt dials anew rather than reusing what failed.
			l.rt.CloseIdleConnections()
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.probe.String(), nil)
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
