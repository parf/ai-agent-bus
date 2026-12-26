package launcher

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/parf/ai-agent-bus/internal/egress"
)

// routeKey is where a session's file has the way out that its launcher's environment
// asked for. It is there only if one was.
const routeKey = "AGENT_BUS_ROUTE"

// routeOf is the route in an environment. A file's path in it is one from dir.
func routeOf(env []string, dir string) egress.Route {
	return egress.From(func(name string) string {
		for _, set := range slices.Backward(env) { // of two, a program gets the last
			if value, ok := strings.CutPrefix(set, name+"="); ok {
				return value
			}
		}
		return ""
	}, dir)
}

// reachable refuses a bus whose proxy cannot be used, before anything is made or
// opened. The error names the variable, never its value, which can hold a password.
func reachable(addr string, route egress.Route) error {
	u, err := url.Parse(addr)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" {
		return nil // a socket, or what the connection itself refuses
	}
	if _, err := route.Proxy(&http.Request{URL: u}); err != nil {
		return fmt.Errorf("%w: %w", errRoute, err)
	}
	return nil
}

var errRoute = errors.New("the bus cannot be reached as your environment asks")
