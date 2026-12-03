package upstream

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

// Every server here listens on loopback, and every certificate is made here:
// nothing dials outside the machine.

func certificate(t *testing.T) (tls.Certificate, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "remote"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, leaf
}

type counting struct {
	net.Listener
	accepts atomic.Int64
}

func (c *counting) Accept() (net.Conn, error) {
	conn, err := c.Listener.Accept()
	if err == nil {
		c.accepts.Add(1)
	}
	return conn, err
}

// remote is a TLS test server that counts its connections and the requests
// that reached it, and keeps every token it was sent.
type remote struct {
	*httptest.Server
	cert     *x509.Certificate
	ln       *counting
	open     atomic.Int64
	requests atomic.Int64
	h2       atomic.Int64
	mu       sync.Mutex
	tokens   []string
	answer   atomic.Value // func(http.ResponseWriter, *http.Request) bool: true when it answered
	listing  atomic.Value // string: the listing it answers; "[]" when unset
}

func newRemote(t *testing.T, token string) *remote {
	t.Helper()
	return serve(t, token, func(s *httptest.Server) { s.EnableHTTP2 = true })
}

// serve is newRemote with its server set before it starts.
func serve(t *testing.T, token string, set func(*httptest.Server)) *remote {
	t.Helper()
	pair, leaf := certificate(t)
	r := &remote{cert: leaf}
	r.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.requests.Add(1)
		if req.ProtoMajor == 2 {
			r.h2.Add(1)
		}
		r.mu.Lock()
		r.tokens = append(r.tokens, req.Header.Get(HeaderToken))
		r.mu.Unlock()
		if f, ok := r.answer.Load().(func(http.ResponseWriter, *http.Request) bool); ok && f(w, req) {
			return
		}
		if req.Header.Get(HeaderToken) == token && req.URL.Path == statusPath {
			w.Write([]byte(`{"you":"mnt@r"}`))
			return
		}
		if req.URL.Path != probePath || req.Header.Get(HeaderToken) != token {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		body, _ := r.listing.Load().(string)
		if body == "" {
			body = "[]"
		}
		w.Write([]byte(body))
	}))
	r.ln = &counting{Listener: r.Server.Listener}
	r.Server.Listener = r.ln
	r.Server.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		switch s {
		case http.StateNew:
			r.open.Add(1)
		case http.StateClosed, http.StateHijacked:
			r.open.Add(-1)
		}
	}
	r.Server.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	set(r.Server)
	r.Server.StartTLS()
	t.Cleanup(r.Server.Close)
	return r
}

func (r *remote) pin() string { return tlsdir.FingerprintDER(r.cert.Raw) }

func (r *remote) sawToken(token string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, got := range r.tokens {
		if strings.Contains(got, token) {
			return true
		}
	}
	return false
}

type journal struct {
	mu    sync.Mutex
	lines []string
}

func (j *journal) report(_ ports.Severity, line string) {
	j.mu.Lock()
	j.lines = append(j.lines, line)
	j.mu.Unlock()
}

