package loopback

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOnlyThisAccountsProgramIsAsked(t *testing.T) {
	got := make(chan string, 9)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() { // it notes every byte
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.SetDeadline(time.Now().Add(5 * time.Second))
			b := make([]byte, 4096)
			n, _ := c.Read(b)
			got <- string(b[:n])
			io.WriteString(c, "HTTP/1.1 204 No Content\r\n\r\n")
			c.Close()
		}
	}()
	ask := func() error {
		r, _ := http.NewRequest(http.MethodPost, "http://"+l.Addr().String()+"/x", strings.NewReader("a message"))
		r.Header.Set("Authorization", "Bearer key")
		a, err := Client().Do(r)
		if err == nil {
			a.Body.Close()
		}
		return err
	}
	if err := ask(); err != nil {
		t.Fatal(err)
	}
	if sent := <-got; !strings.Contains(sent, "Bearer key") {
		t.Errorf("our own gets %q", sent)
	}
	if err := Certain(t.Context(), l.Addr().String()); err != nil {
		t.Error(err)
	}
	<-got
	defer func() { account = os.Geteuid }()
	account = func() int { return os.Geteuid() + 1 }
	if err := Certain(t.Context(), l.Addr().String()); !errors.Is(err, errForeign) {
		t.Error("another account's:", err)
	}
	<-got
	if err := ask(); !errors.Is(err, errForeign) {
		t.Error("another account's:", err)
	}
	if sent := <-got; sent != "" {
		t.Errorf("another account's gets %q", sent)
	}
}

func TestOnlyThisMachineIsAsked(t *testing.T) {
	for _, address := range []string{"192.0.2.1:80", "0.0.0.0:80", "localhost:80", "[::ffff:192.0.2.1]:80", "x"} {
		start := time.Now()
		if c, err := dial(t.Context(), "tcp", address); err == nil || !strings.Contains(err.Error(), "this machine alone") || time.Since(start) > time.Second {
			t.Error(address, c, err)
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	if _, err := Client().Get("http://" + l.Addr().String()); err == nil {
		t.Error("nobody answered")
	}
}

func TestNoRedirectAndNoProxy(t *testing.T) {
	elsewhere := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere++ }))
	defer other.Close()
	for _, status := range []int{301, 302, 303, 307, 308} {
		first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, status) }))
		a, err := Client().Post(first.URL, "text/plain", strings.NewReader("x"))
		first.Close()
		if err != nil || a.StatusCode != status {
			t.Error(status, a, err)
		}
		if a != nil {
			a.Body.Close()
		}
	}
	if elsewhere != 0 {
		t.Error("it went on", elsewhere, "times")
	}
	// Asking through one would prove nothing: Go sends this machine's addresses to none.
	if Client().Transport.(*http.Transport).Proxy != nil {
		t.Error("it may use a proxy")
	}
}

// Whatever carries a launcher's key goes through Client.
func TestNoOtherClientAsksALauncher(t *testing.T) {
	uses := 0
	for _, dir := range []string{"../launcher", "../lightclient"} {
		err := filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
			if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "stores/resources.go") { // a card is asked with no key
				return err
			}
			text, err := os.ReadFile(path)
			for _, own := range []string{"http.Client{", "http.Transport{", "http.DefaultClient", "http.Post(", "http.Get("} {
				if strings.Contains(string(text), own) {
					t.Errorf("%s has %s", path, own)
				}
			}
			uses += strings.Count(string(text), "loopback.Client()")
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if uses != 4 {
		t.Error("used in", uses, "places")
	}
}

// Nobody there may be another's whom this account cannot see: so it is on macOS.
func TestWhoseListenerIsOurs(t *testing.T) {
	defer func() { whose = owners }()
	me := os.Geteuid()
	for _, c := range []struct {
		what string
		seen [][]int // the last one again and again
		err  error
		want bool
	}{
		{"ours", [][]int{{me}}, nil, true},
		{"nobody", [][]int{nil}, nil, false},
		{"nobody at first", [][]int{nil, {me}}, nil, true},
		{"a stranger's", [][]int{{me + 1}}, nil, false},
		{"ours beside a stranger's", [][]int{{me, me + 1}}, nil, false},
		{"ours after a stranger's", [][]int{{me + 1, me}}, nil, false},
		{"not known", [][]int{{me}}, errors.New("no such table"), false},
	} {
		n := 0
		whose = func(context.Context, netip.AddrPort) ([]int, error) {
			n++
			return c.seen[min(n, len(c.seen))-1], c.err
		}
		if got := ours(t.Context(), netip.MustParseAddrPort("127.0.0.1:80")); got != c.want {
			t.Errorf("%s: %v", c.what, got)
		}
	}
}
