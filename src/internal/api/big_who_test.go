package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A read for someone else needs both rights: the caller's and who's.
func TestBigfileReadForAnotherNeedsBothRights(t *testing.T) {
	s, tok := bigServer(t)
	// Everyone who exists may read #open: only standing can refuse a who there.
	if _, err := s.bus.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#open@h", Owner: "alice@h", Allow: []string{"*"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.bus.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#gone@h", Owner: "alice@h"}); err != nil {
		t.Fatal(err)
	}
	down := protocol.StatusDown
	if _, err := s.bus.Manage("alice@h", core.Management{Name: "#gone@h", Status: &down}); err != nil {
		t.Fatal(err)
	}
	const data = "bytes nobody else sees"
	for _, record := range []string{"#svc@h", "#open@h"} {
		if w := bigReq(s, tok("alice@h"), "PUT", "/bigfile?"+url.Values{"record": {record}, "name": {"f"}}.Encode(), []byte(data), ""); w.Code != http.StatusOK {
			t.Fatalf("put on %s = %d %s", record, w.Code, w.Body)
		}
	}
	for _, c := range []struct {
		name, caller, who, record string
		code                      int
		kind                      string
	}{
		{"an admitted who", "alice@h", "bob@h", "#svc@h", 200, ""},
		{"the Owner as who", "bob@h", "alice@h", "#svc@h", 200, ""},
		{"the record's own Agent as who", "bob@h", "#svc@h", "#svc@h", 200, ""},
		{"who spelled otherwise", "alice@h", " BOB@h ", "#svc@h", 200, ""},
		{"who is the caller", "bob@h", "bob@h", "#svc@h", 200, ""},
		{"a stranger as who", "alice@h", "eve@h", "#svc@h", 403, "acl"},
		{"an admitted who for a stranger", "eve@h", "bob@h", "#svc@h", 403, "acl"},
		{"a stranger for itself", "eve@h", "eve@h", "#svc@h", 403, "acl"},
		{"a known who on an open record", "alice@h", "eve@h", "#open@h", 200, ""},
		{"an unknown who on an open record", "alice@h", "ghost@h", "#open@h", 403, "acl"},
		{"an inactive who on an open record", "alice@h", "#gone@h", "#open@h", 403, "acl"},
		{"an empty who", "alice@h", "", "#svc@h", 400, "malformed"},
		{"a blank who", "alice@h", " ", "#svc@h", 400, "malformed"},
		{"a malformed who", "alice@h", "a b", "#svc@h", 400, "malformed"},
		{"an unknown record", "alice@h", "bob@h", "#nobody@h", 404, "not_found"},
	} {
		w := bigReq(s, tok(c.caller), "GET", "/bigfile?"+url.Values{"record": {c.record}, "name": {"f"}, "who": {c.who}}.Encode(), nil, "")
		if w.Code != c.code {
			t.Errorf("%s = %d %s, want %d", c.name, w.Code, w.Body, c.code)
			continue
		}
		if c.code == 200 {
			if w.Body.String() != data {
				t.Errorf("%s read %q", c.name, w.Body)
			}
			continue
		}
		if !strings.Contains(w.Body.String(), `"kind":"`+c.kind+`"`) || strings.Contains(w.Body.String(), data) || w.Header().Get("X-Bigfile-Sha256") != "" {
			t.Errorf("%s = %s, headers %v", c.name, w.Body, w.Header())
		}
	}
	// An unknown who and an inactive one are the refusal of one not admitted,
	// byte for byte: no oracle on who exists.
	answer := func(who, record string) string {
		return bigReq(s, tok("alice@h"), "GET", "/bigfile?"+url.Values{"record": {record}, "name": {"f"}, "who": {who}}.Encode(), nil, "").Body.String()
	}
	if stranger := answer("eve@h", "#svc@h"); answer("ghost@h", "#svc@h") != stranger || answer("#gone@h", "#open@h") != stranger {
		t.Errorf("a refused who's answer says why: %q, %q, %q", stranger, answer("ghost@h", "#svc@h"), answer("#gone@h", "#open@h"))
	}
}

// Agents (#rag, #ai, #bedrock) rely on this: they send who on every read, and a
// daemon that does not know a key must refuse the read, not ignore the key and
// answer by the agent's own right alone.
func TestBigfileRefusesAnUnknownQueryKeyWithoutBytes(t *testing.T) {
	s, tok := bigServer(t)
	if w := bigReq(s, tok("alice@h"), "PUT", "/bigfile?record=%23svc@h&name=f", []byte("payload"), ""); w.Code != http.StatusOK {
		t.Fatalf("put = %d %s", w.Code, w.Body)
	}
	for _, path := range []string{"/bigfile?record=%23svc@h&name=f&whom=bob@h", "/bigfile/list?record=%23svc@h&who=bob@h"} {
		w := bigReq(s, tok("alice@h"), "GET", path, nil, "")
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "unknown query key") || strings.Contains(w.Body.String(), "payload") {
			t.Errorf("%s = %d %s", path, w.Code, w.Body)
		}
	}
}