func (j *journal) has(sub string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, l := range j.lines {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return false
}

// count is how many journal lines hold sub.
func (j *journal) count(sub string) int {
	j.mu.Lock()
	defer j.mu.Unlock()
	n := 0
	for _, l := range j.lines {
		if strings.Contains(l, sub) {
			n++
		}
	}
	return n
}

// noToken is A1 on this side: no journal line holds a mount's token.
func (j *journal) noToken(t *testing.T, tokens ...string) {
	t.Helper()
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, l := range j.lines {
		for _, token := range tokens {
			if strings.Contains(l, token) {
				t.Errorf("the journal holds a mount's token: %q", l)
			}
		}
	}
}

const tick = 5 * time.Millisecond

func fast(j *journal, roots *x509.CertPool) Options {
	return Options{Roots: roots, Every: tick, MinWait: tick, MaxWait: 4 * tick, Timeout: time.Second, Report: j.report, Refusal: api.Refusal}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(tick) {
		if ok() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

// A3: with no mount nothing is dialled; each mount opens one connection, to
// its own address, and keeps it; a third address is never reached.
func TestEachMountHoldsOneConnectionToItsOwnAddress(t *testing.T) {
	a, b, elsewhere := newRemote(t, "sentinel-a"), newRemote(t, "sentinel-b"), newRemote(t, "sentinel-x")
	j := &journal{}
	u := New(fast(j, nil))
	defer u.Close()
	u.Hold(nil)
	time.Sleep(20 * tick)
	if n := a.ln.accepts.Load() + b.ln.accepts.Load() + elsewhere.ln.accepts.Load(); n != 0 {
		t.Fatalf("with no mount, %d connections were made", n)
	}
	u.Hold([]ports.Mount{
		{Prefix: "a", Addr: a.URL, Pin: a.pin(), Token: "sentinel-a"},
		{Prefix: "b", Addr: b.URL, Pin: b.pin(), Token: "sentinel-b"},
	})
	eventually(t, "both mounts online", func() bool {
		return u.State("a") == ports.MountOnline && u.State("b") == ports.MountOnline
	})
	before := a.requests.Load()
	eventually(t, "ten more probes", func() bool { return a.requests.Load() >= before+10 })
	if a.ln.accepts.Load() != 1 || b.ln.accepts.Load() != 1 || elsewhere.ln.accepts.Load() != 0 {
		t.Fatalf("connections: a %d, b %d, elsewhere %d; want 1, 1, 0", a.ln.accepts.Load(), b.ln.accepts.Load(), elsewhere.ln.accepts.Load())
	}
	if a.h2.Load() != a.requests.Load() {
		t.Errorf("%d of a's %d requests were HTTP/2", a.h2.Load(), a.requests.Load())
	}
	if a.sawToken("sentinel-b") || b.sawToken("sentinel-a") {
		t.Error("a mount's token reached another mount's remote")
	}
	if u.State("c") != ports.MountOffline {
		t.Error("a mount nobody holds is not offline")
	}
	j.noToken(t, "sentinel-a", "sentinel-b")
}

// A3: a remote's redirect is not followed. It names another address, and
// following it would carry the token there.
func TestARedirectIsNotFollowed(t *testing.T) {
	a, elsewhere := newRemote(t, "sentinel-a"), newRemote(t, "sentinel-x")
	a.answer.Store(func(w http.ResponseWriter, req *http.Request) bool {
		http.Redirect(w, req, elsewhere.URL+probePath, http.StatusTemporaryRedirect)
		return true
	})
	j := &journal{}
	roots := x509.NewCertPool()
	roots.AddCert(a.cert)
	roots.AddCert(elsewhere.cert)
	u := New(fast(j, roots))
	defer u.Close()
	u.Hold([]ports.Mount{{Prefix: "a", Addr: a.URL, Token: "sentinel-a"}})
	eventually(t, "five probes", func() bool { return a.requests.Load() >= 5 })
	if n := elsewhere.ln.accepts.Load(); n != 0 {
		t.Fatalf("the redirect target got %d connections", n)
	}
	if u.State("a") != ports.MountOffline {
		t.Error("a mount answered by a redirect is online")
	}
	if !j.has("mount a is offline: http 307") {
		t.Errorf("the journal does not say why: %q", j.lines)
	}
	j.noToken(t, "sentinel-a")
}

// A3: a mount no longer held closes its connection, and nothing dials it
// again.
func TestADeletedMountClosesAndStaysClosed(t *testing.T) {
	a := newRemote(t, "sentinel-a")
	u := New(fast(&journal{}, nil))
	defer u.Close()
	u.Hold([]ports.Mount{{Prefix: "a", Addr: a.URL, Pin: a.pin(), Token: "sentinel-a"}})
	eventually(t, "online", func() bool { return u.State("a") == ports.MountOnline })
	u.Hold(nil)
	eventually(t, "the remote sees the connection close", func() bool { return a.open.Load() == 0 })
	accepts, requests := a.ln.accepts.Load(), a.requests.Load()
	time.Sleep(40 * tick)
	if a.ln.accepts.Load() != accepts || a.requests.Load() != requests || a.open.Load() != 0 {
		t.Fatalf("after the delete: %d more connections, %d more requests, %d open", a.ln.accepts.Load()-accepts, a.requests.Load()-requests, a.open.Load())
	}
	if u.State("a") != ports.MountOffline {
		t.Error("a deleted mount is not offline")
	}
}

// A4: with a pin, a remote with another certificate is refused in the
// handshake, so no request and no token reaches it, and roots that would
// accept it are not asked.
func TestAPinRefusesAnotherCertificateBeforeTheToken(t *testing.T) {
	pinned, other := newRemote(t, "sentinel-a"), newRemote(t, "sentinel-a")
	j := &journal{}
	roots := x509.NewCertPool()
	roots.AddCert(pinned.cert)
	roots.AddCert(other.cert)
	u := New(fast(j, roots))
	defer u.Close()
	u.Hold([]ports.Mount{{Prefix: "a", Addr: other.URL, Pin: pinned.pin(), Token: "sentinel-a"}})
	// Five refused handshakes, or the first request, which must not come.
	eventually(t, "five attempts", func() bool { return other.ln.accepts.Load() >= 5 || other.requests.Load() > 0 })
	if n := other.requests.Load(); n != 0 || other.sawToken("sentinel-a") {
		t.Fatalf("a remote with another certificate got %d requests", n)
	}
	if u.State("a") != ports.MountOffline || !j.has("mount a is offline: pin") {
		t.Errorf("state %s, journal %q", u.State("a"), j.lines)
	}
	j.noToken(t, "sentinel-a")
}

// A4: with no pin, the roots decide: a self-signed remote they do not hold is
// refused with no token sent, and one they hold is reached.
func TestWithNoPinTheRootsDecide(t *testing.T) {
	a := newRemote(t, "sentinel-a")
	j := &journal{}
	u := New(fast(j, nil))
	defer u.Close()
	u.Hold([]ports.Mount{{Prefix: "a", Addr: a.URL, Token: "sentinel-a"}})
	eventually(t, "five attempts", func() bool { return a.ln.accepts.Load() >= 5 || a.requests.Load() > 0 })
	if n := a.requests.Load(); n != 0 || a.sawToken("sentinel-a") {
		t.Fatalf("a self-signed remote with no pin got %d requests", n)
	}
	if u.State("a") != ports.MountOffline {
		t.Error("a self-signed remote with no pin is online")
	}
	roots := x509.NewCertPool()
	roots.AddCert(a.cert)
	trusted := New(fast(j, roots))
	defer trusted.Close()
	trusted.Hold([]ports.Mount{{Prefix: "a", Addr: a.URL, Token: "sentinel-a"}})
	eventually(t, "online through the roots", func() bool { return trusted.State("a") == ports.MountOnline })
	j.noToken(t, "sentinel-a")
}

// A remote that goes down is offline, dialled again with backoff, and online
// again once it answers, with no new Hold; the journal says each change and
// never the token.
func TestAMountReconnectsWithBackoff(t *testing.T) {
	a := newRemote(t, "sentinel-a")
	var down atomic.Bool
	down.Store(true)
	a.answer.Store(func(w http.ResponseWriter, _ *http.Request) bool {
		if down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return true
		}
		return false
	})
	j := &journal{}
	u := New(fast(j, nil))
	defer u.Close()
	u.Hold([]ports.Mount{{Prefix: "a", Addr: a.URL, Pin: a.pin(), Token: "sentinel-a"}})
	eventually(t, "offline said", func() bool { return j.has("mount a is offline: http 503") })
	if u.State("a") != ports.MountOffline {
		t.Fatal("a remote answering 503 is online")
	}
	down.Store(false)
	eventually(t, "online again", func() bool { return u.State("a") == ports.MountOnline })
	// The connection drops; the next probe dials again.
	a.CloseClientConnections()
	eventually(t, "a second connection", func() bool { return a.ln.accepts.Load() >= 2 && u.State("a") == ports.MountOnline })
	// A wrong token is offline, and says so without the token.
	u.Hold([]ports.Mount{{Prefix: "a", Addr: a.URL, Pin: a.pin(), Token: "sentinel-wrong"}})
	eventually(t, "refused", func() bool { return j.has("mount a is offline: http 401") })
	j.noToken(t, "sentinel-a", "sentinel-wrong")
	if got := []time.Duration{backoff(time.Second, time.Minute), backoff(40*time.Second, time.Minute)}; got[0] != 2*time.Second || got[1] != time.Minute {
		t.Errorf("backoff doubles up to its bound: %v", got)
	}
}

// The header the token goes in is the one the daemon reads.
func TestTheTokenHeaderIsTheDaemons(t *testing.T) {
	if HeaderToken != api.HeaderToken {
		t.Fatalf("%q is not the daemon's %q", HeaderToken, api.HeaderToken)
	}
}

// sentinel stands for whatever a remote sends back. None of it reaches the
// journal, or the failure a probe returns.
const sentinel = "sentinel-remote-says"

// probeOnce is one probe of a held mount, as run makes it.
func probeOnce(u *Upstream, prefix string) failure {
	u.mu.Lock()
	l := u.links[prefix]
	u.mu.Unlock()
	_, f := u.probe(context.Background(), l)
	return f
}

// goaway is a TLS listener that speaks just enough h2 to refuse a request: it
// reads the preface and frames up to the request's HEADERS, answers with
// SETTINGS and a GOAWAY that leaves the request in flight, its debug data
// the sentinel, and closes.
func goaway(t *testing.T) (string, string, *atomic.Int64) {
	t.Helper()
	pair, leaf := certificate(t)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{pair}, NextProtos: []string{"h2"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	sent := &atomic.Int64{}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(5 * time.Second))
				if _, err := io.ReadFull(c, make([]byte, 24)); err != nil {
					return
				}
				if _, err := c.Write([]byte{0, 0, 0, 4, 0, 0, 0, 0, 0}); err != nil {
					return
				}
				for head := make([]byte, 9); ; {
					if _, err := io.ReadFull(c, head); err != nil {
						return
					}
					if _, err := io.CopyN(io.Discard, c, int64(head[0])<<16|int64(head[1])<<8|int64(head[2])); err != nil {
						return
					}
					if head[3] == 1 {
						break
					}
				}
				n := 8 + len(sentinel)
				frame := append([]byte{byte(n >> 16), byte(n >> 8), byte(n), 7, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 1}, sentinel...)
				if _, err := c.Write(frame); err != nil {
					return
				}
				sent.Add(1)
				c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
				io.Copy(io.Discard, c)
			}()
		}
	}()
	return "https://" + ln.Addr().String(), tlsdir.FingerprintDER(leaf.Raw), sent
}

