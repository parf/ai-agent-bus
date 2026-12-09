package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

func TestSendReadersAreInAcceptanceOnly(t *testing.T) {
	b := core.New()
	s, token := serverFor(t, b, "owner@h")
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#svc@h", Owner: "owner@h"}); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, who, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set(HeaderToken, token(who))
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w
	}
	r := httptest.NewRequest("POST", "/send", strings.NewReader(`{"to":"#svc@h","body":"hi","readers":99}`))
	r.Header.Set(HeaderToken, token("owner@h"))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "readers") {
		t.Fatalf("caller supplied count: %d %s", w.Code, w.Body)
	}
	send := request("POST", "/send", "owner@h", `{"to":"#svc@h","body":"hi"}`)
	var result protocol.SendResult
	if err := json.Unmarshal(send.Body.Bytes(), &result); err != nil || result.ID == "" || result.Readers == nil || *result.Readers != 0 {
		t.Fatalf("acceptance = %s (%v)", send.Body, err)
	}
	delivered := request("GET", "/consume?wait=0s", "#svc@h", "")
	var msg protocol.Envelope
	if err := json.Unmarshal(delivered.Body.Bytes(), &msg); err != nil || msg.ID != result.ID || strings.Contains(delivered.Body.String(), "readers") {
		t.Fatalf("queued envelope = %s (%v)", delivered.Body, err)
	}
}
