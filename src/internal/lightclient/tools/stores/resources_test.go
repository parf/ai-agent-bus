package stores

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	neturl "net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/egress"
)

// cards is a session whose daemon lists one card with that source and one Service.
func cards(t *testing.T, uri, source, service, secret string) func() (any, any) {
	s := newSession(t, "bus-token", "", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/secret" && secret == "":
			w.WriteHeader(404)
		case r.URL.Path == "/secret" && secret == "fault":
			w.WriteHeader(500)
		case r.URL.Path == "/secret":
			io.WriteString(w, secret)
		case r.URL.Query().Get("kind") == "service":
			fmt.Fprintf(w, `[{"name":"up@h","kind":"service","protocol":"mcp","addr":%q}]`, service)
		default:
			fmt.Fprintf(w, `[{"name":"c@h","kind":"resource","allow":["*"],"resource":{"uri":%q,"source":%q}}]`, uri, source)
		}
	})
	return func() (any, any) { return request(t, s, t.Context(), "resources/read", map[string]string{"uri": uri}) }
}

// mcpServer answers as an MCP server does, in JSON or as an event stream.
func mcpServer(t *testing.T, stream bool, result string) (url string, heard *[]string) {
	heard = &[]string{}
	d := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			ID     *int
			Method string
			Params json.RawMessage
		}
		check(t, json.NewDecoder(r.Body).Decode(&m))
		*heard = append(*heard, fmt.Sprintf("%s auth=%q session=%q version=%q", m.Method, r.Header.Get("Authorization"), r.Header.Get("Mcp-Session-Id"), r.Header.Get("Mcp-Protocol-Version")))
		if r.Header.Get("X-Agent-Bus-Token") != "" {
			t.Error("the bus token left the bus")
		}
		if m.ID == nil {
			w.WriteHeader(202)
			return
		}
		answer := result
		if m.Method == "initialize" {
			w.Header().Set("Mcp-Session-Id", "s1")
			answer = `"result":{"protocolVersion":"2025-06-18"}`
		}
		answer = fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,%s}`, *m.ID, answer)
		if stream {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			fmt.Fprintf(w, ": hello\n\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\nid: 7\ndata: %s\r\n\r\n", strings.Replace(answer, ",", ",\ndata: ", 1))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, answer)
	}))
	t.Cleanup(d.Close)
	return d.URL, heard
}

func TestAReadThroughAServiceIsForwardedWithItsOwnSecret(t *testing.T) {
	for _, stream := range []bool{false, true} {
		url, heard := mcpServer(t, stream, `"result":{"contents":[{"uri":"db://x","text":"up"}],"cacheScope":"public","_meta":{"a":1}}`)
		got, fail := cards(t, "db://x", "up@h", url, "OTHER=x\nMCP_AUTHORIZATION=Bearer t0k\n")()
		if raw, _ := json.Marshal(got); string(raw) != `{"_meta":{"a":1},"cacheScope":"public","contents":[{"text":"up","uri":"db://x"}]}` {
			t.Errorf("stream %v: %s %v", stream, raw, fail)
		}
		want := []string{`initialize auth="Bearer t0k" session="" version=""`, `notifications/initialized auth="Bearer t0k" session="s1" version="2025-06-18"`,
			`resources/read auth="Bearer t0k" session="s1" version="2025-06-18"`}
		if fmt.Sprint(*heard) != fmt.Sprint(want) {
			t.Errorf("stream %v: heard %v", stream, *heard)
		}
	}
	url, heard := mcpServer(t, false, `"error":{"code":-32002,"message":"no such row","data":{"k":1}}`)
	_, fail := cards(t, "db://x", "up@h", url, "")()
	if raw, _ := json.Marshal(fail); string(raw) != `{"code":-32002,"data":{"k":1},"message":"MCP error -32002: no such row"}` || !strings.Contains((*heard)[0], `auth=""`) {
		t.Errorf("%s, heard %v", raw, *heard)
	}
	// Whether it has a secret is unknown, so it is not reached without one.
	url, heard = mcpServer(t, false, `"result":{}`)
	if _, fail := cards(t, "db://x", "up@h", url, "fault")(); len(*heard) != 0 || !strings.Contains(fmt.Sprint(fail), "did not answer") {
		t.Errorf("%v, heard %v", fail, *heard)
	}
}

// Go sends Authorization on to another port or scheme of a host, and to a name
// under it.
func TestAServicesSecretStaysWithItsOwnServer(t *testing.T) {
	var reached atomic.Int64
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	defer elsewhere.Close()
	var status atomic.Int64
	var to atomic.Value
	moves := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			reached.Add(1)
		}
		w.Header().Set("Location", to.Load().(string))
		w.WriteHeader(int(status.Load()))
	})
	plain, tls := httptest.NewServer(moves), httptest.NewTLSServer(moves)
	defer plain.Close()
	defer tls.Close()
	transport := tls.Client().Transport.(*http.Transport)
	transport.TLSClientConfig.InsecureSkipVerify = true // only here: the certificate names another host
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		_, port, _ := net.SplitHostPort(addr) // every name is this machine
		return new(net.Dialer).DialContext(ctx, network, "127.0.0.1:"+port)
	}
	own := web
	web = func(egress.Route) (*http.Client, func(), error) {
		return &http.Client{Transport: transport}, func() {}, nil
	}
	defer func() { web = own }()
	port := func(s *httptest.Server) string { return s.URL[strings.LastIndex(s.URL, ":"):] }
	for _, c := range []struct {
		from   string
		status int
		to     string
	}{
		{"http://svc.test" + port(plain), 307, "http://svc.test" + port(elsewhere) + "/mcp"}, // another port
		{"http://svc.test" + port(plain), 308, "http://sub.svc.test" + port(elsewhere) + "/mcp"},
		{"https://svc.test" + port(tls), 307, "http://svc.test" + port(elsewhere) + "/mcp"},
		{"http://svc.test" + port(plain), 302, "/mcp/"}, // it would become a GET
		{"http://svc.test" + port(plain), 307, "/mcp"},  // and so on for ever
	} {
		status.Store(int64(c.status))
		to.Store(c.to)
		_, fail := cards(t, "db://x", "up@h", c.from+"/mcp", "MCP_AUTHORIZATION=Bearer t0k\n")()
		if n := reached.Swap(0); n != 0 || !strings.Contains(fmt.Sprint(fail), fmt.Sprintf("answered initialize with a redirect that is not followed (status %d)", c.status)) {
			t.Errorf("%v: %d requests followed it, answer %v", c, n, fail)
		}
	}
}

func TestAServiceMayMoveWithinItsOwnServer(t *testing.T) {
	url, heard := mcpServer(t, false, `"result":{"contents":[{"uri":"db://x","text":"up"}]}`)
	up, err := neturl.Parse(url)
	check(t, err)
	through := httputil.NewSingleHostReverseProxy(up)
	d := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp" {
			http.Redirect(w, r, "/mcp/", 307)
			return
		}
		through.ServeHTTP(w, r)
	}))
	defer d.Close()
	got, fail := cards(t, "db://x", "up@h", d.URL+"/mcp", "MCP_AUTHORIZATION=Bearer t0k\n")()
	if raw, _ := json.Marshal(got); !strings.Contains(string(raw), `"text":"up"`) || len(*heard) != 3 || strings.Count(fmt.Sprint(*heard), `auth="Bearer t0k"`) != 3 {
		t.Errorf("%s %v, heard %v", raw, fail, *heard)
	}
}

func TestAPlainCardIsFetchedUpToALimit(t *testing.T) {
	var sent atomic.Int64
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Agent-Bus-Token") != "" {
			t.Error("the bus token left the bus")
		}
		switch r.URL.Path {
		case "/text":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			io.WriteString(w, "\ufeffhello <b>")
		case "/bytes":
			w.Header().Set("Content-Type", "image/png")
			io.WriteString(w, "\x00\xff")
		case "/endless":
			for r.Context().Err() == nil {
				n, err := w.Write(make([]byte, 1<<20))
				if sent.Add(int64(n)); err != nil {
					return
				}
			}
		default:
			w.WriteHeader(410)
		}
	}))
	defer web.Close()
	for path, want := range map[string]string{
		"/text":  `{"cacheScope":"public","contents":[{"mimeType":"text/plain","text":"hello \u003cb\u003e","uri":"URI"}]}`,
		"/bytes": `{"cacheScope":"public","contents":[{"blob":"AP8=","mimeType":"image/png","uri":"URI"}]}`,
	} {
		got, fail := cards(t, web.URL+path, "", "", "")()
		if raw, _ := json.Marshal(got); string(raw) != strings.ReplaceAll(want, "URI", web.URL+path) {
			t.Errorf("%s: %s %v", path, raw, fail)
		}
	}
	for path, want := range map[string]string{"/gone": "answered 410", "/endless": "larger than 10 MiB"} {
		if _, fail := cards(t, web.URL+path, "", "", "")(); !strings.Contains(fmt.Sprint(fail), want) {
			t.Errorf("%s: %v", path, fail)
		}
	}
	if sent.Load() > 64<<20 {
		t.Errorf("%d bytes were taken", sent.Load())
	}
	if _, fail := cards(t, "file:///etc/hostname", "", "", "")(); !strings.Contains(fmt.Sprint(fail), "Resource not found") {
		t.Errorf("a local file: %v", fail)
	}
}

func TestATemplateMatchesWhatItExpandsTo(t *testing.T) {
	for _, c := range []struct {
		template, uri string
		want          bool
	}{
		{"md://n/{+p}", "md://n/a/b.md", true}, {"md://n/{p}", "md://n/a/b.md", false}, {"md://n/{p}", "md://n/b.md", true},
		{"md://n/{p}.md", "md://other/b.md", false}, {"md://n/{p}.md", "md://n/bxmd", false}, {"md://n/{p}", "md://n/", false}, {"a:{}", "a:b", true},
	} {
		if matches(c.template, c.uri) != c.want {
			t.Errorf("%s and %s: want %v", c.template, c.uri, c.want)
		}
	}
	start := time.Now()
	if matches("a:"+strings.Repeat("{+x}", 40)+"!", "a:"+strings.Repeat("a", 20000)); time.Since(start) > 3*time.Second {
		t.Error("a template holds the client")
	}
}
