package upstream

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// S6 across two daemons on loopback TLS: a mounted record's key-value store
// is checked here and done there, on the remote record, as the
// mount's user (Plans/R1.0-Release/federation.md#one-way-first).

// remoteLog is what reached the remote's key-value and lock routes, by
// path, and what a test makes it answer instead: fault answers a path with
// a status, after the remote did it when served is set.
type remoteLog struct {
	mu     sync.Mutex
	paths  []string
	fault  map[string]int
	served bool
	delay  time.Duration
}

func (l *remoteLog) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/kv") && !strings.Contains("/lock /try-lock /extend /release /release-force", r.URL.Path) {
			h.ServeHTTP(w, r)
			return
		}
		l.mu.Lock()
		l.paths = append(l.paths, r.URL.Path)
		status, served, delay := l.fault[r.URL.Path], l.served, l.delay
		delete(l.fault, r.URL.Path)
		l.mu.Unlock()
		time.Sleep(delay)
		if status == 0 {
			h.ServeHTTP(w, r)
			return
		}
		if served {
			h.ServeHTTP(httptest.NewRecorder(), r)
		}
		w.WriteHeader(status)
	})
}

func (l *remoteLog) set(path string, status int, served bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fault == nil {
		l.fault = map[string]int{}
	}
	l.fault[path], l.served = status, served
}

func (l *remoteLog) seen() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.paths, " ")
}

// stores is a mounted pair whose mount user manages remote #mail@r, with
// this bus's own daemon answering boss, its Owner through the mount; kim,
// a Maintainer of #g:mail@r; and ann, granted its use alone.
type stores struct {
	*pair
	log    *remoteLog
	local  http.Handler
	tokens map[string]string
}

func mountedStores(t *testing.T) *stores {
	t.Helper()
	log := &remoteLog{}
	p := mountedPairWith(t, log.wrap)
	maint := protocol.MaintainerList{"mnt@r"}
	must[protocol.Record](t)(p.remote.Manage("owner@r", core.Management{Name: "#mail@r", Maintainers: &maint}))
	must[protocol.User](t)(p.local.SetUser("boss", protocol.User{Name: "kim", Status: protocol.StatusActive}, true))
	kim := protocol.MaintainerList{"kim"}
	must[protocol.Record](t)(p.local.Manage("boss", core.Management{Name: "#g:mail@r", Maintainers: &kim}))
	daemon := api.New(p.local, p.localTokens, "boss")
	t.Cleanup(daemon.Close)
	s := &stores{pair: p, log: log, local: daemon.Handler(), tokens: map[string]string{}}
	for _, who := range []string{"boss", "kim", "ann"} {
		s.tokens[who] = must[string](t)(p.localTokens.Issue(who))
	}
	s.tokens["owner@r"] = must[string](t)(p.remoteTokens.Issue("owner@r"))
	return s
}

