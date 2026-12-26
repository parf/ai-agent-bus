package app

import (
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/parf/ai-agent-bus/internal/egress"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// outside is what lies beyond the proxies: the bus as bus.example and example.com, a
// plain card and a Service. Nothing of it can be reached without one.
type outside struct {
	secure *httptest.Server // https, with a certificate of its own authority
	plain  http.Handler
	ca     string
}

func (w *world) outside() *outside {
	bus := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(&url.URL{Scheme: "http", Host: "bus"})
	}, FlushInterval: -1, Transport: &http.Transport{Dial: func(string, string) (net.Conn, error) { return net.Dial("unix", w.addr) }}}
	o := &outside{ca: filepath.Join(w.root, "ca.pem")}
	o.plain = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch host := r.Host; {
		case host == "service.example":
			service(rw, r)
		case r.URL.Path == "/two":
			io.WriteString(rw, "the card of two")
		default:
			bus.ServeHTTP(rw, r)
		}
	})
	o.secure = httptest.NewTLSServer(o.plain)
	w.t.Cleanup(o.secure.Close)
	check(w.t, os.WriteFile(o.ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: o.secure.Certificate().Raw}), 0600))
	return o
}

// service is an MCP server with one resource.
func service(rw http.ResponseWriter, r *http.Request) {
	var q struct {
		ID     json.RawMessage
		Method string
	}
	_ = json.NewDecoder(r.Body).Decode(&q)
	result := map[string]any{"initialize": map[string]any{"protocolVersion": "2025-06-18", "capabilities": struct{}{}, "serverInfo": map[string]string{"name": "s", "version": "1"}},
		"resources/read": map[string]any{"contents": []map[string]string{{"uri": "http://service.example/doc", "text": "from the Service"}}}}[q.Method]
	if q.ID == nil {
		rw.WriteHeader(http.StatusAccepted)
		return
	}
	rw.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(rw).Encode(map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": result})
}

// proxy is one session's, and asks for its password.
type proxy struct {
	*httptest.Server
	auth string

	mu   sync.Mutex
	went []string // the token in a plain request, and where it goes
}

func (w *world) proxy(o *outside, password string) *proxy {
	p := &proxy{auth: "me:" + password}
	p.Server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.went = append(p.went, r.Header.Get("Token")+" "+r.Method+" "+r.Host)
		p.mu.Unlock()
		again := &http.Request{Header: http.Header{"Authorization": r.Header["Proxy-Authorization"]}}
		if me, given, _ := again.BasicAuth(); me+":"+given != p.auth {
			rw.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		if r.Method != http.MethodConnect {
			o.plain.ServeHTTP(rw, r)
			return
		}
		to, err := net.Dial("tcp", o.secure.Listener.Addr().String())
		if err != nil {
			rw.WriteHeader(http.StatusBadGateway)
			return
		}
		rw.WriteHeader(http.StatusOK)
		from, _, err := http.NewResponseController(rw).Hijack()
		if err != nil {
			to.Close()
			return
		}
		go func() { _, _ = io.Copy(to, from); to.Close() }()
		_, _ = io.Copy(from, to)
		from.Close()
	}))
	w.t.Cleanup(func() { p.CloseClientConnections(); p.Close() })
	w.secret["the proxy with "+password[:3]] = password
	return p
}

func (p *proxy) seen() []string { p.mu.Lock(); defer p.mu.Unlock(); return slices.Clone(p.went) }

func (p *proxy) url() string { return strings.Replace(p.URL, "http://", "http://"+p.auth+"@", 1) }

// goes gives a session the way that these variables ask for, and its bus's address.
func goes(addr string, vars map[string]string) func(*claude) {
	return func(c *claude) {
		c.more = map[string]string{"AGENT_BUS_ADDR": addr}
		if text := egress.From(func(name string) string { return vars[name] }, "/").Text(); text != "" {
			c.more["AGENT_BUS_ROUTE"] = text
		}
	}
}

