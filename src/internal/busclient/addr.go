package busclient

import (
	"net"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/parf/ai-agent-bus/internal/api"
)

// CanonicalAddr is one spelling for every way to write a daemon's address, to
// compare two of them. Dial the address as it was given.
func CanonicalAddr(addr string) string {
	if !api.IsTCP(addr) {
		if addr == "" {
			return ""
		}
		dir, err := filepath.EvalSymlinks(filepath.Dir(addr))
		if err != nil {
			return filepath.Clean(addr)
		}
		return filepath.Join(dir, filepath.Base(addr))
	}
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" {
		return addr
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + net.JoinHostPort(host, port) + strings.TrimRight(u.EscapedPath(), "/")
}
