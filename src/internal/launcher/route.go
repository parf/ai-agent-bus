package launcher

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
)

// reachable refuses a bus that today's launcher reaches and the light client does
// not: it uses no proxy, and knows no certificates but the system's and a pinned one.
// proxy is http.ProxyFromEnvironment. The error names the variable, never its value,
// which can hold a password.
func reachable(addr string, getenv func(string) string, proxy func(*http.Request) (*url.URL, error)) error {
	u, err := url.Parse(addr)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" {
		return nil // a socket, or what the connection itself refuses
	}
	if ip := net.ParseIP(u.Hostname()); u.Hostname() == "localhost" || ip != nil && ip.IsLoopback() {
		return nil
	}
	set := func(names ...string) string {
		for _, name := range names {
			if getenv(name) != "" {
				return name
			}
		}
		return ""
	}
	why := ""
	if through, err := proxy(&http.Request{URL: u}); err != nil || through != nil { // an error is a proxy too, one that cannot be read
		names := []string{"HTTP_PROXY", "http_proxy"}
		if u.Scheme == "https" {
			names = []string{"HTTPS_PROXY", "https_proxy"}
		}
		why = set(names...) + " sends the way to the bus through a proxy, which this launcher does not use"
	} else if name := set("SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS"); name != "" && u.Scheme == "https" && getenv("AGENT_BUS_TLS_FINGERPRINT") == "" {
		why = name + " names certificates of your own, which this launcher does not use for the bus"
	}
	if why == "" {
		return nil
	}
	return fmt.Errorf("%w: %s; start with AB_LAUNCHER=old", errRoute, why)
}

var errRoute = errors.New("the bus cannot be reached as your environment asks")
