package relay

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

// relayDir is a 0700 directory of the test's own for the socket.
func relayDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "r")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func start(t *testing.T, dial Dialer, opt Options) *Relay {
	t.Helper()
	r, err := Listen(filepath.Join(relayDir(t), "bus.sock"), dial, opt)
	if err != nil {
		t.Fatal(err)
	}
	go r.Serve()
	t.Cleanup(func() { r.Close() })
	return r
}

// rawBus is a TCP listener that records what each connection sends until
// it has want bytes, then answers reply.
type rawBus struct {
	ln   net.Listener
	mu   sync.Mutex
	got  []byte
	hold chan struct{}
}

func newRawBus(t *testing.T, want int, reply string) *rawBus {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	b := &rawBus{ln: ln, hold: make(chan struct{})}
	t.Cleanup(func() { ln.Close(); close(b.hold) })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, want)
				if _, err := io.ReadFull(c, buf); err != nil {
					return
				}
				b.mu.Lock()
				b.got = append(b.got, buf...)
				b.mu.Unlock()
				c.Write([]byte(reply))
				<-b.hold
			}()
		}
	}()
	return b
}

func (b *rawBus) dial(ctx context.Context) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", b.ln.Addr().String())
}

func TestTheRelayCarriesBytesUnchanged(t *testing.T) {
	req := "GET /status HTTP/1.1\r\nHost: unix\r\nX-Agent-Bus-Token: c0ffee\r\n\r\n"
	bus := newRawBus(t, len(req), "HTTP/1.1 200 OK\r\n")
	r := start(t, bus.dial, Options{})
	c, err := net.Dial("unix", r.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte(req))
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	reply := make([]byte, len("HTTP/1.1 200 OK\r\n"))
	if _, err := io.ReadFull(c, reply); err != nil || string(reply) != "HTTP/1.1 200 OK\r\n" {
		t.Fatalf("reply %q, %v", reply, err)
	}
	bus.mu.Lock()
	defer bus.mu.Unlock()
	if !bytes.Equal(bus.got, []byte(req)) {
		t.Fatalf("the bus got %q, not the agent's bytes %q", bus.got, req)
	}
}

func TestTheSocketIsTheRunnersAlone(t *testing.T) {
	bus := newRawBus(t, 1, "")
	r := start(t, bus.dial, Options{})
	st, err := os.Stat(r.Path())
	if err != nil || st.Mode().Perm() != 0o600 || st.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket %v, %v", st.Mode(), err)
	}

	open := filepath.Join(t.TempDir(), "open")
	os.Mkdir(open, 0o755)
	os.Chmod(open, 0o755)
	if _, err := Listen(filepath.Join(open, "bus.sock"), bus.dial, Options{}); err == nil || !strings.Contains(err.Error(), "mode 0700") {
		t.Fatalf("a 0755 directory: %v", err)
	}
	notDir := filepath.Join(t.TempDir(), "file")
	os.WriteFile(notDir, nil, 0o600)
	if _, err := Listen(filepath.Join(notDir, "bus.sock"), bus.dial, Options{}); err == nil || !strings.Contains(err.Error(), "mode 0700") {
		t.Fatalf("a file for a directory: %v", err)
	}
	link := filepath.Join(t.TempDir(), "link")
	os.Symlink(relayDir(t), link)
	if _, err := Listen(filepath.Join(link, "bus.sock"), bus.dial, Options{}); err == nil || !strings.Contains(err.Error(), "mode 0700") {
		t.Fatalf("a symlinked directory: %v", err)
	}
	owner = func() int { return os.Getuid() + 1 }
	_, err = Listen(filepath.Join(relayDir(t), "bus.sock"), bus.dial, Options{})
	owner = os.Getuid
	if err == nil || !strings.Contains(err.Error(), "mode 0700") {
		t.Fatalf("another account's directory: %v", err)
	}
	dir := relayDir(t)
	file := filepath.Join(dir, "bus.sock")
	os.WriteFile(file, []byte("keep"), 0o600)
	if _, err := Listen(file, bus.dial, Options{}); err == nil || !strings.Contains(err.Error(), "not a socket") {
		t.Fatalf("a regular file: %v", err)
	}
	if b, _ := os.ReadFile(file); string(b) != "keep" {
		t.Fatal("the file was replaced")
	}
}

func TestAStaleSocketIsReplacedAndCloseRemovesIt(t *testing.T) {
	bus := newRawBus(t, 1, "")
	path := filepath.Join(relayDir(t), "bus.sock")
	stale, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	stale.Close()
	r, err := Listen(path, bus.dial, Options{})
	if err != nil {
		t.Fatal(err)
	}
	go r.Serve()
	r.Close()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("the socket outlived Close: %v", err)
	}
}

// closedSoon says whether c is closed by the far end within d.
func closedSoon(c net.Conn, d time.Duration) bool {
	c.SetReadDeadline(time.Now().Add(d))
	_, err := c.Read(make([]byte, 1))
	return err == io.EOF
}

