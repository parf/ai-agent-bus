package askaiexec

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/textproto"
	"slices"
	"strings"
	"time"
)

const (
	headerLimit = 32 << 10
	helloLimit  = 64 << 10
	proxyWait   = 10 * time.Second
)

type egressPolicy struct {
	resolve func(context.Context, string, string) ([]netip.Addr, error)
	local   func() ([]net.Addr, error)
	dial    func(context.Context, string, string) (net.Conn, error)
}

func publicEgress() egressPolicy {
	return egressPolicy{
		resolve: net.DefaultResolver.LookupNetIP,
		local:   net.InterfaceAddrs,
		dial:    (&net.Dialer{Timeout: proxyWait}).DialContext,
	}
}

// Refuse special-use and transition addresses even when Go calls them global
// unicast. IPv6 outside 2000::/3 includes the standard and local-use NAT64
// prefixes, IPv4-compatible addresses, ULA, link-local and multicast.
var specialUse = makePrefixes(
	"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24",
	"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
	"2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20",
)
var publicIPv6 = netip.MustParsePrefix("2000::/3")

func makePrefixes(entries ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(entries))
	for i, entry := range entries {
		out[i] = netip.MustParsePrefix(entry)
	}
	return out
}

func publicAddress(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() {
		if !publicIPv6.Contains(ip) {
			return false
		}
		b := ip.As16()
		// ISATAP encodes an IPv4 destination in an otherwise global prefix.
		if (b[8] == 0 || b[8] == 2) && b[9] == 0 && b[10] == 0x5e && b[11] == 0xfe {
			return false
		}
	}
	return !slices.ContainsFunc(specialUse, func(prefix netip.Prefix) bool { return prefix.Contains(ip) })
}

type destination struct {
	host string
	port string
}

func checkedAuthority(authority, fallbackPort string) (destination, error) {
	host, port, err := net.SplitHostPort(authority)
	if err != nil && fallbackPort != "" {
		host, port = authority, fallbackPort
		if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			host = host[1 : len(host)-1]
		} else if strings.Contains(host, ":") {
			return destination{}, errors.New("invalid destination authority")
		}
	}
	if port != "80" && port != "443" {
		return destination{}, errors.New("destination port must be 80 or 443")
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
		return destination{ip.String(), port}, nil
	}
	if len(host) > 254 || !ascii(host) {
		return destination{}, errors.New("invalid destination name")
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return destination{}, errors.New("invalid destination name")
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return destination{}, errors.New("invalid destination name")
			}
		}
	}
	return destination{host, port}, nil
}

func ascii(value string) bool {
	for i := range len(value) {
		if value[i] >= 128 {
			return false
		}
	}
	return true
}

func (p egressPolicy) resolveTarget(ctx context.Context, d destination) ([]netip.Addr, error) {
	if literal, err := netip.ParseAddr(d.host); err == nil {
		return []netip.Addr{literal}, nil
	}
	// Fully qualify the name so the host's DNS search list cannot expand it.
	addresses, err := p.resolve(ctx, "ip", d.host+".")
	if err != nil || len(addresses) == 0 {
		return nil, errors.New("egress DNS resolution failed")
	}
	return addresses, nil
}

func (p egressPolicy) vetAddress(ip netip.Addr) error {
	if !publicAddress(ip) {
		return errors.New("egress destination is not a public address")
	}
	local, err := p.local()
	if err != nil {
		return errors.New("egress could not verify the host interfaces")
	}
	for _, addr := range local {
		prefix, err := netip.ParsePrefix(addr.String())
		if err != nil {
			return errors.New("egress could not read a host interface address")
		}
		if prefix.Addr().Unmap() == ip {
			return errors.New("egress destination is an address of this host")
		}
	}
	return nil
}

func (p egressPolicy) connect(ctx context.Context, d destination) (net.Conn, error) {
	addresses, err := p.resolveTarget(ctx, d)
	if err != nil {
		return nil, err
	}
	return p.dialTarget(ctx, d, addresses)
}

func (p egressPolicy) dialTarget(ctx context.Context, d destination, addresses []netip.Addr) (net.Conn, error) {
	var lastErr error
	for _, ip := range addresses {
		ip = ip.Unmap()
		if err := p.vetAddress(ip); err != nil {
			lastErr = err
			continue
		}
		// Use the vetted numeric address, never the original name, for the dial.
		conn, err := p.dial(ctx, "tcp", net.JoinHostPort(ip.String(), d.port))
		if err == nil {
			return conn, nil
		}
		lastErr = errors.New("egress upstream connection failed")
	}
	return nil, lastErr
}

