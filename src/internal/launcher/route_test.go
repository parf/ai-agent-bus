package launcher

import (
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// A proxy or certificates that only today's launcher uses end the start, and what
// they are set to is not said.
func TestAWayToTheBusThatOnlyTodaysLauncherHas(t *testing.T) {
	if addr := os.Getenv("ROUTE_ADDR"); addr != "" { // the environment's proxy is read once in a process
		if err := reachable(addr, os.Getenv, http.ProxyFromEnvironment); err != nil {
			os.Stdout.WriteString("REFUSED " + err.Error())
		}
		return
	}
	const secret = "http://me:hunter2@proxy.example:3128"
	t.Run("start", func(t *testing.T) {
		for _, c := range []struct {
			addr, env string
			names     string // the variable in the error, or none
		}{
			{"https://bus.example", "HTTPS_PROXY=" + secret, "HTTPS_PROXY"},
			{"https://bus.example", "https_proxy=" + secret, "https_proxy"},
			{"http://bus.example:7777", "HTTP_PROXY=" + secret, "HTTP_PROXY"},
			{"http://bus.example", "HTTPS_PROXY=" + secret, ""},
			{"https://bus.example", "HTTPS_PROXY=" + secret + " NO_PROXY=bus.example", ""},
			{"https://bus.example", "SSL_CERT_FILE=/hunter2.pem", "SSL_CERT_FILE"},
			{"https://bus.example", "NODE_EXTRA_CA_CERTS=/hunter2.pem", "NODE_EXTRA_CA_CERTS"},
			{"https://bus.example", "SSL_CERT_FILE=/x.pem AGENT_BUS_TLS_FINGERPRINT=sha256:00", ""},
			{"http://bus.example", "SSL_CERT_FILE=/x.pem", ""},
			{"https://bus.example", "", ""},
			{"https://127.0.0.1:1", "SSL_CERT_FILE=/x.pem HTTPS_PROXY=" + secret, ""},
			{"https://[::1]:1", "SSL_CERT_FILE=/x.pem HTTPS_PROXY=" + secret, ""},
			{"http://localhost:1", "HTTP_PROXY=" + secret, ""},
			{"/run/agent-bus/bus.sock", "HTTP_PROXY=" + secret + " HTTPS_PROXY=" + secret + " SSL_CERT_FILE=/x.pem", ""},
		} {
			t.Run("", func(t *testing.T) {
				t.Parallel()
				cmd := exec.Command(os.Args[0], "-test.run=^TestAWayToTheBusThatOnlyTodaysLauncherHas$")
				cmd.Env = append(strings.Fields(c.env), "ROUTE_ADDR="+c.addr)
				out, err := cmd.CombinedOutput()
				_, said, refused := strings.Cut(string(out), "REFUSED ")
				if err != nil || refused != (c.names != "") || !strings.Contains(said, c.names) || refused && !strings.Contains(said, "AB_LAUNCHER=old") || strings.Contains(string(out), "hunter2") {
					t.Errorf("%s with %s: %v %s", c.addr, c.env, err, out)
				}
			})
		}
	})
	// Every launcher asks: NewClaim does, before it makes or opens anything.
	t.Setenv("SSL_CERT_FILE", "/x.pem")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if _, err := NewClaim("claude", "https://bus.example", t.TempDir()); err == nil || !strings.Contains(err.Error(), "SSL_CERT_FILE") {
		t.Error(err)
	}
	if left, _ := os.ReadDir(os.Getenv("XDG_STATE_HOME")); len(left) != 0 {
		t.Error("it left", left)
	}
}
