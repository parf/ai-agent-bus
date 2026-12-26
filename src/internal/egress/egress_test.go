package egress

import (
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func from(vars ...string) Route {
	env := map[string]string{}
	for _, v := range vars {
		name, value, _ := strings.Cut(v, "=")
		env[name] = value
	}
	r, err := Parse(From(func(name string) string { return env[name] }, "/work").Text()) // as a session's file has it
	if err != nil {
		panic(err)
	}
	return r
}

func way(t *testing.T, r Route, to string) string {
	t.Helper()
	u, err := url.Parse(to)
	if err != nil {
		t.Fatal(err)
	}
	through, err := r.Proxy(&http.Request{URL: u})
	switch {
	case err != nil:
		return "error: " + err.Error()
	case through == nil:
		return "direct"
	}
	return through.String()
}

// The rules are those that Bun's own fetch showed for today's bus tools.
func TestTheProxyIsTheOneTheVariablesName(t *testing.T) {
	const p, q = "http://p:1", "http://q:2"
	for _, c := range []struct{ vars, to, want string }{
		{"HTTP_PROXY=" + p, "http://a.example/", p},
		{"http_proxy=" + p, "http://a.example/", p},
		{"HTTP_PROXY=" + q + " http_proxy=" + p, "http://a.example/", p},
		{"ALL_PROXY=" + p, "http://a.example/", p},
		{"ALL_PROXY=" + p, "https://a.example/", p},
		{"ALL_PROXY=" + q + " HTTPS_PROXY=" + p, "https://a.example/", p},
		{"HTTPS_PROXY=" + p, "http://a.example/", "direct"},
		{"HTTP_PROXY=" + p, "https://a.example/", "direct"},
		{"HTTP_PROXY=p:1", "http://a.example/", p},
		{"HTTPS_PROXY=https://p:1", "https://a.example/", "https://p:1"},
		{"HTTP_PROXY=" + p + " NO_PROXY=a.example", "http://a.example/", "direct"},
		{"HTTP_PROXY=" + p + " NO_PROXY=a.example", "http://aa.example/", p},
		{"HTTP_PROXY=" + p + " NO_PROXY=other,example", "http://a.example/", "direct"},
		{"HTTP_PROXY=" + p + " no_proxy=.example", "http://A.Example./", "direct"},
		{"HTTP_PROXY=" + p + " NO_PROXY=*", "http://a.example/", "direct"},
		{"HTTP_PROXY=" + p + " NO_PROXY=10.0.0.0/8", "http://10.1.1.1/", "direct"},
		{"HTTP_PROXY=" + p + " NO_PROXY=10.0.0.0/8", "http://11.1.1.1/", p},
		{"HTTP_PROXY=" + p + " NO_PROXY=a.example:80", "http://a.example/", "direct"},
		{"HTTP_PROXY=" + p + " NO_PROXY=a.example:80", "http://a.example:81/", p},
		{"HTTP_PROXY=" + p + " NO_PROXY=[fd00::1]:80", "http://[fd00::1]/", "direct"},
		{"NO_PROXY=x", "http://a.example/", "direct"},
	} {
		if got := way(t, from(strings.Fields(c.vars)...), c.to); got != c.want {
			t.Errorf("%s: %s goes %s, want %s", c.vars, c.to, got, c.want)
		}
	}
}

func TestThisMachineIsNeverReachedThroughAProxy(t *testing.T) {
	const p = "http://p:1"
	r := from("ALL_PROXY="+p, "all_proxy="+p, "HTTP_PROXY="+p, "http_proxy="+p, "HTTPS_PROXY="+p, "https_proxy="+p, "NO_PROXY=", "no_proxy=")
	for _, host := range []string{"127.0.0.1", "127.0.0.1:80", "127.9.8.7", "127.1", "localhost", "LocalHost:7777", "localhost.", "bus.localhost", "[::1]", "[::1]:443", "[::ffff:127.0.0.1]", "[0:0:0:0:0:0:0:1]"} {
		for _, scheme := range []string{"http", "https"} {
			if got := way(t, r, scheme+"://"+host+"/x"); got != "direct" {
				t.Errorf("%s://%s goes %s", scheme, host, got)
			}
		}
	}
	for _, host := range []string{"127.example", "localhost.example", "notlocalhost", "128.0.0.1", "[::2]"} {
		if got := way(t, r, "http://"+host+"/"); got != p {
			t.Errorf("%s goes %s", host, got)
		}
	}
}

func TestAProxyThatCannotBeUsedIsNamedAndNotShown(t *testing.T) {
	for _, c := range []struct{ name, value, want string }{
		{"ALL_PROXY", "socks5://me:hunter2@p:1", "SOCKS"},
		{"http_proxy", "socks5h://me:hunter2@p:1", "SOCKS"},
		{"HTTP_PROXY", "http://me:hunter2 x@[", "not the address"},
		{"HTTP_PROXY", "ftp://me:hunter2@p", "not the address"},
		{"HTTP_PROXY", "http://me:hunter2@", "not the address"},
		{"HTTP_PROXY", "http://me:%zzhunter2@p:1", "not the address"},
	} {
		r := from(c.name + "=" + c.value)
		got := way(t, r, "http://a.example/")
		if !strings.HasPrefix(got, "error: "+c.name+" ") || !strings.Contains(got, c.want) || strings.Contains(got, "hunter2") {
			t.Errorf("%s=%s: %s", c.name, c.value, got)
		}
		if got := way(t, r, "http://127.0.0.1/"); got != "direct" {
			t.Errorf("%s=%s: this machine: %s", c.name, c.value, got)
		}
	}
	if _, err := Parse(`{"http":{"value":"hunter2"`); err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("a broken text: %v", err)
	}
}