// ask is one request to h as the holder of token, answering its status and
// its JSON answer.
func ask(t *testing.T, h http.Handler, token, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var in bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		in = *bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, &in)
	req.Header.Set(api.HeaderToken, token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// do is ask of this bus's own daemon as who.
func (s *stores) do(t *testing.T, who, method, path string, body any) (int, map[string]any) {
	t.Helper()
	return ask(t, s.local, s.tokens[who], method, path, body)
}

// noLocalValues fails when this bus's store holds any value at all: only
// mounted records' stores are used here.
func (s *stores) noLocalValues(t *testing.T, after string) {
	t.Helper()
	counts, err := s.localState.KVCounts()
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 0 {
		t.Errorf("after %s, this bus's own store holds %v", after, counts)
	}
}

const mailR = "#g:mail@r"

// Every key-value operation on #g:mail@r acts on remote #mail@r's store, as
// the mount's user, and this bus's store holds nothing.
func TestAMountedStoreIsTheRemotes(t *testing.T) {
	s := mountedStores(t)
	steps := []struct {
		name, method, path string
		body               any
		code               int
	}{
		{"set", http.MethodPost, "/kv/set", map[string]any{"record": mailR, "name": "k", "value": "v"}, 200},
		{"add on a held name", http.MethodPost, "/kv/set", map[string]any{"record": mailR, "name": "k", "value": "w", "how": "add"}, 412},
		{"set bytes", http.MethodPost, "/kv/set", map[string]any{"record": mailR, "name": "b", "value_base64": base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe, 'x'})}, 200},
		{"inc", http.MethodPost, "/kv/inc", map[string]any{"record": mailR, "name": "n", "n": 5}, 200},
		{"set json", http.MethodPost, "/kv/set", map[string]any{"record": mailR, "kind": "json", "name": "j", "value": map[string]any{"a": 1}}, 200},
		{"json ops", http.MethodPost, "/kv/json", map[string]any{"record": mailR, "name": "j", "ops": []map[string]any{{"op": "set", "key": "b", "value": 2}}}, 200},
		{"get an absent name", http.MethodGet, "/kv?record=" + url.QueryEscape(mailR) + "&name=none", nil, 404},
	}
	for _, st := range steps {
		if code, out := s.do(t, "boss", st.method, st.path, st.body); code != st.code {
			t.Errorf("%s: %d %v, want %d", st.name, code, out, st.code)
		}
		s.noLocalValues(t, st.name)
	}
	if v := must[ports.KVValue](t)(s.remote.KVGet("owner@r", "#mail@r", ports.KVString, "k")); string(v.Bytes) != "v" {
		t.Errorf("remote #mail@r's k is %q", v.Bytes)
	}
	if v := must[ports.KVValue](t)(s.remote.KVGet("owner@r", "#mail@r", ports.KVString, "b")); string(v.Bytes) != "\xff\xfex" {
		t.Errorf("remote #mail@r's b is %q", v.Bytes)
	}
	if v := must[ports.KVValue](t)(s.remote.KVGet("owner@r", "#mail@r", ports.KVJSON, "j")); string(v.Bytes) != `{"a":1,"b":2}` {
		t.Errorf("remote #mail@r's j is %s", v.Bytes)
	}
	if code, out := s.do(t, "boss", http.MethodGet, "/kv?record="+url.QueryEscape(mailR)+"&name=b", nil); code != 200 || out["value_base64"] != base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe, 'x'}) {
		t.Errorf("get b: %d %v", code, out)
	}
	if code, out := s.do(t, "boss", http.MethodGet, "/kv?record="+url.QueryEscape(mailR)+"&name=n&kind=int", nil); code != 200 || out["value"] != float64(5) {
		t.Errorf("get n: %d %v", code, out)
	}
	code, out := s.do(t, "boss", http.MethodGet, "/kv/list?record="+url.QueryEscape(mailR), nil)
	if values, _ := out["values"].(map[string]any); code != 200 || len(values["string"].([]any)) != 2 || len(values["int"].([]any)) != 1 || out["record"] != mailR {
		t.Errorf("list: %d %v", code, out)
	}
	if code, out := s.do(t, "boss", http.MethodPost, "/kv/delete", map[string]any{"record": mailR, "name": "k"}); code != 200 || out["deleted"] != true {
		t.Errorf("delete: %d %v", code, out)
	}
	if _, err := s.remote.KVGet("owner@r", "#mail@r", ports.KVString, "k"); err == nil {
		t.Error("remote #mail@r still holds k after the delete")
	}
	s.noLocalValues(t, "every operation")
}

// The local gate decides before anything is sent: a use grant opens calls,
// not the store, and a Maintainer the Owner set may use it. The remote
// refusing the mount's user is the mount's refusal, never the caller's own.
func TestAMountedStoreIsCheckedHereAndRefusedThereAsTheMounts(t *testing.T) {
	s := mountedStores(t)
	get := "/kv?record=" + url.QueryEscape(mailR) + "&name=k"
	if code, _ := s.do(t, "ann", http.MethodGet, get, nil); code != http.StatusForbidden {
		t.Errorf("ann, granted use alone: %d", code)
	}
	if got := s.log.seen(); got != "" {
		t.Errorf("the remote saw %q for a caller refused here", got)
	}
	if code, _ := s.do(t, "kim", http.MethodGet, get, nil); code != http.StatusNotFound {
		t.Errorf("kim, a Maintainer: %d, want the remote's absent name", code)
	}
	none := protocol.MaintainerList{}
	must[protocol.Record](t)(s.remote.Manage("owner@r", core.Management{Name: "#mail@r", Maintainers: &none}))
	code, out := s.do(t, "boss", http.MethodGet, get, nil)
	if text, _ := out["error"].(string); code != http.StatusBadGateway || out["kind"] != "upstream" || !strings.Contains(text, "acl") {
		t.Errorf("the remote refusing the mount's user: %d %v", code, out)
	}
}
