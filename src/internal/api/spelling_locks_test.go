package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A record in the node's own realm is one lock namespace under either
// spelling (Plans/issues/2026-12/2026-12-06.md J212): a lock taken through
// one is held through the other.
func TestALockTakenUnderOneSpellingIsHeldUnderTheOther(t *testing.T) {
	s, tok, _ := locksFixture(t)
	if err := s.bus.EstablishDaemonAgent("node.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.bus.Register(protocol.Record{Name: "jobs", Kind: protocol.KindQueue, Owner: "alice@h",
		Maintainers: protocol.MaintainerList{"@team"}}); err != nil {
		t.Fatal(err)
	}
	code, body := take(s, tok("alice@h"), "/try-lock", `{"record":"jobs@node.example","name":"deploy","ttl":"1m"}`)
	if code != http.StatusOK || !strings.Contains(body, `"record":"jobs"`) || !strings.Contains(body, `"holder":"alice@h"`) {
		t.Fatalf("take through the realm form: %d %s", code, body)
	}
	code, body = take(s, tok("bob@h"), "/try-lock", `{"record":"jobs","name":"deploy","ttl":"1m"}`)
	if code != http.StatusConflict || !strings.Contains(body, "held by alice@h") {
		t.Fatalf("the bare spelling did not see alice's hold: %d %s", code, body)
	}
}