func TestARouteShowsNothingOfItself(t *testing.T) {
	r := from("HTTP_PROXY=http://me:hunt%40er2@p:1")
	all := fmt.Sprintf("%v %+v %#v %s %q", r, r, r, r, struct{ r Route }{r})
	if strings.Contains(all, "me:") || strings.Contains(all, "er2") {
		t.Error(all)
	}
	text := "x http://me:hunt%40er2@p:1 y me:hunt%40er2 z hunt@er2 hunt%40er2"
	for _, s := range r.Secrets() {
		text = strings.ReplaceAll(text, s, "-")
	}
	if text != "x - y - z - -" {
		t.Errorf("left: %s", text)
	}
}

func TestWithoutTheVariablesThereIsNoRoute(t *testing.T) {
	for _, vars := range [][]string{nil, {"NO_PROXY=corp"}, {"HTTP_PROXY=", "SSL_CERT_FILE="}} {
		r := from(vars...)
		roots, err := r.Roots()
		if r.Text() != "" || roots != nil || err != nil || way(t, r, "http://a.example/") != "direct" {
			t.Errorf("%v: %q %v %v", vars, r.Text(), roots, err)
		}
	}
}

func TestOwnCertificatesAreAddedToTheSystems(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "ca.pem")
	pem := "-----BEGIN CERTIFICATE-----\n" + base64.StdEncoding.EncodeToString(srv.Certificate().Raw) + "\n-----END CERTIFICATE-----\n"
	if err := os.WriteFile(file, []byte(pem), 0600); err != nil {
		t.Fatal(err)
	}
	system, err := x509.SystemCertPool()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS"} {
		roots, err := from(name + "=" + file).Roots()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := srv.Certificate().Verify(x509.VerifyOptions{Roots: roots, CurrentTime: srv.Certificate().NotBefore.Add(time.Hour)}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		want := system.Clone()
		want.AddCert(srv.Certificate())
		if !roots.Equal(want) {
			t.Errorf("%s: not the system's and one more", name)
		}
	}
	for _, bad := range []string{"none.pem", "/dev/null"} {
		if _, err := from("SSL_CERT_FILE=" + bad).Roots(); err == nil || !strings.HasPrefix(err.Error(), "SSL_CERT_FILE") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if text := from("SSL_CERT_FILE=own.pem").Text(); !strings.Contains(text, `"/work/own.pem"`) {
		t.Error(text)
	}
}
