// Package upstream holds the daemon's outbound connections to its upstream
// mounts, behind ports.Upstream: one pinned HTTP/2 connection per mount, to
// that mount's own address and nowhere else, checked by a probe that carries
// the mount's token, dialled again with backoff while it is down, and closed
// for good once the mount is gone (Plans/R1.0-Release/federation.md).
package upstream

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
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

// sendPath and consumePath are where a forward goes and where its answers
// are read: the remote's own send, and its consume of the mount user's own
// inbox.
const (
	sendPath    = "/send"
	consumePath = "/consume"
	// statusPath is where a mount asks its user's own remote name.
	statusPath = "/status"
	// identityPath is where the remote says its release; it needs no token.
	identityPath = "/identity"
)

// maxAnswer bounds what one read of an answer, or of a send's acceptance,
// takes of the remote: a message is at most 1 MiB of JSON
// (docs/09-daemon-api.md), and its envelope rides on top.
const maxAnswer = 2 << 20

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
	// Answered takes each message read from the mount user's remote inbox
	// under the mount's tag (core's MountAnswered), once every forward that
	// was in flight when it was read has been accepted. It is called from the
	// mount's own goroutine, holding no lock of the upstream's; nil drops
	// them.
	Answered func(ports.Mount, ports.Answer)
	// Refusal says whether a status and kind pair is one an agent-bus
	// refuses with (api.Refusal): a remote's 4xx is its refusal only under
	// such a pair. Nil leaves every 4xx's outcome unknown.
	Refusal func(status int, kind string) bool
	// Poll is how long one read of a mount's answers waits on the remote:
	// 25s.
	Poll time.Duration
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
	// probe is the URL a probe asks, built from the mount's parsed address
	// like send and consume, and hostport the one address its connection
	// may reach; probe is nil for an address that does not parse, which is
	// never dialled.
	probe, send, consume *url.URL
	// base is the remote's address, which every key-value and lock route
	// is joined to.
	base     *url.URL
	hostport string
	// tag marks every message this mount forwards, and is the one tag its
	// answers are read under, so the mount user's other messages stay on the
	// remote. It is 128 random bits, new for each mount held, and goes
	// nowhere but the remote: no journal line or error carries it.
	tag string
	// flight is held shared by each forward until the remote's id for it
	// is recorded, and taken alone, for a moment, before an answer is
	// handed on: an answer never overtakes the acceptance of its question.
	flight  sync.RWMutex
	tls     *tls.Config
	timeout time.Duration
	// life ends when the mount is no longer held, and a dial in progress
	// ends with it.
	life   context.Context
	cancel context.CancelFunc
	rt     *http.Transport
	online atomic.Bool
	// marks is what the journal last said of "relayed" at this remote.
	marks atomic.Int32
	// wake asks the probe to run now rather than at its next turn (down).
	wake chan struct{}
	// conns are the connections this mount dialled and has not closed; a
	// stopped link dials no more. you is the mount's user's remote name,
	// once a call has needed it (Upstream.you).
	mu      sync.Mutex
	conns   map[*conn]bool
	you     string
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

// up says whether the mount is still held and online.
func (l *link) up() bool { return l.life.Err() == nil && l.online.Load() }

