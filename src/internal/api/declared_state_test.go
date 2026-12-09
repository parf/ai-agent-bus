package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A record declared down refuses a send with 409 and retired with 410, each
// with its own reason and words, never 404 or 500; the backlog it held is
// still there when its manager brings it back
// (Plans/R1.2/records.md#down-and-retired).
func TestADeclaredStateAnswersASendInItsOwnWords(t *testing.T) {
	for _, c := range []struct {
		state, reason, words string
		code                 int
	}{
		{protocol.StatusDown, "down", "back off", 409},
		{protocol.StatusRetired, "retired", "stop sending", 410},
	} {
		t.Run(c.state, func(t *testing.T) {
			bus := core.New()
			s, token := serverFor(t, bus, "admin@h")
			call := func(who, path, body string) (int, string) {
				t.Helper()
				method := "POST"
				if body == "" {
					method = "GET"
				}
				req := httptest.NewRequest(method, path, strings.NewReader(body))
				req.Header.Set(HeaderToken, token(who))
				w := httptest.NewRecorder()
				s.Handler().ServeHTTP(w, req)
				return w.Code, w.Body.String()
			}
			for _, who := range []string{"alice@h", "bob@h", "carol@h"} {
				if _, err := bus.SetUser("admin@h", protocol.User{Name: who}, true); err != nil {
					t.Fatal(err)
				}
			}
			if code, body := call("alice@h", "/register", `{"kind":"queue","name":"jobs@h","allow":["bob@h"]}`); code != 200 {
				t.Fatalf("register: %d %s", code, body)
			}
			if code, body := call("bob@h", "/send", `{"to":"jobs@h","body":"before"}`); code != 200 {
				t.Fatalf("send: %d %s", code, body)
			}
			if code, body := call("alice@h", "/manage", `{"name":"jobs@h","status":"`+c.state+`"}`); code != 200 {
				t.Fatalf("declare %s: %d %s", c.state, code, body)
			}
			code, body := call("bob@h", "/send", `{"to":"jobs@h","body":"after"}`)
			var refusal map[string]string
			_ = json.Unmarshal([]byte(body), &refusal)
			if code != c.code || refusal["kind"] != c.reason || !strings.Contains(refusal["error"], c.words) {
				t.Fatalf("a send to a %s record: %d %s, want %d %q saying %q", c.state, code, body, c.code, c.reason, c.words)
			}
			if code, body := call("bob@h", "/may-send?name=jobs@h", ""); code != c.code || !strings.Contains(body, `"kind":"`+c.reason+`"`) {
				t.Fatalf("may-send to a %s record: %d %s", c.state, code, body)
			}
			// For another name it is a refused send, never no such name.
			if code, body := call("alice@h", "/may-send?who=bob@h&name=jobs@h", ""); code != 200 || !strings.Contains(body, `"may_send":false`) {
				t.Fatalf("may-send for bob to a %s record: %d %s", c.state, code, body)
			}
			// A stranger the ACL refuses is told that, and not the state.
			if code, body := call("carol@h", "/send", `{"to":"jobs@h","body":"x"}`); code != 403 || strings.Contains(body, c.state) {
				t.Fatalf("a stranger's send to a %s record: %d %s", c.state, code, body)
			}
			// A stranger cannot take the name.
			if code, body := call("carol@h", "/register", `{"kind":"queue","name":"jobs@h"}`); code != 412 {
				t.Fatalf("a stranger registered over a %s name: %d %s", c.state, code, body)
			}
			if code, body := call("alice@h", "/manage", `{"name":"jobs@h","status":"active"}`); code != 200 {
				t.Fatalf("bring back: %d %s", code, body)
			}
			if code, body := call("bob@h", "/consume?inbox=jobs@h&wait=0s", ""); code != 200 || !strings.Contains(body, "before") || strings.Contains(body, "after") {
				t.Fatalf("the backlog after %s: %d %s", c.state, code, body)
			}
		})
	}
}