// A1: a failure is journalled as a category this daemon chose, never in the
// remote's words: neither a Location it sends back nor a GOAWAY's debug data.
func TestAFailureIsSaidInTheDaemonsOwnWords(t *testing.T) {
	a := newRemote(t, "sentinel-a")
	a.answer.Store(func(w http.ResponseWriter, _ *http.Request) bool {
		w.Header()["Location"] = []string{"http://[" + sentinel}
		w.WriteHeader(http.StatusFound)
		return true
	})
	addr, pin, sent := goaway(t)
	j := &journal{}
	u := New(fast(j, nil))
	defer u.Close()
	u.Hold([]ports.Mount{
		{Prefix: "a", Addr: a.URL, Pin: a.pin(), Token: "sentinel-a"},
		{Prefix: "g", Addr: addr, Pin: pin, Token: "sentinel-g"},
	})
	eventually(t, "both failures said", func() bool {
		return sent.Load() > 0 && j.has("mount a is offline: ") && j.has("mount g is offline: ")
	})
	j.noToken(t, sentinel, "sentinel-a", "sentinel-g")
	if !j.has("mount a is offline: http 302") || !j.has("mount g is offline: protocol") {
		t.Errorf("the journal does not name each category: %q", j.lines)
	}
	for prefix, want := range map[string]failure{"a": "http 302", "g": failProtocol} {
		if f := probeOnce(u, prefix); f != want {
			t.Errorf("a probe of %s failed with %q, want %q", prefix, f, want)
		}
	}
}

