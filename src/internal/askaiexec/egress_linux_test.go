package askaiexec

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPublicAddresses(t *testing.T) {
	for _, address := range []string{
		"0.0.0.0", "127.0.0.1", "10.4.5.6", "172.16.1.2", "192.168.2.3",
		"169.254.169.254", "100.64.0.1", "224.0.0.1", "240.0.0.1",
		"::", "::1", "fc00::1", "fe80::1", "ff02::1",
		"::ffff:127.0.0.1", "::ffff:10.1.2.3", "::127.0.0.1",
		"64:ff9b::7f00:1", "64:ff9b:1::a00:1", "2002:7f00:1::1", "2001::abcd",
		"2606:4700::5efe:7f00:1", "2606:4700::200:5efe:7f00:1",
	} {
		t.Run(address, func(t *testing.T) {
			var dialed bool
			p := egressPolicy{
				local: func() ([]net.Addr, error) { return nil, nil },
				dial: func(context.Context, string, string) (net.Conn, error) {
					dialed = true
					return nil, errors.New("unexpected dial")
				},
			}
			_, err := p.connect(t.Context(), destination{address, "80"})
			if err == nil || dialed {
				t.Fatalf("the private or special-use address %s reached the dialer", address)
			}
		})
	}
	for _, address := range []string{"8.8.8.8", "::ffff:8.8.8.8", "2606:4700:4700::1111"} {
		if !publicAddress(netip.MustParseAddr(address).Unmap()) {
			t.Errorf("public address %s was refused", address)
		}
	}
}

func TestDialPinsAddressAndRechecksInterfaces(t *testing.T) {
	var lookups, localChecks, dials int
	p := egressPolicy{
		resolve: func(_ context.Context, network, name string) ([]netip.Addr, error) {
			lookups++
			if network != "ip" || name != "public.example." {
				t.Errorf("lookup %s %s", network, name)
			}
			return []netip.Addr{netip.MustParseAddr("::ffff:8.8.8.8"), netip.MustParseAddr("1.1.1.1")}, nil
		},
		local: func() ([]net.Addr, error) {
			localChecks++
			if localChecks == 2 {
				_, newLocal, _ := net.ParseCIDR("1.1.1.1/32")
				return []net.Addr{newLocal}, nil
			}
			return nil, nil
		},
		dial: func(_ context.Context, network, address string) (net.Conn, error) {
			dials++
			if network != "tcp" || address != "8.8.8.8:443" {
				t.Errorf("dial did not pin the vetted address: %s %s", network, address)
			}
			return nil, errors.New("unreachable fixture")
		},
	}
	_, err := p.connect(t.Context(), destination{"public.example", "443"})
	if err == nil || !strings.Contains(err.Error(), "address of this host") || lookups != 1 || localChecks != 2 || dials != 1 {
		t.Fatalf("changed interface addresses must be checked before each literal dial: err=%v lookups=%d local=%d dials=%d", err, lookups, localChecks, dials)
	}
}

func TestHTTPProxyRefusesWrongPortAndHost(t *testing.T) {
	for _, tc := range []struct{ name, wire string }{
		{"CONNECT to 80", "CONNECT public.example:80 HTTP/1.1\r\nHost: public.example:80\r\n\r\n"},
		{"HTTP to 443", "GET http://public.example:443/ HTTP/1.1\r\nHost: public.example:443\r\n\r\n"},
		{"HTTPS absolute URI", "GET https://public.example:80/ HTTP/1.1\r\nHost: public.example:80\r\n\r\n"},
		{"wrong Host", "GET http://public.example/ HTTP/1.1\r\nHost: different.example\r\n\r\n"},
		{"duplicate Host", "GET http://public.example/ HTTP/1.1\r\nHost: public.example\r\nHost: different.example\r\n\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := proxyPipe(t, egressPolicy{})
			if _, err := io.WriteString(client, tc.wire); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(client), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("proxy accepted %s: %s", tc.name, resp.Status)
			}
		})
	}
}

