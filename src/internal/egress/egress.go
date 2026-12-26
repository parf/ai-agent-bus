// Package egress is the way out that one session's environment asks for: the proxies,
// what they are not for, and certificates beside the system's. It reads no environment
// by itself and keeps nothing in common between two routes, so one process can serve
// sessions that go different ways.
package egress

import (
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Route is safe to copy and never changes. The zero one is direct, with the system's
// certificates. Printing it shows nothing of it: a proxy's address can hold a password.
type Route struct{ in func() wire } // fmt opens a pointer in some prints, and never a function

func with(w wire) Route { return Route{func() wire { return w }} }

func (r Route) wire() wire {
	if r.in == nil {
		return wire{}
	}
	return r.in()
}

// set is a variable, by whose name a person knows it.
type set struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type wire struct {
	HTTP    *set   `json:"http,omitempty"`
	HTTPS   *set   `json:"https,omitempty"`
	Except  string `json:"except,omitempty"`
	Trusted []set  `json:"trusted,omitempty"` // files of certificates, by their full path
}

// From is the route that the variables ask for. A path in them is one from dir. The
// rules are those of today's bus tools: the lower-case name goes first, and ALL_PROXY
// is for what has no proxy of its own.
func From(getenv func(string) string, dir string) Route {
	var w wire
	first := func(names ...string) *set {
		for _, name := range names {
			if v := strings.TrimSpace(getenv(name)); v != "" {
				return &set{name, v}
			}
		}
		return nil
	}
	w.HTTP = first("http_proxy", "HTTP_PROXY", "all_proxy", "ALL_PROXY")
	w.HTTPS = first("https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY")
	if no := first("no_proxy", "NO_PROXY"); no != nil && (w.HTTP != nil || w.HTTPS != nil) {
		w.Except = no.Value
	}
	for _, name := range []string{"SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS"} {
		if file := getenv(name); file != "" {
			if !filepath.IsAbs(file) {
				file = filepath.Join(dir, file)
			}
			w.Trusted = append(w.Trusted, set{name, file})
		}
	}
	return with(w)
}

// Text is what Parse makes the route of again, "" for the zero one. It can hold a
// password.
func (r Route) Text() string {
	w := r.wire()
	if w.HTTP == nil && w.HTTPS == nil && len(w.Trusted) == 0 {
		return ""
	}
	text, _ := json.Marshal(w)
	return string(text)
}

func Parse(text string) (Route, error) {
	var w wire
	if text != "" && json.Unmarshal([]byte(text), &w) != nil {
		return Route{}, errors.New("the session's proxy and certificates cannot be read") // the cause could quote them
	}
	return with(w), nil
}

func (r Route) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte("[route]")) }

// Secrets are the texts of it that no log or error may show, the longest first.
func (r Route) Secrets() (out []string) {
	for _, s := range []*set{r.wire().HTTP, r.wire().HTTPS} {
		if s == nil {
			continue
		}
		out = append(out, s.Value)
		if u, err := s.proxy(); err == nil && u.User != nil {
			password, _ := u.User.Password()
			_, escaped, _ := strings.Cut(u.User.String(), ":")
			out = append(out, u.String(), u.User.String(), escaped, password)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return len(b) - len(a) })
	return slices.DeleteFunc(slices.Compact(out), func(s string) bool { return s == "" })
}

// proxy is the address in s. An error names the variable, never its value.
func (s *set) proxy() (*url.URL, error) {
	text := s.Value
	if !strings.Contains(text, "://") {
		text = "http://" + text
	}
	u, err := url.Parse(text)
	switch {
	case err != nil || u.Hostname() == "":
		return nil, fmt.Errorf("%s is not the address of a proxy", s.Name)
	case strings.HasPrefix(u.Scheme, "socks"):
		return nil, fmt.Errorf("%s names a SOCKS proxy, which is not supported; an http:// or https:// one is", s.Name)
	case u.Scheme != "http" && u.Scheme != "https":
		return nil, fmt.Errorf("%s is not the address of an http:// or https:// proxy", s.Name)
	}
	return u, nil
}

// own says whether host is this machine's own address.
func own(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	host, _, _ = strings.Cut(host, "%") // an IPv6 zone
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	short := strings.HasPrefix(host, "127.") && strings.Trim(host, "0123456789.") == "" // 127.1
	return short || host == "localhost" || strings.HasSuffix(host, ".localhost")
}

// Proxy is an http.Transport's. This machine's own addresses are always direct,
// whatever the variables say.
func (r Route) Proxy(q *http.Request) (*url.URL, error) {
	s := r.wire().HTTP
	if q.URL.Scheme == "https" {
		s = r.wire().HTTPS
	}
	if s == nil || own(q.URL.Hostname()) || r.excepted(q.URL) {
		return nil, nil
	}
	return s.proxy()
}

// excepted says whether NO_PROXY names where u goes: a host with all under it, an
// address, a network such as 10.0.0.0/8, or * for everything. A port makes it that
// port's alone.
func (r Route) excepted(u *url.URL) bool {
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	ip := net.ParseIP(host)
	for _, one := range strings.FieldsFunc(strings.ToLower(r.wire().Except), func(c rune) bool { return c == ',' || c == ' ' || c == '\t' }) {
		if one == "*" {
			return true
		}
		if _, network, err := net.ParseCIDR(one); err == nil {
			if ip != nil && network.Contains(ip) {
				return true
			}
			continue
		}
		if h, p, err := net.SplitHostPort(one); err == nil {
			if p != port {
				continue
			}
			one = h
		}
		one = strings.Trim(one, "[]")
		if of := net.ParseIP(one); of != nil {
			if of.Equal(ip) {
				return true
			}
			continue
		}
		if one = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(one, "*"), "."), "."); one != "" && (host == one || strings.HasSuffix(host, "."+one)) {
			return true
		}
	}
	return false
}

// Roots are the system's certificates and the route's own, or nil for the system's
// alone.
func (r Route) Roots() (*x509.CertPool, error) {
	if len(r.wire().Trusted) == 0 {
		return nil, nil
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		return nil, fmt.Errorf("the system's certificates: %w", err)
	}
	for _, s := range r.wire().Trusted {
		data, err := os.ReadFile(s.Value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.Name, err)
		}
		if !roots.AppendCertsFromPEM(data) {
			return nil, fmt.Errorf("%s: there is no certificate in %s", s.Name, s.Value)
		}
	}
	return roots, nil
}