// A remote that does not speak h2 gets no request: with no ALPN at all, the
// handshake ends and the protocol is refused; with HTTP/1.1 alone, h2 is all
// that is offered, and the handshake fails.
func TestOnlyHTTP2IsSpoken(t *testing.T) {
	for _, c := range []struct {
		name   string
		protos []string
		why    string
	}{
		{"no ALPN", []string{}, "protocol"},
		{"HTTP/1.1", []string{"http/1.1"}, "tls"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := serve(t, "sentinel-a", func(s *httptest.Server) { s.TLS.NextProtos = c.protos })
			j := &journal{}
			u := New(fast(j, nil))
			defer u.Close()
			u.Hold([]ports.Mount{{Prefix: "a", Addr: a.URL, Pin: a.pin(), Token: "sentinel-a"}})
			eventually(t, "three attempts", func() bool { return a.ln.accepts.Load() >= 3 || a.requests.Load() > 0 })
			if n := a.requests.Load(); n != 0 || a.sawToken("sentinel-a") {
				t.Fatalf("a remote with %s got %d requests", c.name, n)
			}
			if u.State("a") != ports.MountOffline || !j.has("mount a is offline: "+c.why) {
				t.Errorf("state %s, journal %q", u.State("a"), j.lines)
			}
		})
	}
}