func TestHTTPProxySanitizesAndCloses(t *testing.T) {
	var dials atomic.Int32
	reached := make(chan *http.Request, 1)
	p := fixturePolicy(func(_ context.Context, _, address string) (net.Conn, error) {
		dials.Add(1)
		if address != "8.8.8.8:80" {
			t.Errorf("unexpected destination: %s", address)
		}
		proxy, remote := net.Pipe()
		go func() {
			defer remote.Close()
			req, err := http.ReadRequest(bufio.NewReader(remote))
			if err != nil {
				t.Errorf("reading upstream request: %v", err)
				return
			}
			reached <- req
			io.WriteString(remote, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: X-Reply-Hop\r\nX-Reply-Hop: secret\r\nProxy-Test: secret\r\n\r\nok")
		}()
		return proxy, nil
	})
	client := proxyPipe(t, p)
	wire := "GET http://public.example/one HTTP/1.1\r\nHost: PUBLIC.EXAMPLE:80\r\n" +
		"Connection: x-request-hop\r\nX-Request-Hop: secret\r\nProxy-Test: secret\r\nProxy-Authorization: secret\r\n" +
		"Keep-Alive: timeout=50\r\nX-End-To-End: ok\r\n\r\n" +
		"GET http://different.example/two HTTP/1.1\r\nHost: different.example\r\n\r\n"
	if _, err := io.WriteString(client, wire); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(client)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "ok" || !resp.Close {
		t.Fatalf("HTTP response = %q, close=%v, err=%v", body, resp.Close, err)
	}
	if resp.Header.Get("X-Reply-Hop") != "" || resp.Header.Get("Proxy-Test") != "" {
		t.Errorf("proxy leaked upstream hop headers: %v", resp.Header)
	}
	select {
	case req := <-reached:
		if req.RequestURI != "/one" || req.Host != "public.example" || req.Header.Get("X-End-To-End") != "ok" {
			t.Errorf("upstream request lost origin authority, target or end-to-end header: %+v", req)
		}
		for _, name := range []string{"X-Request-Hop", "Proxy-Test", "Proxy-Authorization", "Keep-Alive"} {
			if req.Header.Get(name) != "" {
				t.Errorf("forwarded hop header %s", name)
			}
		}
	case <-time.After(time.Second):
		t.Fatal("HTTP fixture got no request")
	}
	if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) || dials.Load() != 1 {
		t.Fatalf("proxy kept the connection open or forwarded a second request: %v, dials=%d", err, dials.Load())
	}
}

func TestCONNECTSNI(t *testing.T) {
	for _, tc := range []struct {
		name string
		sni  string
		raw  string
		want bool
	}{
		{name: "matching", sni: "public.example", want: true},
		{name: "missing"},
		{name: "mismatch", sni: "unrelated.example"},
		{name: "malformed", raw: "GET /not-tls HTTP/1.1\r\n\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dialed atomic.Bool
			client := proxyPipe(t, fixturePolicy(func(_ context.Context, _, address string) (net.Conn, error) {
				dialed.Store(true)
				if address != "8.8.8.8:443" {
					t.Errorf("unexpected CONNECT address: %s", address)
				}
				return nil, errors.New("stop at the fake dialer")
			}))
			if _, err := io.WriteString(client, "CONNECT public.example:443 HTTP/1.1\r\nHost: public.example:443\r\n\r\n"); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(client)
			resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
			if err != nil || resp.StatusCode != 200 {
				t.Fatalf("CONNECT response: %v %v", resp, err)
			}
			if tc.raw != "" {
				io.WriteString(client, tc.raw)
				io.Copy(io.Discard, reader)
			} else {
				tls.Client(client, &tls.Config{ServerName: tc.sni, InsecureSkipVerify: true}).Handshake()
			}
			if got := dialed.Load(); got != tc.want {
				t.Fatalf("CONNECT dialed with %s SNI/ClientHello: got %v want %v", tc.name, got, tc.want)
			}
		})
	}
}

func proxyPipe(t *testing.T, p egressPolicy) net.Conn {
	t.Helper()
	client, proxy := net.Pipe()
	client.SetDeadline(time.Now().Add(3 * time.Second))
	t.Cleanup(func() { client.Close() })
	go proxyConnection(t.Context(), proxy, p)
	return client
}

func fixturePolicy(dial func(context.Context, string, string) (net.Conn, error)) egressPolicy {
	return egressPolicy{
		resolve: func(_ context.Context, network, name string) ([]netip.Addr, error) {
			if network != "ip" || name != "public.example." {
				return nil, fmt.Errorf("no fixture address for %s", name)
			}
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		},
		local: func() ([]net.Addr, error) { return nil, nil },
		dial:  dial,
	}
}
