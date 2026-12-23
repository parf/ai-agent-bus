package api

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

// PinEnv names the fingerprint a client pins the daemon's certificate to:
// sha256:<hex>, as agent-bus token --fingerprint prints it
// (docs/02-access-remote.md#over-https).
const PinEnv = "AGENT_BUS_TLS_FINGERPRINT"

// IsTCP says whether addr is the daemon's TCP port, plain or TLS, rather
// than a unix socket path.
func IsTCP(addr string) bool {
	return strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://")
}

// tlsClient reaches an https:// daemon by tlsdir.ClientConfig: with a pin,
// exactly that certificate; without one, the system's roots. A refusal is an
// error, never a quiet retry over plain HTTP.
func tlsClient(pin string, h2 bool) *http.Transport {
	cfg := tlsdir.ClientConfig(pin, nil, PinEnv)
	t := &http.Transport{TLSClientConfig: cfg, ForceAttemptHTTP2: h2, IdleConnTimeout: 90 * time.Second}
	if !h2 {
		// A non-nil, empty table is what keeps the transport from offering
		// h2 at all, whatever else it is configured with.
		t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	}
	return t
}

// splitTransport sends a long poll (consume) over HTTP/1.1 and every other
// call over whatever the daemon and the client negotiate, HTTP/2 included. An
// HTTP/2 poll that is cancelled is a stream reset the server learns of only
// when it reads the frame, and a message sent in between goes to the gone
// reader (J41); a cancelled HTTP/1.1 poll is a closed connection the daemon
// can see at once (J39).
type splitTransport struct{ poll, rest http.RoundTripper }

// CloseIdleConnections reaches both transports, so http.Client's own call
// closes the idle connections of the poll pool and the rest alike.
func (s splitTransport) CloseIdleConnections() {
	for _, t := range []http.RoundTripper{s.poll, s.rest} {
		if c, ok := t.(interface{ CloseIdleConnections() }); ok {
			c.CloseIdleConnections()
		}
	}
}

func (s splitTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/consume" {
		return s.poll.RoundTrip(r)
	}
	return s.rest.RoundTrip(r)
}

func dialTLS(addr string) (*http.Client, string) { return DialPinned(addr, os.Getenv(PinEnv)) }

// DialPinned is Dial with the pin given by the caller: it reads none from the
// environment, so one process can hold clients with different pins. An https://
// address without a pin is checked by the system's roots; for any other address
// a pin says nothing.
func DialPinned(addr, pin string) (*http.Client, string) {
	if !strings.HasPrefix(addr, "https://") {
		return Dial(addr)
	}
	return &http.Client{Timeout: 2 * time.Minute, Transport: splitTransport{poll: tlsClient(pin, false), rest: tlsClient(pin, true)}}, strings.TrimSuffix(addr, "/")
}

// DialConn opens one connection to the daemon at a TCP address the way
// Dial's client reaches it: plain for http://, and for https:// TLS checked
// by the same configuration, the pin in PinEnv if set, else the system's
// roots, offering HTTP/1.1 only. The runner's relay carries a sandboxed
// agent's bytes over it (Plans/R1.2/runner.md#edge-runners).
func DialConn(ctx context.Context, addr string) (net.Conn, error) {
	u, err := url.Parse(addr)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%q is not a daemon's http:// or https:// address", addr)
	}
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), map[string]string{"http": "80", "https": "443"}[u.Scheme])
	}
	d := &net.Dialer{Timeout: 10 * time.Second}
	if u.Scheme == "http" {
		return d.DialContext(ctx, "tcp", host)
	}
	cfg := tlsClient(os.Getenv(PinEnv), false).TLSClientConfig.Clone()
	cfg.ServerName, cfg.NextProtos = u.Hostname(), []string{"http/1.1"}
	return (&tls.Dialer{NetDialer: d, Config: cfg}).DialContext(ctx, "tcp", host)
}