// A3: a mount dials the one host:port its address names. An address with a
// user part is never dialled, and its journal line does not repeat it; the
// dial refuses any other address it is asked for.
func TestAMountDialsItsOwnAddressAlone(t *testing.T) {
	a, elsewhere := newRemote(t, "sentinel-a"), newRemote(t, "sentinel-x")
	j := &journal{}
	u := New(fast(j, nil))
	defer u.Close()
	user := strings.Replace(elsewhere.URL, "https://", "https://boss:sentinel-pass@", 1)
	u.Hold([]ports.Mount{
		{Prefix: "a", Addr: a.URL, Pin: a.pin(), Token: "sentinel-a"},
		{Prefix: "u", Addr: user, Pin: elsewhere.pin(), Token: "sentinel-u"},
	})
	eventually(t, "a online and u offline", func() bool {
		return u.State("a") == ports.MountOnline && j.has("mount u is offline: ")
	})
	if !j.has("mount u is offline: address") {
		t.Errorf("an address with a user part is not refused as an address: %q", j.lines)
	}
	u.mu.Lock()
	l := u.links["a"]
	u.mu.Unlock()
	if _, err := l.dial(context.Background(), "tcp", elsewhere.Listener.Addr().String()); err != failAddress {
		t.Errorf("mount a's dial to another address: %v, want %q", err, failAddress)
	}
	time.Sleep(10 * tick)
	if n := elsewhere.ln.accepts.Load(); n != 0 {
		t.Fatalf("another address got %d connections", n)
	}
	j.noToken(t, "sentinel-pass", "sentinel-a", "sentinel-u")
}

// A3: a delete ends a dial in progress. The remote accepts and never answers
// the handshake; well inside the dial's own timeout, the delete closes it, and
// nothing dials again.
func TestADeleteEndsADialInProgress(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- c
		}
	}()
	o := fast(&journal{}, nil)
	o.Timeout = time.Minute
	u := New(o)
	defer u.Close()
	u.Hold([]ports.Mount{{Prefix: "a", Addr: "https://" + ln.Addr().String(), Pin: "sha256:00", Token: "sentinel-a"}})
	var c net.Conn
	select {
	case c = <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("the mount never dialled")
	}
	defer c.Close()
	// The handshake has begun: its ClientHello is here.
	if _, err := c.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	u.Hold(nil)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.Copy(io.Discard, c); err != nil {
		t.Fatalf("the dial in progress was not ended by the delete: %v", err)
	}
	select {
	case again := <-accepted:
		again.Close()
		t.Fatal("a deleted mount dialled again")
	case <-time.After(20 * tick):
	}
}

// collected is an Options.Listed that keeps each listing with its mount.
type collected struct {
	mu   sync.Mutex
	got  []ports.Listed
	from []ports.Mount
}

func (c *collected) listed(m ports.Mount, l []ports.Listed) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got, c.from = l, append(c.from, m)
}

func (c *collected) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.from)
}