func serveEgress(ctx context.Context, listener net.Listener, policy egressPolicy) {
	stop := context.AfterFunc(ctx, func() { listener.Close() })
	defer stop()
	slots := make(chan struct{}, 64)
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				proxyConnection(ctx, conn, policy)
			}()
		default:
			conn.Close()
		}
	}
}

func proxyConnection(ctx context.Context, conn net.Conn, policy egressPolicy) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(proxyWait))
	// Read the wire Host before net/http replaces it with the absolute URI's
	// authority. Replay the bounded header to the standard request parser.
	wire := bufio.NewReaderSize(conn, headerLimit)
	header, host, err := readProxyHeader(wire)
	if err != nil {
		proxyRefusal(conn, http.StatusBadRequest, err)
		return
	}
	reader := bufio.NewReader(io.MultiReader(bytes.NewReader(header), wire))
	req, err := http.ReadRequest(reader)
	if err != nil {
		proxyRefusal(conn, http.StatusBadRequest, errors.New("invalid proxy request"))
		return
	}
	if req.Method == http.MethodConnect {
		proxyConnect(ctx, conn, reader, req, host, policy)
		return
	}
	proxyHTTP(ctx, conn, req, host, policy)
}

func readProxyHeader(reader *bufio.Reader) ([]byte, string, error) {
	var header bytes.Buffer
	for {
		line, err := reader.ReadSlice('\n')
		if err != nil || len(line)+header.Len() > headerLimit || !bytes.HasSuffix(line, []byte("\r\n")) {
			return nil, "", errors.New("invalid or oversized proxy request header")
		}
		header.Write(line)
		if len(line) == 2 {
			break
		}
	}
	_, fields, ok := bytes.Cut(header.Bytes(), []byte("\r\n"))
	if !ok {
		return nil, "", errors.New("invalid proxy request header")
	}
	mime, err := textproto.NewReader(bufio.NewReader(bytes.NewReader(fields))).ReadMIMEHeader()
	if err != nil || len(mime.Values("Host")) != 1 {
		return nil, "", errors.New("proxy request requires one Host header")
	}
	return header.Bytes(), mime.Get("Host"), nil
}

func proxyRefusal(conn net.Conn, status int, err error) {
	body := err.Error() + "\n"
	fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nConnection: close\r\nContent-Type: text/plain\r\nContent-Length: %d\r\n\r\n%s",
		status, http.StatusText(status), len(body), body)
}

func proxyConnect(ctx context.Context, client net.Conn, reader *bufio.Reader, req *http.Request, host string, policy egressPolicy) {
	target, err := checkedAuthority(req.RequestURI, "")
	presented, hostErr := checkedAuthority(host, "443")
	logHost := target.host
	if logHost == "" {
		logHost = "<invalid>"
	}
	allowed := false
	defer func() {
		if !allowed {
			log.Printf("ask-ai CONNECT %s denied", logHost)
		}
	}()
	if err != nil || hostErr != nil || target != presented || target.port != "443" || req.ContentLength != 0 || len(req.TransferEncoding) != 0 {
		proxyRefusal(client, http.StatusBadRequest, errors.New("CONNECT requires matching authorities on port 443 and no body"))
		return
	}

	lookupCtx, cancelLookup := context.WithTimeout(ctx, proxyWait)
	addresses, err := policy.resolveTarget(lookupCtx, target)
	cancelLookup()
	if err != nil {
		proxyRefusal(client, http.StatusForbidden, err)
		return
	}
	// Return a useful proxy refusal before starting a tunnel. The address
	// and the host's current interfaces are checked again at every dial.
	var approved []netip.Addr
	for _, ip := range addresses {
		err = policy.vetAddress(ip.Unmap())
		if err == nil {
			approved = append(approved, ip)
		}
	}
	if len(approved) == 0 {
		proxyRefusal(client, http.StatusForbidden, err)
		return
	}
	client.SetDeadline(time.Now().Add(proxyWait))
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	hello, err := clientHello(ctx, client, reader, target.host)
	if err != nil {
		return
	}
	dialCtx, cancel := context.WithTimeout(ctx, proxyWait)
	defer cancel()
	upstream, err := policy.dialTarget(dialCtx, target, approved)
	if err != nil {
		return
	}
	defer upstream.Close()
	stop := context.AfterFunc(ctx, func() { upstream.Close() })
	defer stop()
	allowed = true
	log.Printf("ask-ai CONNECT %s allowed", logHost)
	upstream.SetWriteDeadline(time.Now().Add(proxyWait))
	if _, err := upstream.Write(hello); err != nil {
		return
	}
	upstream.SetWriteDeadline(time.Time{})
	client.SetDeadline(time.Time{})
	relay(client, reader, upstream)
}

