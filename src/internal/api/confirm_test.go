package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// `confirm` goes with an unfiltered read that does not share, and is refused by
// name on any other; `take=none` confirms and takes nothing; a message handed
// out again carries the header (docs/04-messaging.md#confirmed-hand-over).
func TestConsumeConfirm(t *testing.T) {
	c := refusalFixture(t)
	if _, err := c.bus.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#svc@h", Owner: "admin@h", Allow: []string{"admin@h"}}); err != nil {
		t.Fatal(err)
	}
	token := c.as("#svc@h")
	get := func(path string) (int, string, http.Header) {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set(HeaderToken, token)
		w := httptest.NewRecorder()
		c.srv.ServeHTTP(w, r)
		return w.Code, w.Body.String(), w.Header()
	}
	for _, bad := range []string{"&topic=t", "&tag=g", "&share=1", "&asks=only", "&original_to=%23svc@h", "&take=all", "&take=none&topic=t"} {
		if code, body, _ := get("/consume?wait=0s&confirm=" + bad); code != http.StatusBadRequest || !strings.Contains(body, "confirm") && !strings.Contains(body, "take") {
			t.Errorf("confirm with %s: %d %s, want a 400 naming it", bad, code, body)
		}
	}
	for _, bad := range []string{"&topic=t", "&tag=g", "&share=1", "&asks=only", "&original_to=%23svc@h"} {
		if code, body, _ := get("/consume?wait=0s&take=none" + bad); code != http.StatusBadRequest || !strings.Contains(body, "take") {
			t.Errorf("take=none with %s: %d %s, want a 400 naming it", bad, code, body)
		}
	}
	if code, body, _ := get("/consume?wait=0s&take=none"); code != http.StatusNoContent {
		t.Errorf("take=none on an empty inbox: %d %s", code, body)
	}
	if _, err := c.bus.Send(protocol.Envelope{From: "admin@h", To: "#svc@h", Body: "one"}); err != nil {
		t.Fatal(err)
	}
	if code, body, _ := get("/consume?wait=0s&take=none"); code != http.StatusOK || strings.TrimSpace(body) != `{"queued":1}` {
		t.Errorf("take=none with a message queued: %d %s", code, body)
	}
	var got protocol.Envelope
	code, body, h := get("/consume?wait=0s&confirm=")
	if code != http.StatusOK || json.Unmarshal([]byte(body), &got) != nil || got.Body != "one" || h.Get(AgainHeader) != "" {
		t.Fatalf("first read: %d %s %v", code, body, h)
	}
	if code, body, h := get("/consume?wait=0s&confirm="); code != http.StatusOK || h.Get(AgainHeader) != "1" {
		t.Fatalf("a read that names nothing: %d %s %v", code, body, h)
	}
	if code, body, _ := get("/consume?wait=0s&take=none&confirm=" + got.ID); code != http.StatusNoContent {
		t.Fatalf("take=none: %d %s", code, body)
	}
	if code, body, _ := get("/consume?wait=0s&confirm="); code != http.StatusNoContent {
		t.Fatalf("after the confirm: %d %s", code, body)
	}
}
