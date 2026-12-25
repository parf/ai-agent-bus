package launcher

import (
	"slices"
	"strings"
)

// loopbackDirect is what an environment needs so that calls to this machine's own
// loopback addresses go directly when it names a proxy; nothing when it names none.
// Every other address goes as the person set it: what either spelling of NO_PROXY
// says stays, and is only added to. A Go program calls these addresses directly by
// itself; the launcher's children are others. Twin of loopbackNoProxy
// (src/agents/shared/loopback.ts).
func loopbackDirect(env []string) []string {
	get := func(names ...string) string {
		for _, name := range names {
			for _, set := range slices.Backward(env) { // of two, a program gets the last
				if value, ok := strings.CutPrefix(set, name+"="); ok {
					if value != "" {
						return value
					}
					break
				}
			}
		}
		return ""
	}
	if get("HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy") == "" {
		return nil
	}
	add := func(value string) string {
		var list []string
		for _, one := range append(strings.Split(value, ","), "127.0.0.1", "localhost", "::1", "127.0.0.0/8") {
			if one = strings.TrimSpace(one); one == "*" {
				return value
			} else if one != "" && !slices.Contains(list, one) {
				list = append(list, one)
			}
		}
		return strings.Join(list, ",")
	}
	return []string{"NO_PROXY=" + add(get("NO_PROXY", "no_proxy")), "no_proxy=" + add(get("no_proxy", "NO_PROXY"))}
}