var stopHandshake = errors.New("ask-ai proxy recorded the ClientHello")

type helloConn struct {
	net.Conn
	source io.Reader
}

func (c helloConn) Read(p []byte) (int, error)  { return c.source.Read(p) }
func (c helloConn) Write(p []byte) (int, error) { return len(p), nil }

func clientHello(ctx context.Context, conn net.Conn, reader io.Reader, want string) ([]byte, error) {
	var captured bytes.Buffer
	bounded := io.LimitReader(io.TeeReader(reader, &captured), helloLimit)
	var seen string
	var parsed bool
	server := tls.Server(helloConn{conn, bounded}, &tls.Config{
		GetConfigForClient: func(info *tls.ClientHelloInfo) (*tls.Config, error) {
			seen, parsed = info.ServerName, true
			return nil, stopHandshake
		},
	})
	if err := server.HandshakeContext(ctx); !errors.Is(err, stopHandshake) || !parsed {
		return nil, errors.New("invalid TLS ClientHello")
	}
	if seen == "" || !ascii(seen) || !strings.EqualFold(seen, want) {
		return nil, errors.New("TLS SNI must equal the CONNECT host")
	}
	return captured.Bytes(), nil
}

func proxyHTTP(ctx context.Context, client net.Conn, req *http.Request, host string, policy egressPolicy) {
	target, err := checkedAuthority(req.URL.Host, "80")
	presented, hostErr := checkedAuthority(host, "80")
	if err != nil || hostErr != nil || target != presented || target.port != "80" ||
		req.URL.Scheme != "http" || req.URL.User != nil || req.URL.Fragment != "" || req.URL.Opaque != "" {
		proxyRefusal(client, http.StatusBadRequest, errors.New("HTTP requires an absolute http URI and matching Host on port 80"))
		return
	}

	// The transport opens one connection to one vetted IP. There is no ambient
	// upstream proxy, connection reuse, redirect following or upgrade tunnel.
	dialCtx, cancel := context.WithTimeout(ctx, proxyWait)
	upstream, err := policy.connect(dialCtx, target)
	cancel()
	if err != nil {
		proxyRefusal(client, http.StatusForbidden, err)
		return
	}
	defer upstream.Close()
	stop := context.AfterFunc(ctx, func() { upstream.Close() })
	defer stop()

	out := req.Clone(ctx)
	out.RequestURI = ""
	out.Host = req.URL.Host
	out.Close = true
	out.Trailer = nil
	out.TransferEncoding = nil
	stripHopHeaders(out.Header)

	transport := &http.Transport{
		DisableKeepAlives:     true,
		DisableCompression:    true,
		ResponseHeaderTimeout: proxyWait,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return upstream, nil
		},
	}
	defer transport.CloseIdleConnections()
	resp, err := transport.RoundTrip(out)
	if err != nil {
		proxyRefusal(client, http.StatusBadGateway, errors.New("egress HTTP forwarding failed"))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusSwitchingProtocols {
		proxyRefusal(client, http.StatusBadGateway, errors.New("egress HTTP upgrades are not supported"))
		return
	}
	client.SetWriteDeadline(time.Time{})
	stripHopHeaders(resp.Header)
	resp.Close = true
	resp.Trailer = nil
	resp.TransferEncoding = nil
	resp.Write(client)
}

func stripHopHeaders(header http.Header) {
	for _, value := range header.Values("Connection") {
		for field := range strings.SplitSeq(value, ",") {
			header.Del(strings.TrimSpace(field))
		}
	}
	for field := range header {
		if strings.HasPrefix(strings.ToLower(field), "proxy-") {
			delete(header, field)
		}
	}
	for _, field := range []string{"Connection", "Keep-Alive", "TE", "Trailer", "Transfer-Encoding", "Upgrade", "Expect"} {
		header.Del(field)
	}
}

func relay(client net.Conn, reader io.Reader, upstream net.Conn) {
	done := make(chan struct{})
	go func() {
		io.Copy(upstream, reader)
		closeWrite(upstream)
		close(done)
	}()
	io.Copy(client, upstream)
	client.Close()
	<-done
}

func closeWrite(conn net.Conn) {
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		half.CloseWrite()
	} else {
		conn.Close()
	}
}