// A probe is the remote's listing as the mount's user, and each one reaches
// core with the mount it is for. A3: an address a listed record names is
// never dialled; the probe does not even read it.
func TestEachListingReachesCoreAndNoListedAddressIsDialled(t *testing.T) {
	a, elsewhere := newRemote(t, "sentinel-a"), newRemote(t, "sentinel-x")
	a.listing.Store(`[{"name":"#mail@a","kind":"agent","descr":"mail","readers":3},` +
		`{"name":"jobs@a","kind":"queue"},` +
		`{"name":"db@a","kind":"service","addr":"` + elsewhere.URL + `","protocol":"https"}]`)
	c := &collected{}
	o := fast(&journal{}, nil)
	o.Listed = c.listed
	u := New(o)
	defer u.Close()
	m := ports.Mount{Prefix: "a", Addr: a.URL, Pin: a.pin(), Token: "sentinel-a"}
	u.Hold([]ports.Mount{m})
	eventually(t, "five listings", func() bool { return c.count() >= 5 })
	c.mu.Lock()
	got, from := c.got, c.from
	c.mu.Unlock()
	for _, f := range from {
		if f != m {
			t.Fatalf("a listing came with %+v, not the held mount", f)
		}
	}
	want := []ports.Listed{
		{Name: "#mail@a", Kind: "agent", Descr: "mail", Readers: 3},
		{Name: "jobs@a", Kind: "queue"},
		{Name: "db@a", Kind: "service"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("listing %+v, want %+v", got, want)
	}
	if n := elsewhere.ln.accepts.Load(); n != 0 {
		t.Fatalf("an address in the listing got %d connections", n)
	}
	// A mount no longer held hands core nothing more.
	u.Hold(nil)
	n := c.count()
	time.Sleep(20 * tick)
	if c.count() != n {
		t.Errorf("a deleted mount brought %d more listings", c.count()-n)
	}
}

// A listing the probe cannot read is offline, and reaches nobody.
func TestAnUnreadableListingIsOffline(t *testing.T) {
	a := newRemote(t, "sentinel-a")
	a.listing.Store(`{"not":"a listing"}`)
	j, c := &journal{}, &collected{}
	o := fast(j, nil)
	o.Listed = c.listed
	u := New(o)
	defer u.Close()
	u.Hold([]ports.Mount{{Prefix: "a", Addr: a.URL, Pin: a.pin(), Token: "sentinel-a"}})
	eventually(t, "offline said", func() bool { return j.has("mount a is offline: ") })
	if !j.has("mount a is offline: listing") || u.State("a") != ports.MountOffline || c.count() != 0 {
		t.Errorf("state %s, %d listings, journal %q", u.State("a"), c.count(), j.lines)
	}
}

// net/http dials an internationalized host as xn--…, which the mount's one
// host:port would never be: such a host is refused before any dial, and one
// written in ASCII is the host:port the dial allows.
func TestANonASCIIHostIsRefused(t *testing.T) {
	if _, _, err := target("https://bücher.example:7777"); err != failAddress {
		t.Errorf("a non-ASCII host: %v, want %q", err, failAddress)
	}
	if _, _, err := target("https://[fe80::1%25eth0]:7777"); err != failAddress {
		t.Errorf("a scoped IPv6 host: %v, want %q", err, failAddress)
	}
	if _, hostport, err := target("https://xn--bcher-kva.example:7777/bus"); err != nil || hostport != "xn--bcher-kva.example:7777" {
		t.Errorf("its ASCII form: %q, %v", hostport, err)
	}
}

// H1: a listing is one JSON array and nothing after it, read whole within
// the mount's byte limit; anything else is refused whole, and over the limit
// it says by how much the mount allows.
func TestAListingIsOneArrayWithinItsByteLimit(t *testing.T) {
	a := newRemote(t, "sentinel-a")
	u := New(fast(&journal{}, nil))
	defer u.Close()
	u.Hold([]ports.Mount{{Prefix: "a", Addr: a.URL, Pin: a.pin(), Token: "sentinel-a", MaxBytes: 64}})
	at := `[{"name":"#mail@a","kind":"agent"},` + strings.Repeat(" ", 26) + `{}]`
	if len(at) != 64 {
		t.Fatalf("the fixture is %d bytes", len(at))
	}
	for body, want := range map[string]failure{
		at:                          "",
		" \n[]":                     "",
		at + " ":                    "listing over 64 bytes",
		"null":                      failListing,
		`{"name":"#mail@a"}`:        failListing,
		`[] []`:                     failListing,
		`[]sentinel`:                failListing,
		`[{"name":"#mail@a","kind"`: failListing,
	} {
		a.listing.Store(body)
		if got := probeOnce(u, "a"); got != want {
			t.Errorf("%q: %q, want %q", body, got, want)
		}
	}
	// Unset, the limit is the default.
	u.Hold([]ports.Mount{{Prefix: "b", Addr: a.URL, Pin: a.pin(), Token: "sentinel-a"}})
	for body, want := range map[string]failure{
		"[" + strings.Repeat(" ", maxListing-2) + "]": "",
		"[" + strings.Repeat(" ", maxListing-1) + "]": "listing over 8388608 bytes",
	} {
		a.listing.Store(body)
		if got := probeOnce(u, "b"); got != want {
			t.Errorf("%d bytes: %q, want %q", len(body), got, want)
		}
	}
	a.listing.Store("[]")
}