func (c *claude) greets() {
	c.w.t.Helper()
	c.answer(c.hello())
	io.WriteString(c.in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")
}

// Three sessions in one background process: one through a proxy, one through another
// one to a bus and a card with certificates of their own, one with neither.
func TestOneSessionsWayOutIsNoOtherSessions(t *testing.T) {
	w := newWorld(t)
	o := w.outside()
	for _, r := range []protocol.Record{
		{Kind: protocol.KindService, Name: "svc@h", Proto: "mcp", Addr: "http://service.example/mcp"},
		{Kind: protocol.KindResource, Name: "doc@h", Resource: &protocol.Resource{URI: "http://service.example/doc", Source: "svc@h"}},
	} {
		r.Owner, r.Allow, r.Maintainers = "alice@h", []string{"*"}, []string{"#one@h", "#two@h"} // who may read its Secret
		_, err := w.owner.Register(t.Context(), r, true)
		check(t, err)
	}
	a, b := w.proxy(o, "aaa-hunter2-of-one"), w.proxy(o, "bbb-hunter2-of-two")
	one := w.session("#one@h", goes("http://bus.example", map[string]string{"HTTP_PROXY": a.url()}))
	one.greets()
	pid, _ := w.backend()
	two := w.session("#two@h", goes("https://example.com", map[string]string{"HTTPS_PROXY": b.url(), "SSL_CERT_FILE": o.ca}))
	two.greets()
	none := w.session("#new@h", goes("https://"+o.secure.Listener.Addr().String(), nil))
	none.hello()

	for _, c := range []*claude{one, two} {
		c.tool("#peer@h", "ab_ls", map[string]any{"all": true})
		w.send(c.name, "a word for "+c.name)
		c.sees("a word for " + c.name)
	}
	if got := one.answer(one.request("resources/read", map[string]string{"uri": "http://service.example/doc"})); !strings.Contains(got.raw, "from the Service") {
		t.Errorf("the Service through the proxy: %s", got.raw)
	}
	if got := two.answer(two.request("resources/read", map[string]string{"uri": "https://example.com/two"})); !strings.Contains(got.raw, "the card of two") {
		t.Errorf("the card through the proxy: %s", got.raw)
	}
	// Two has no proxy for http, and one's is not lent to it.
	if got := two.answer(two.request("resources/read", map[string]string{"uri": "http://service.example/doc"})); strings.Contains(got.raw, "from the Service") {
		t.Errorf("two reached one's Service: %s", got.raw)
	}
	until(t, "the third is refused for the certificate", func() bool {
		log, _ := os.ReadFile(w.place.Log())
		return strings.Contains(string(log), "unknown authority")
	})
	if now, _ := w.backend(); now != pid {
		t.Errorf("not one process: %d and %d", pid, now)
	}
	for _, went := range a.seen() {
		if token, _, _ := strings.Cut(went, " "); token != "" && token != w.secret["#one@h"] || strings.Contains(went, "example.com") {
			t.Error("one's proxy had a request of another session")
		}
	}
	for _, went := range b.seen() {
		if went != " CONNECT example.com:443" {
			t.Error("two's proxy had something else than its own")
		}
	}
	if len(a.seen()) == 0 || len(b.seen()) == 0 {
		t.Error("a proxy was not used")
	}
}

// Whatever the variables say, and also for a Service.
func TestABusOnThisMachineIsReachedWithoutTheProxy(t *testing.T) {
	w := newWorld(t)
	o := w.outside()
	here := httptest.NewServer(o.plain)
	t.Cleanup(here.Close)
	svc := httptest.NewServer(http.HandlerFunc(service))
	t.Cleanup(svc.Close)
	for _, r := range []protocol.Record{
		{Kind: protocol.KindService, Name: "svc@h", Proto: "mcp", Addr: strings.Replace(svc.URL, "127.0.0.1", "localhost", 1)},
		{Kind: protocol.KindResource, Name: "doc@h", Resource: &protocol.Resource{URI: "http://service.example/doc", Source: "svc@h"}},
	} {
		r.Owner, r.Allow, r.Maintainers = "alice@h", []string{"*"}, []string{"#one@h", "#two@h"} // who may read its Secret
		_, err := w.owner.Register(t.Context(), r, true)
		check(t, err)
	}
	p := w.proxy(o, "ccc-hunter2")
	all := map[string]string{"NO_PROXY": "", "SSL_CERT_FILE": o.ca}
	for _, name := range []string{"ALL_PROXY", "HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		all[name] = p.url()
	}
	for name, addr := range map[string]string{"#one@h": here.URL, "#two@h": "https://" + o.secure.Listener.Addr().String()} {
		c := w.session(name, goes(addr, all))
		c.greets()
		c.tool("#peer@h", "ab_ls", map[string]any{"all": true})
		if got := c.answer(c.request("resources/read", map[string]string{"uri": "http://service.example/doc"})); !strings.Contains(got.raw, "from the Service") {
			t.Errorf("%s: the Service here: %s", name, got.raw)
		}
	}
	if went := p.seen(); len(went) != 0 {
		t.Errorf("the proxy had %d requests", len(went))
	}
}

// The ways a proxy fails: none shows the password, to the session or in the log.
func TestAFailingProxyDoesNotShowItsPassword(t *testing.T) {
	w := newWorld(t)
	o := w.outside()
	const password = "ddd-hunter2"
	p := w.proxy(o, password)
	p.auth = "me:another"
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	dead.Close()
	for _, x := range []struct{ name, bus, proxy, says string }{
		{"#one@h", "https://example.com", "http://me:" + password + "@" + p.Listener.Addr().String(), "Proxy Authentication Required"},
		{"#two@h", "http://bus.example", "http://me:" + password + "@" + dead.Addr().String(), "refused"},
		{"#new@h", "http://bus.example", "socks5://me:" + password + "@x:1", "HTTP_PROXY names a SOCKS proxy"},
		{"#peer@h", "http://bus.example", "http://me:" + password + " x@[", "HTTP_PROXY is not the address"},
	} {
		c := w.session(x.name, goes(x.bus, map[string]string{"HTTP_PROXY": x.proxy, "HTTPS_PROXY": x.proxy}))
		c.hello()
		until(t, x.says, func() bool {
			log, _ := os.ReadFile(w.place.Log())
			return strings.Contains(string(log), x.says)
		})
	}
}

// The same for a card and a Service, whose errors the session itself reads.
func TestAFailedReadThroughAProxyDoesNotShowItsPassword(t *testing.T) {
	w := newWorld(t)
	o := w.outside()
	for _, r := range []protocol.Record{
		{Kind: protocol.KindService, Name: "svc@h", Proto: "mcp", Addr: "http://service.example/mcp"},
		{Kind: protocol.KindResource, Name: "doc@h", Resource: &protocol.Resource{URI: "http://service.example/doc", Source: "svc@h"}},
		{Kind: protocol.KindResource, Name: "secure@h", Resource: &protocol.Resource{URI: "https://example.com/two"}},
	} {
		r.Owner, r.Allow, r.Maintainers = "alice@h", []string{"*"}, []string{"#one@h", "#two@h", "#new@h"}
		_, err := w.owner.Register(t.Context(), r, true)
		check(t, err)
	}
	const password = "eee-hunter2"
	p := w.proxy(o, password)
	p.auth = "me:another"
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	dead.Close()
	for name, address := range map[string]string{
		"#one@h": "http://me:" + password + "@" + p.Listener.Addr().String(),
		"#two@h": "http://me:" + password + "@" + dead.Addr().String(),
		"#new@h": "http://me:" + password + " x@[",
	} {
		c := w.session(name, goes(w.addr, map[string]string{"ALL_PROXY": address}))
		c.greets()
		c.tool("#peer@h", "ab_ls", map[string]any{"all": true})
		for _, uri := range []string{"http://service.example/doc", "https://example.com/two"} {
			if got := c.answer(c.request("resources/read", map[string]string{"uri": uri})); !strings.Contains(got.raw, `"error"`) && !strings.Contains(got.raw, "407") {
				t.Errorf("%s reads %s: %s", name, uri, got.raw)
			}
		}
	}
	shown, err := exec.Command("ps", "-axww", "-o", "command").Output()
	check(t, err)
	if !strings.Contains(string(shown), w.place.Dir) {
		t.Error("ps does not show the connectors")
	}
	w.clean("ps", string(shown)) // the answers and the log are looked through at the end
}

// A certificate file that cannot be read is told of for https, and nothing else.
func TestAnUnreadableCertificateFileIsOnlyForHttps(t *testing.T) {
	w := newWorld(t)
	o := w.outside()
	svc := httptest.NewServer(http.HandlerFunc(service))
	t.Cleanup(svc.Close)
	for _, r := range []protocol.Record{
		{Kind: protocol.KindService, Name: "svc@h", Proto: "mcp", Addr: svc.URL},
		{Kind: protocol.KindResource, Name: "doc@h", Resource: &protocol.Resource{URI: "http://service.example/doc", Source: "svc@h"}},
		{Kind: protocol.KindResource, Name: "secure@h", Resource: &protocol.Resource{URI: o.secure.URL + "/two"}},
	} {
		r.Owner, r.Allow, r.Maintainers = "alice@h", []string{"*"}, []string{"#one@h"}
		_, err := w.owner.Register(t.Context(), r, true)
		check(t, err)
	}
	c := w.session("#one@h", goes(w.addr, map[string]string{"SSL_CERT_FILE": "/none.pem"}))
	c.greets()
	if got := c.answer(c.request("resources/read", map[string]string{"uri": "http://service.example/doc"})); !strings.Contains(got.raw, "from the Service") {
		t.Errorf("over http: %s", got.raw)
	}
	if got := c.answer(c.request("resources/read", map[string]string{"uri": o.secure.URL + "/two"})); !strings.Contains(got.raw, "SSL_CERT_FILE") {
		t.Errorf("over https: %s", got.raw)
	}
}

// What a proxy's address says may be in any message.
func TestAMessageWithWordsOfTheProxyKeepsItsState(t *testing.T) {
	w := newWorld(t)
	c := w.session("#one@h", goes(w.addr, map[string]string{"HTTP_PROXY": "http://somebody:elsewhere@p.example:1"}))
	c.greets()
	w.send("#one@h", "somebody works elsewhere by http://somebody:elsewhere@p.example:1")
	c.sees("somebody works elsewhere")
	if log, _ := os.ReadFile(w.place.Log()); strings.Contains(string(log), "without its state") {
		t.Errorf("%s", log)
	}
}
