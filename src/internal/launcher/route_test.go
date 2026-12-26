package launcher

import (
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/parf/ai-agent-bus/internal/egress"
)

const hiddenProxy = "http://me:hunter2@"

// noRoute takes away what the test's own environment says.
func noRoute(t *testing.T) {
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS"} {
		t.Setenv(name, "")
		t.Setenv(strings.ToLower(name), "")
	}
	t.Setenv("AGENT_BUS_TLS_FINGERPRINT", "")
	t.Setenv("AGENT_BUS_TOKEN", "a-token-of-the-owner")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
}

// asks starts as every launcher does, and asks the bus who it is.
func asks(t *testing.T, addr string) (string, error) {
	t.Helper()
	c, err := NewClaim("claude", addr, t.TempDir())
	if err != nil {
		return "", err
	}
	defer c.Locks.Close()
	defer c.Owner.Close()
	return c.Owner.Who(t.Context())
}

func theBus(rw http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/identity" {
		_, _ = rw.Write([]byte(`{"protocol":1,"protocol_min":1}`))
		return
	}
	_, _ = rw.Write([]byte(`{"you":"alice@h"}`))
}

func TestTheLauncherGoesAsItsEnvironmentAsks(t *testing.T) {
	noRoute(t)
	if _, err := x509.SystemCertPool(); err != nil { // Go reads SSL_CERT_FILE by itself, once: here without one
		t.Fatal(err)
	}
	var through atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if through.Add(1); r.Header.Get("Proxy-Authorization") == "" {
			t.Error("the proxy is given no password")
		}
		theBus(rw, r)
	}))
	defer proxy.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(theBus))
	defer secure.Close()
	plain := httptest.NewServer(http.HandlerFunc(theBus))
	defer plain.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: secure.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	address := hiddenProxy + strings.TrimPrefix(proxy.URL, "http://")
	for _, c := range []struct {
		what, addr string
		vars       map[string]string
		proxied    bool
		fails      string
	}{
		{"through a proxy", "http://bus.example", map[string]string{"HTTP_PROXY": address}, true, ""},
		{"ALL_PROXY alone", "http://bus.example", map[string]string{"ALL_PROXY": address}, true, ""},
		{"this machine, whatever is set", plain.URL, map[string]string{"ALL_PROXY": address, "HTTP_PROXY": address, "http_proxy": address}, false, ""},
		{"this machine by name", strings.Replace(plain.URL, "127.0.0.1", "localhost", 1), map[string]string{"ALL_PROXY": address, "http_proxy": address}, false, ""},
		{"own certificates here", secure.URL, map[string]string{"SSL_CERT_FILE": ca, "https_proxy": address}, false, ""},
		{"the other variable", secure.URL, map[string]string{"NODE_EXTRA_CA_CERTS": ca}, false, ""},
		{"no certificates", secure.URL, nil, false, "certificate"},
		{"no such file", secure.URL, map[string]string{"NODE_EXTRA_CA_CERTS": "/none.pem"}, false, "NODE_EXTRA_CA_CERTS"},
		{"SOCKS", "http://bus.example", map[string]string{"ALL_PROXY": "socks5://me:hunter2@x:1"}, false, "ALL_PROXY names a SOCKS proxy"},
		{"no address", "http://bus.example", map[string]string{"http_proxy": hiddenProxy + " x["}, false, "http_proxy is not the address"},
		{"an https proxy and a fingerprint", "https://bus.example", map[string]string{"https_proxy": "https://me:hunter2@x:1", "AGENT_BUS_TLS_FINGERPRINT": "sha256:" + strings.Repeat("ab", 32)}, false, "https_proxy names an https:// proxy"},
		{"SOCKS, and a bus on this machine", plain.URL, map[string]string{"ALL_PROXY": "socks5://me:hunter2@x:1"}, false, ""},
	} {
		t.Run(c.what, func(t *testing.T) {
			noRoute(t)
			for name, value := range c.vars {
				t.Setenv(name, value)
			}
			through.Store(0)
			who, err := asks(t, c.addr)
			switch {
			case c.fails == "" && (err != nil || who != "alice@h"):
				t.Errorf("%q, %v", who, err)
			case c.fails != "" && (err == nil || !strings.Contains(err.Error(), c.fails) || strings.Contains(err.Error(), "hunter2")):
				t.Errorf("want an error with %q: %v", c.fails, err)
			}
			if used := through.Load() > 0; used != c.proxied {
				t.Errorf("through the proxy: %v", used)
			}
		})
	}
	// A proxy that cannot be used is refused before anything is made or opened.
	noRoute(t)
	t.Setenv("ALL_PROXY", "socks5://x:1")
	if _, err := NewClaim("claude", "http://bus.example", t.TempDir()); err == nil {
		t.Error("it started")
	}
	if left, _ := os.ReadDir(os.Getenv("XDG_STATE_HOME")); len(left) != 0 {
		t.Error("it left", left)
	}
}

// The route goes into the session's file, with the token, and only if there is one.
func TestTheSessionsFileHasTheRouteOnlyIfThereIsOne(t *testing.T) {
	c := &Claim{Runtime: "claude", Cwd: "/work"}
	given := func(env []string) string {
		c.Route = routeOf(env, "/work")
		return c.SessionEnv(Named{}, env, "", "")[routeKey]
	}
	for _, env := range [][]string{nil, {"PATH=/bin", "NO_PROXY=corp"}, {"HTTP_PROXY=", "SSL_CERT_FILE="}} {
		c.Route = routeOf(env, "/work")
		if got, there := c.SessionEnv(Named{}, env, "", "")[routeKey]; there {
			t.Errorf("%v: %q", env, got)
		}
	}
	got := given([]string{"HTTPS_PROXY=http://old:1", "HTTPS_PROXY=" + hiddenProxy + "p:1", "SSL_CERT_FILE=own.pem"})
	route, err := egress.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	q, _ := http.NewRequest("GET", "https://bus.example", nil)
	if to, err := route.Proxy(q); err != nil || to.String() != hiddenProxy+"p:1" || !strings.Contains(got, `"/work/own.pem"`) {
		t.Errorf("%v %v", to, err)
	}
}

// A runtime's own option may give the session another folder: the file stays the one that
// the start found.
func TestARelativeCertificateFileIsOneFromTheStart(t *testing.T) {
	noRoute(t)
	here, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(here, link); err != nil {
		t.Fatal(err)
	}
	t.Chdir(link)
	t.Setenv("SSL_CERT_FILE", "own.pem")
	c, err := NewClaim("codex", "http://127.0.0.1:1", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Locks.Close()
	defer c.Owner.Close()
	c.Cwd = "/elsewhere"
	if got := c.SessionEnv(Named{}, os.Environ(), "", "")[routeKey]; !strings.Contains(got, `"`+filepath.Join(here, "own.pem")+`"`) {
		t.Error(got)
	}
}
