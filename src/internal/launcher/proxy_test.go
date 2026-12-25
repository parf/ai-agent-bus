package launcher

import (
	"slices"
	"strings"
	"testing"
)

// The cases of today's launcher (src/launchers/state-events.test.ts).
func TestLoopbackGoesDirectly(t *testing.T) {
	const own = "127.0.0.1,localhost,::1,127.0.0.0/8"
	is := func(env []string, want ...string) {
		t.Helper()
		if got := loopbackDirect(env); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", env, got, want)
		}
	}
	is(nil)
	is([]string{"NO_PROXY=corp"})
	is([]string{"HTTP_PROXY=", "NO_PROXY=corp"})
	is([]string{"HTTP_PROXY=http://p", "HTTP_PROXY="})
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		for _, name := range []string{name, strings.ToLower(name)} {
			proxy := name + "=http://p:3128"
			is([]string{proxy}, "NO_PROXY="+own, "no_proxy="+own)
			is([]string{proxy, "NO_PROXY=corp, 127.0.0.1"}, "NO_PROXY=corp,127.0.0.1,localhost,::1,127.0.0.0/8", "no_proxy=corp,127.0.0.1,localhost,::1,127.0.0.0/8")
			is([]string{proxy, "no_proxy=corp"}, "NO_PROXY=corp,"+own, "no_proxy=corp,"+own)
			is([]string{proxy, "NO_PROXY=a", "no_proxy=b"}, "NO_PROXY=a,"+own, "no_proxy=b,"+own)
			is([]string{proxy, "NO_PROXY=*", "no_proxy=b"}, "NO_PROXY=*", "no_proxy=b,"+own)
		}
	}
}