func TestTheCapRefusesOneMore(t *testing.T) {
	bus := newRawBus(t, 1, "")
	r := start(t, bus.dial, Options{Max: 1})
	first, _ := net.Dial("unix", r.Path())
	defer first.Close()
	first.Write([]byte("x"))
	time.Sleep(100 * time.Millisecond)
	second, _ := net.Dial("unix", r.Path())
	defer second.Close()
	if !closedSoon(second, 2*time.Second) {
		t.Fatal("a connection over the cap was carried")
	}
	if closedSoon(first, 200*time.Millisecond) {
		t.Fatal("the first connection was closed")
	}
}

func TestAnIdleConnectionIsClosedAndABusyOneIsNot(t *testing.T) {
	bus := newRawBus(t, 1<<20, "")
	r := start(t, bus.dial, Options{Idle: 300 * time.Millisecond})
	idle, _ := net.Dial("unix", r.Path())
	defer idle.Close()
	busy, _ := net.Dial("unix", r.Path())
	defer busy.Close()
	stop := time.After(900 * time.Millisecond)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for running := true; running; {
		select {
		case <-tick.C:
			if _, err := busy.Write([]byte("x")); err != nil {
				t.Fatalf("a busy connection was closed: %v", err)
			}
		case <-stop:
			running = false
		}
	}
	if _, err := busy.Write([]byte("x")); err != nil {
		t.Fatalf("a busy connection was closed: %v", err)
	}
	if !closedSoon(idle, time.Second) {
		t.Fatal("an idle connection outlived the limit")
	}
}

func TestCloseEndsEveryCarriedConnection(t *testing.T) {
	bus := newRawBus(t, 1, "")
	r := start(t, bus.dial, Options{})
	c, _ := net.Dial("unix", r.Path())
	defer c.Close()
	c.Write([]byte("x"))
	time.Sleep(100 * time.Millisecond)
	done := make(chan struct{})
	go func() { r.Close(); close(done) }()
	if !closedSoon(c, 2*time.Second) {
		t.Fatal("Close left a connection open")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not return")
	}
}

func TestTargetIsAHostAndPortOnly(t *testing.T) {
	for _, ok := range []string{"https://bus.example.com:6767", "http://127.0.0.1:6767", "http://[::1]:6767", "http://localhost:6767", "https://bus.example.com/"} {
		if _, err := Target(ok); err != nil {
			t.Fatalf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "/run/agent-bus/bus.sock", "ftp://bus", "https://", "https://bus/ab", "https://bus?x=1", "https://bus#x", "https://u:p@bus", "http://10.0.0.1:6767", "http://bus.example.com", "http://localhost.example.com"} {
		if _, err := Target(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

// The relay reaches an https bus through api.DialConn, which checks the
// certificate as api.Dial does: the pin when one is set.
func TestTheRelayPinsTheBusAsTheRunnerDoes(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(r.Header.Get("X-Agent-Bus-Token")))
	}))
	defer srv.Close()
	dial, err := Target(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	r := start(t, dial, Options{})
	get := func() (string, error) {
		client, base := api.Dial(r.Path())
		client.Timeout = 5 * time.Second
		req, _ := http.NewRequest("GET", base+"/status", nil)
		req.Header.Set("X-Agent-Bus-Token", "c0ffee")
		res, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b), nil
	}
	t.Setenv(api.PinEnv, tlsdir.FingerprintDER(srv.Certificate().Raw))
	if got, err := get(); err != nil || got != "c0ffee" {
		t.Fatalf("pinned: %q, %v", got, err)
	}
	t.Setenv(api.PinEnv, "sha256:"+strings.Repeat("00", 32))
	if got, err := get(); err == nil {
		t.Fatalf("a wrong pin was carried: %q", got)
	}
	t.Setenv(api.PinEnv, "")
	if got, err := get(); err == nil {
		t.Fatalf("an unpinned self-signed bus was carried: %q", got)
	}
}

func TestCloseCancelsADialInFlight(t *testing.T) {
	dialing := make(chan struct{})
	r := start(t, func(ctx context.Context) (net.Conn, error) {
		close(dialing)
		<-ctx.Done()
		return nil, ctx.Err()
	}, Options{})
	c, err := net.Dial("unix", r.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	<-dialing
	done := make(chan struct{})
	go func() { r.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close waited on a dial in flight")
	}
}

// A Close that begins once a connection is tracked waits for its pipe.
func TestCloseWaitsForAConnectionItSawTracked(t *testing.T) {
	var ended atomic.Bool
	r, err := Listen(filepath.Join(relayDir(t), "bus.sock"), func(ctx context.Context) (net.Conn, error) {
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond)
		ended.Store(true)
		return nil, ctx.Err()
	}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	afterTrack = func() {
		go func() { r.Close(); close(closed) }()
		time.Sleep(100 * time.Millisecond)
	}
	defer func() { afterTrack = nil }()
	go r.Serve()
	c, err := net.Dial("unix", r.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
	if !ended.Load() {
		t.Fatal("Close returned before the connection's pipe ended")
	}
}
