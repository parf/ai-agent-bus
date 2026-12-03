// Package upstream holds the daemon's outbound connections to its upstream
// mounts, behind ports.Upstream: one pinned HTTP/2 connection per mount, to
// that mount's own address and nowhere else, checked by a probe that carries
// the mount's token, dialled again with backoff while it is down, and closed
// for good once the mount is gone (Plans/R1.0-Release/federation.md).
package upstream

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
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

// probePath is what a probe asks the remote: its listing for the mount's
// user, which only an authenticated caller is answered, so an answer proves
// the token and brings what the mount shows.
const probePath = "/ls"

// maxListing bounds what a probe reads of a remote's listing, unless the
// mount sets its own (ports.Mount.MaxBytes).
const maxListing = 8 << 20

// Options tunes an Upstream; a zero field takes its default.
type Options struct {
	// Roots decide a mount with no pin; nil is the system's.
	Roots *x509.CertPool
	// Every is how often an online connection is probed, and so how old the
	// listing core holds may be: 10s.
	Every time.Duration
	// MinWait and MaxWait bound the backoff after a failed probe: 1s, doubled
	// up to 1m.
	MinWait, MaxWait time.Duration
	// Timeout bounds one probe: 10s.
	Timeout time.Duration
	// Report is the journal; nil is silent.
	Report func(ports.Severity, string)
	// Listed takes each listing a probe brought, with the mount it is for
	// (core's MountListed). It is called from the mount's own goroutine,
	// holding no lock of the upstream's; nil drops listings.
	Listed func(ports.Mount, []ports.Listed)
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

// failure is why a probe failed, in this daemon's own words: one of the
// categories below, or "http <status>". It is all the journal ever hears of a
// failure; an error's text, which can carry what the remote sent, never
// reaches it.
type failure string

func (f failure) Error() string { return string(f) }

const (
	failAddress  failure = "address"
	failDial     failure = "dial"
	failTLS      failure = "tls"
	failPin      failure = "pin"
	failProtocol failure = "protocol"
	failTimeout  failure = "timeout"
	failListing  failure = "listing"
)

// why is the category of a failed round trip: the dial's own, a timeout, or
// else the protocol.
func why(err error) failure {
	var f failure
	switch {
	case errors.As(err, &f):
		return f
	case timedOut(err):
		return failTimeout
	}
	return failProtocol
}

func timedOut(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout()
}

// target is the probe URL and the one host:port of a mount's address. Core
// holds only an address its rule allows (core.mountURL); anything else is
// refused here too, and never dialled.
func target(addr string) (*url.URL, string, error) {
	u, err := url.Parse(addr)
	if err != nil || u.Opaque != "" || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(addr, "?#") || !ascii(u.Hostname()) || strings.Contains(u.Hostname(), "%") {
		return nil, "", failAddress
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return u.JoinPath(probePath), net.JoinHostPort(u.Hostname(), port), nil
}

// ascii says whether a host is written as the transport dials it: net/http
// converts an internationalized one to xn--… first, which would never be the
// host:port this mount allows.
func ascii(host string) bool {
	for i := 0; i < len(host); i++ {
		if host[i] >= 0x80 {
			return false
		}
	}
	return true
}

// dial is the mount's only way out: the one address its record names, a TLS
// handshake the pin or the roots decide, and h2 alone, refused before a
// request is written. It runs on the link's life, not the transport's
// context, which outlives a request: a delete ends a dial in progress.
func (l *link) dial(_ context.Context, network, addr string) (net.Conn, error) {
	if !strings.EqualFold(addr, l.hostport) {
		return nil, failAddress
	}
	ctx, cancel := context.WithTimeout(l.life, l.timeout)
	defer cancel()
	d := net.Dialer{KeepAlive: 30 * time.Second}
	raw, err := d.DialContext(ctx, network, l.hostport)
	if err != nil {
		if timedOut(err) {
			return nil, failTimeout
		}
		return nil, failDial
	}
	c := &conn{Conn: raw, l: l}
	tc := tls.Client(c, l.tls)
	if err := tc.HandshakeContext(ctx); err != nil {
		raw.Close()
		var pin *tlsdir.PinMismatch
		switch {
		case errors.As(err, &pin):
			return nil, failPin
		case timedOut(err):
			return nil, failTimeout
		}
		return nil, failTLS
	}
	if tc.ConnectionState().NegotiatedProtocol != "h2" {
		tc.Close()
		return nil, failProtocol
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
		o.Every = 10 * time.Second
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
	u.done.Add(1)
	go func() {
		defer u.done.Done()
		u.run(l)
	}()
	return l
}

// run probes a mount until it is stopped: every Every while it answers, and
// after a failure again with backoff. The journal hears each change between
// online and offline, with the failure's category alone.
// Its connections are stop's to close, a dial in progress included (dial).
func (u *Upstream) run(l *link) {
	defer l.online.Store(false)
	ctx := l.life
	if l.probe == nil {
		u.report(ports.Warning, fmt.Sprintf("mount %s is offline: %s", l.m.Prefix, failAddress))
		<-ctx.Done()
		return
	}
	wait, said := u.opt.MinWait, failure("")
	for {
		listing, f := u.probe(ctx, l)
		if ctx.Err() != nil {
			return
		}
		if f != "" {
			l.online.Store(false)
			// The next attempt dials anew rather than reusing what failed.
			l.rt.CloseIdleConnections()
			if f != said {
				u.report(ports.Warning, fmt.Sprintf("mount %s is offline: %s", l.m.Prefix, f))
				said = f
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
		if u.opt.Listed != nil {
			u.opt.Listed(l.m, listing)
		}
		wait = u.opt.MinWait
		if !sleep(ctx, u.opt.Every) {
			return
		}
	}
}

// listed is what a probe reads of each record in a remote's listing: its
// name, kind, description and readers. Nothing else, an address included, is
// read, so nothing a remote lists can be dialled.
type listed struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Descr   string `json:"descr"`
	Readers *int   `json:"readers"`
}

// probe asks the remote's listing as the mount's user, and says why it
// failed, "" when it was answered 200 with a listing it could read. It is one
// round trip and no client: a redirect is an answer, never followed, and its
// Location is never read.
func (u *Upstream) probe(ctx context.Context, l *link) ([]ports.Listed, failure) {
	ctx, cancel := context.WithTimeout(ctx, u.opt.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.probe.String(), nil)
	if err != nil {
		return nil, failAddress
	}
	req.Header.Set(HeaderToken, l.m.Token)
	resp, err := l.rt.RoundTrip(req)
	if err != nil {
		return nil, why(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil, failure(fmt.Sprintf("http %d", resp.StatusCode))
	}
	// One JSON array and nothing after it, read whole within the cap: a
	// listing cut short, over the cap, null or followed by more is refused
	// whole, never read in part.
	limit := l.m.MaxBytes
	if limit <= 0 {
		limit = maxListing
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		if timedOut(err) {
			return nil, failTimeout
		}
		return nil, failListing
	}
	if len(body) > limit {
		return nil, failure(fmt.Sprintf("listing over %d bytes", limit))
	}
	var recs []listed
	if !bytes.HasPrefix(bytes.TrimLeft(body, " \t\r\n"), []byte("[")) || json.Unmarshal(body, &recs) != nil {
		return nil, failListing
	}
	out := make([]ports.Listed, len(recs))
	for i, r := range recs {
		out[i] = ports.Listed{Name: r.Name, Kind: r.Kind, Descr: r.Descr}
		if r.Readers != nil {
			out[i].Readers = *r.Readers
		}
	}
	return out, ""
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