// down marks the link offline at once and wakes its probe, which then says
// whether it is: once a call could not reach the remote, the next ones fail
// at once rather than until the next probe.
func (l *link) down() {
	l.online.Store(false)
	select {
	case l.wake <- struct{}{}:
	default:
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
	failNotHeld  failure = "not held"
	failOffline  failure = "offline"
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

// target is the mount's address as a URL and its one host:port. Core holds
// only an address its rule allows (core.mountURL); anything else is refused
// here too, and never dialled.
func target(addr string) (*url.URL, string, error) {
	u, err := url.Parse(addr)
	if err != nil || u.Opaque != "" || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(addr, "?#") || !ascii(u.Hostname()) || strings.Contains(u.Hostname(), "%") {
		return nil, "", failAddress
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return u, net.JoinHostPort(u.Hostname(), port), nil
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
	if o.Poll <= 0 {
		o.Poll = 25 * time.Second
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
	l := &link{m: m, timeout: u.opt.Timeout, tag: newTag(), wake: make(chan struct{}, 1)}
	l.life, l.cancel = context.WithCancel(context.Background())
	if base, hostport, err := target(m.Addr); err == nil {
		l.probe, l.send, l.consume, l.base = base.JoinPath(probePath), base.JoinPath(sendPath), base.JoinPath(consumePath), base
		l.hostport = hostport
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
	u.done.Add(2)
	go func() {
		defer u.done.Done()
		u.run(l)
	}()
	go func() {
		defer u.done.Done()
		u.answers(l)
	}()
	return l
}

// newTag is a mount's tag: 128 bits from the system's random source.
func newTag() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("upstream: no random source: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// run probes a mount until it is stopped: every Every while it answers, and
// after a failure again with backoff. The journal hears each change between
// online and offline, with the failure's category alone; a call that marked
// the link down (down) wakes it, and the journal hears only what the probe
// then finds. Its connections are stop's to close, a dial in progress
// included (dial).
func (u *Upstream) run(l *link) {
	defer l.online.Store(false)
	ctx := l.life
	if l.probe == nil {
		u.report(ports.Warning, fmt.Sprintf("mount %s is offline: %s", l.m.Prefix, failAddress))
		<-ctx.Done()
		return
	}
	wait, said, shown := u.opt.MinWait, failure(""), false
	for {
		listing, f := u.probe(ctx, l)
		if ctx.Err() != nil {
			return
		}
		if f != "" {
			l.online.Store(false)
			shown = false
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
		l.online.Store(true)
		if !shown {
			u.report(ports.Warning, fmt.Sprintf("mount %s is online", l.m.Prefix))
			said, shown = "", true
		}
		if u.opt.Listed != nil {
			u.opt.Listed(l.m, listing)
		}
		wait = u.opt.MinWait
		if !l.sleep(ctx, u.opt.Every) {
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

// sent is what a forward tells the remote: the remote name, the body or
// ask, the caller's topic, the mount's own tag, the caller's ttl and the
// wait the remote has, and for a call where its answer goes: to the mount's
// user, under the call's own reply topic and the mount's tag, as
// `agent-bus call` names its own inbox. The remote's daemon sets the sender,
// the mount's user; nothing names the local caller or its message.
type sent struct {
	To      string   `json:"to"`
	Body    string   `json:"body,omitempty"`
	Topic   string   `json:"topic,omitempty"`
	Tag     string   `json:"tag"`
	Ask     string   `json:"ask,omitempty"`
	TTL     string   `json:"ttl,omitempty"`
	Wait    string   `json:"wait,omitempty"`
	ReplyTo *replyTo `json:"reply_to,omitempty"`
	Relayed bool     `json:"relayed,omitempty"`
}

// replyTo is where a call's answer goes on the remote (docs/09-daemon-api.md).
type replyTo struct {
	Name  string `json:"name"`
	Topic string `json:"topic"`
	Tag   string `json:"tag"`
}

// forwardFailure is why a forward failed, in this daemon's words, and which
// of the three failures it was (ports.ErrNotSent, ErrRefused or
// ErrOutcomeUnknown).
type forwardFailure struct {
	why   failure
	class error
}

func (f forwardFailure) Error() string   { return string(f.why) + "; " + f.class.Error() }
func (f forwardFailure) Unwrap() []error { return []error{f.why, f.class} }

// Forward sends one message to a held mount's remote as its user
// (ports.Upstream), marked as relayed whatever the caller stated. A mount
// that is not held as m, or whose connection is down, fails at once, and
// nothing is dialled for it. A failure before the request is written sent
// nothing; a 4xx is the remote refusing it; anything after the request went
// out, a 5xx included, leaves the outcome unknown.
//
// It is one round trip, bounded by ctx and the probe timeout, and nothing is
// sent twice, with one exception. A remote older than firstRelayed refuses
// every message that has the field, unread. After that refusal the remote is
// asked for its release, and an older one is sent the message once more,
// without the field. All of it has the time of the one round trip, the second
// try's wait for its turn included.
func (u *Upstream) Forward(ctx context.Context, m ports.Mount, out ports.Outbound, accepted func(id string) error) error {
	u.mu.Lock()
	l := u.links[m.Prefix]
	u.mu.Unlock()
	started := time.Now()
	if l == nil || l.m != m || l.send == nil {
		return forwardFailure{failNotHeld, ports.ErrNotSent}
	}
	msg := sent{To: out.To, Body: out.Body, Topic: out.Topic, Tag: l.tag, Ask: out.Ask, TTL: out.TTL, Relayed: true}
	if out.Reply != "" {
		you, err := u.you(ctx, l)
		if err != nil {
			return err
		}
		msg.ReplyTo = &replyTo{Name: you, Topic: out.Reply, Tag: l.tag}
	}
	if out.Wait > 0 {
		msg.Wait = out.Wait.String()
	}
	var over time.Time // when the time of the first try ends, and of all that follows it
	err := l.inFlight(func() error {
		over = time.Now().Add(u.opt.Timeout)
		return u.post(ctx, m, msg, accepted)
	})
	var no ports.Refusal
	switch {
	case err == nil:
		u.say(l, marked)
		return nil
	case !errors.As(err, &no) || no != ports.Refusal{Status: http.StatusBadRequest, Kind: "malformed"}:
		return err
	}
	ctx, cancel := context.WithDeadline(ctx, over)
	defer cancel()
	switch v, read := u.release(ctx, l); {
	case !read && (ctx.Err() != nil || !l.up()):
		return err // the question was cut short, which says nothing of the remote
	case !read:
		u.say(l, hidden)
		return err
	case !older(v):
		return err
	}
	u.say(l, unmarked)
	msg.Relayed = false
	return l.inFlight(func() error {
		// The clock decides: a context that ran out may not have heard of it.
		if end, _ := ctx.Deadline(); ctx.Err() != nil || !time.Now().Before(end) {
			return err
		}
		if out.Wait > 0 {
			msg.Wait = (out.Wait - time.Since(started)).String()
		}
		return u.post(ctx, m, msg, accepted)
	})
}

// inFlight runs one try to send: the remote's answers wait until its id is
// recorded.
func (l *link) inFlight(try func() error) error {
	l.flight.RLock()
	defer l.flight.RUnlock()
	return try()
}

// post is one try to send msg.
func (u *Upstream) post(ctx context.Context, m ports.Mount, msg sent, accepted func(id string) error) error {
	body, err := u.call(ctx, m, http.MethodPost, sendPath, nil, msg, maxAnswer)
	if err != nil {
		return err
	}
	var took struct {
		ID string `json:"message_id"`
	}
	if json.Unmarshal(body, &took) != nil || took.ID == "" {
		return forwardFailure{failProtocol, ports.ErrOutcomeUnknown}
	}
	return accepted(took.ID)
}

// firstRelayed is the first release that takes "relayed" on a send. It is no
// version of ours: it stays when that rises.
const firstRelayed = "1.1.27"

// numbers reads a release, which is three plain numbers and nothing else.
func numbers(release string) (v [3]int, ok bool) {
	parts := strings.Split(release, ".")
	if len(parts) != len(v) {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 31)
		if err != nil {
			return v, false
		}
		v[i] = int(n)
	}
	return v, true
}

func older(v [3]int) bool {
	first, _ := numbers(firstRelayed)
	return slices.Compare(v[:], first[:]) < 0
}

// What becomes of a mount's messages at its remote, as the journal says it.
const (
	marked int32 = iota
	unmarked
	hidden
)

var marksLine = [...]string{
	marked:   "mount %s: the remote takes the relayed field again",
	unmarked: "mount %s: the remote is older than " + firstRelayed + ", so its messages go without the relayed field; update the remote",
	hidden:   "mount %s: the remote refused a message and its version cannot be read; if it is older than " + firstRelayed + ", update it",
}

// say journals what becomes of the mount's messages, once at each change.
func (u *Upstream) say(l *link, now int32) {
	if l.marks.Swap(now) != now {
		u.report(ports.Warning, fmt.Sprintf(marksLine[now], l.m.Prefix))
	}
}

// release asks the remote for its release. The question carries no token, and
// its failure says nothing of the link: a send finds that out. It has half
// the time of a try, so that a remote which never answers it can be told from
// a message whose time is over.
func (u *Upstream) release(ctx context.Context, l *link) (v [3]int, read bool) {
	if !l.up() {
		return v, false
	}
	ctx, cancel := context.WithTimeout(ctx, u.opt.Timeout/2)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.base.JoinPath(identityPath).String(), nil)
	if err != nil {
		return v, false
	}
	resp, err := l.rt.RoundTrip(req)
	if err != nil {
		return v, false
	}
	defer resp.Body.Close()
	var said struct {
		Version string `json:"version"`
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRefusal))
	if err != nil || resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &said) != nil {
		return v, false
	}
	return numbers(said.Version)
}

// you is the mount's user's own name on the remote, which a call's answer is
// routed to: asked of the remote's status the first time a call needs it,
// and kept for the link. A failure to learn it sends nothing of the call.
func (u *Upstream) you(ctx context.Context, l *link) (string, error) {
	l.mu.Lock()
	name := l.you
	l.mu.Unlock()
	if name != "" {
		return name, nil
	}
	raw, err := u.call(ctx, l.m, http.MethodGet, statusPath, nil, nil, maxAnswer)
	if err != nil {
		var f forwardFailure
		if errors.As(err, &f) {
			return "", forwardFailure{f.why, ports.ErrNotSent}
		}
		return "", forwardFailure{failProtocol, ports.ErrNotSent}
	}
	var st struct {
		You string `json:"you"`
	}
	if json.Unmarshal(raw, &st) != nil || st.You == "" {
		return "", forwardFailure{failProtocol, ports.ErrNotSent}
	}
	l.mu.Lock()
	l.you = st.You
	l.mu.Unlock()
	return st.You, nil
}

// call is one round trip to a held mount's remote as its user: a request
// to path, with query, and with in as its JSON body unless in is nil. A
// mount that is not held as m, or whose connection is down, fails at once,
// and nothing is dialled for it. It is bounded by ctx and the probe timeout,
// and never sent again. A failure before the request is written sent
// nothing; a 4xx that is the remote's own refusal is a ports.Refusal;
// anything else after the request went out, a 5xx, an intermediary's 4xx or
// an answer over limit bytes included, leaves the outcome unknown. It
// answers a 200's body.
func (u *Upstream) call(ctx context.Context, m ports.Mount, method, path string, query url.Values, in any, limit int) ([]byte, error) {
	u.mu.Lock()
	l := u.links[m.Prefix]
	u.mu.Unlock()
	if l == nil || l.m != m || l.base == nil {
		return nil, forwardFailure{failNotHeld, ports.ErrNotSent}
	}
	if !l.online.Load() {
		return nil, forwardFailure{failOffline, ports.ErrNotSent}
	}
	ctx, cancel := context.WithTimeout(ctx, u.opt.Timeout)
	defer cancel()
	var body io.Reader = http.NoBody
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return nil, forwardFailure{failProtocol, ports.ErrNotSent}
		}
		body = bytes.NewReader(raw)
	}
	target := l.base.JoinPath(path)
	target.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, forwardFailure{failAddress, ports.ErrNotSent}
	}
	// Never replayed: without GetBody the transport sends the request again
	// only while none of it was written, so a stream that fails after the
	// remote may have read it ends here, as unknown.
	req.GetBody = nil
	req.Header.Set(HeaderToken, l.m.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := l.rt.RoundTrip(req)
	if err != nil {
		// The remote could not be reached, or its connection failed: the
		// link is down until the probe it wakes finds otherwise. A call's
		// own wait running out says nothing of the remote, and an answer,
		// any refusal or error status included, is no failure of the link.
		if !errors.Is(err, errStopped) && ctx.Err() == nil {
			l.down()
		}
		// A dial that failed wrote nothing; a request that went out and
		// lost its answer may have been taken.
		switch f := why(err); {
		case errors.Is(err, errStopped):
			return nil, forwardFailure{failNotHeld, ports.ErrNotSent}
		case f == failAddress || f == failDial || f == failTLS || f == failPin:
			return nil, forwardFailure{f, ports.ErrNotSent}
		default:
			return nil, forwardFailure{f, ports.ErrOutcomeUnknown}
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		defer io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		if kind := u.refusal(resp); kind != "" {
			return nil, forwardFailure{failure(fmt.Sprintf("the remote answered http %d, %s", resp.StatusCode, kind)), ports.Refusal{Status: resp.StatusCode, Kind: kind}}
		}
		return nil, forwardFailure{failure(fmt.Sprintf("the remote answered http %d", resp.StatusCode)), ports.ErrOutcomeUnknown}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, forwardFailure{why(err), ports.ErrOutcomeUnknown}
	}
	if len(raw) > limit {
		return nil, forwardFailure{failure("the remote's answer is over its bound"), ports.ErrOutcomeUnknown}
	}
	return raw, nil
}

// maxRefusal bounds the body a remote's refusal is read from.
const maxRefusal = 64 << 10

// refusal is the kind of a remote's own refusal: a 4xx whose body is one
// JSON object holding exactly "error" and "kind", each once and each a
// string, and nothing after it, under a status and kind pair an agent-bus
// refuses with (Options.Refusal). Anything else, an intermediary's 4xx
// included, is "": the remote may have taken the message. Only the kind is
// kept; the remote's words never are.
func (u *Upstream) refusal(resp *http.Response) string {
	if resp.StatusCode < 400 || resp.StatusCode > 499 || u.opt.Refusal == nil {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRefusal+1))
	if err != nil || len(body) > maxRefusal {
		return ""
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return ""
	}
	got := map[string]string{}
	for dec.More() {
		k, err := dec.Token()
		key, ok := k.(string)
		if err != nil || !ok || key != "error" && key != "kind" {
			return ""
		}
		if _, twice := got[key]; twice {
			return ""
		}
		v, err := dec.Token()
		if got[key], ok = v.(string); err != nil || !ok {
			return ""
		}
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') {
		return ""
	}
	if _, err := dec.Token(); err != io.EOF {
		return ""
	}
	kind, said := got["kind"]
	if _, wrote := got["error"]; !said || !wrote || !u.opt.Refusal(resp.StatusCode, kind) {
		return ""
	}
	return kind
}

// answers reads the mount user's remote inbox under the mount's tag while
// the connection is up, and hands each message on to core, which decides
// whether it answers anything. Messages without the tag are never read, so
// they stay where they are. A failed read is journalled once for each new
// reason, with its category alone, and tried again with backoff.
func (u *Upstream) answers(l *link) {
	ctx := l.life
	if l.consume == nil {
		return
	}
	wait, said, foreign := u.opt.MinWait, failure(""), 0
	for {
		if !l.online.Load() {
			if !sleep(ctx, u.opt.MinWait) {
				return
			}
			continue
		}
		a, got, f := u.take(ctx, l)
		if ctx.Err() != nil {
			return
		}
		if f != "" {
			if f != said {
				u.report(ports.Warning, fmt.Sprintf("mount %s cannot read its answers: %s", l.m.Prefix, f))
				said = f
			}
			if !sleep(ctx, wait) {
				return
			}
			wait = backoff(wait, u.opt.MaxWait)
			continue
		}
		wait, said = u.opt.MinWait, ""
		if !got {
			continue
		}
		// What a read under the tag brings without it is the remote's
		// mistake or worse: dropped, and counted at 1, 10, 100...
		if a.Tag != l.tag {
			foreign++
			if n := foreign; n == 1 || n == 10 || n == 100 || n%1000 == 0 {
				u.report(ports.Warning, fmt.Sprintf("mount %s dropped %d messages its answers' read brought without the mount's tag", l.m.Prefix, n))
			}
			continue
		}
		l.flight.Lock()
		//lint:ignore SA2001 the empty section is the barrier: every forward in flight has been accepted
		l.flight.Unlock()
		if u.opt.Answered != nil {
			u.opt.Answered(l.m, ports.Answer{Topic: a.Topic, Re: a.Re, Body: a.Body, Receipt: a.Receipt, Ask: a.Ask != ""})
		}
	}
}

// answer is what a read takes of a message: its tag and topic, the remote id
// it names, its body, its receipt and its ask. Nothing else the remote wrote
// is read.
type answer struct {
	Tag     string `json:"tag"`
	Topic   string `json:"topic"`
	Re      string `json:"re"`
	Body    string `json:"body"`
	Receipt string `json:"receipt"`
	Ask     string `json:"ask"`
}

// take is one read of the mount user's own remote inbox, filtered by the
// mount's tag: a message, nothing within the poll, or why it failed.
func (u *Upstream) take(ctx context.Context, l *link) (answer, bool, failure) {
	ctx, cancel := context.WithTimeout(ctx, u.opt.Poll+u.opt.Timeout)
	defer cancel()
	q := url.Values{"tag": {l.tag}, "wait": {u.opt.Poll.String()}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.consume.String()+"?"+q.Encode(), nil)
	if err != nil {
		return answer{}, false, failAddress
	}
	req.Header.Set(HeaderToken, l.m.Token)
	resp, err := l.rt.RoundTrip(req)
	if err != nil {
		return answer{}, false, why(err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNoContent:
		return answer{}, false, ""
	case http.StatusOK:
	default:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return answer{}, false, failure(fmt.Sprintf("http %d", resp.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		return answer{}, false, why(err)
	}
	var a answer
	if len(body) > maxAnswer || json.Unmarshal(body, &a) != nil {
		return answer{}, false, failProtocol
	}
	return a, true, ""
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

// sleep is the probe's wait while online: d, or less when a call marks the
// link down (down). It says whether ctx is still live.
func (l *link) sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-l.wake:
		return true
	case <-t.C:
		return true
	}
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
