package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

func TestInboxSelectionIsIndependentOfMessageFilters(t *testing.T) {
	c := refusalFixture(t)
	for _, record := range []protocol.Record{
		{Kind: protocol.KindAgent, Name: "#reader@h", Owner: "admin@h", Allow: []string{"admin@h"}},
		{Name: "jobs@h", Owner: "admin@h", Kind: protocol.KindQueue, Allow: []string{"#reader@h", "admin@h"}},
		{Name: "filter@h", Owner: "admin@h", Kind: protocol.KindQueue, Allow: []string{"#reader@h", "admin@h"}},
		{Kind: protocol.KindAgent, Name: "#secret@h", Owner: "admin@h", Allow: []string{"#reader@h"}},
		{Kind: protocol.KindQueue, Name: "private-jobs@h", Owner: "admin@h"},
	} {
		if _, err := c.bus.Register(record); err != nil {
			t.Fatal(err)
		}
	}
	reader := c.as("#reader@h")
	get := func(path string, want int, text string) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set(HeaderToken, reader)
		w := httptest.NewRecorder()
		c.srv.ServeHTTP(w, r)
		body := w.Body.String()
		if w.Code != want || text != "" && !strings.Contains(body, text) {
			t.Fatalf("%s: %d %s, want %d containing %q", path, w.Code, body, want, text)
		}
		return body
	}
	send := func(to, body, topic, tag string) {
		t.Helper()
		if _, err := c.bus.Send(protocol.Envelope{From: "admin@h", To: to, Body: body, Topic: topic, Tag: tag}); err != nil {
			t.Fatal(err)
		}
	}

	send("#reader@h", "default own inbox", "ordinary", "")
	// A wait that is no duration is refused and takes nothing.
	get("/consume?wait=5", http.StatusBadRequest, "a wait is a duration")
	get("/consume?wait=-1s", http.StatusBadRequest, "a wait is a duration")
	get("/consume?wait=0s", http.StatusOK, "default own inbox")
	get("/consume?inbox=&wait=0s", http.StatusBadRequest, "")

	// The filter is deliberately a registered channel's full name. It still
	// filters the caller's inbox and never selects that channel's queue.
	send("#reader@h", "distractor in own inbox", "other", "")
	send("#reader@h", "filtered from own inbox", "filter@h", "")
	send("filter@h", "held in the channel inbox", "different", "")
	get("/consume?topic=filter@h&wait=0s", http.StatusOK, "filtered from own inbox")
	get("/consume?inbox=filter@h&wait=0s", http.StatusOK, "held in the channel inbox")

	send("jobs@h", "unfiltered explicit inbox", "work", "one")
	get("/consume?inbox=jobs@h&wait=0s", http.StatusOK, "unfiltered explicit inbox")
	send("jobs@h", "distractor in selected inbox", "other", "result")
	send("jobs@h", "filtered explicit inbox", "MyTopic", "result")
	get("/consume?inbox=jobs@h&topic=MyTopic&tag=result&wait=0s", http.StatusOK, "filtered explicit inbox")

	// An address-shaped filter that matches nothing is an empty wait, not the
	// retired overload's "no such topic" diagnostic.
	get("/consume?topic=missing@h&wait=1ms", http.StatusNoContent, "")

	for _, tc := range []struct{ inbox, message string }{
		{"%23secret@h", "only the Agent, its Owner or its Maintainers may consume its inbox"},
		{"private-jobs@h", "not on that record's allow list"},
	} {
		body := get("/consume?inbox="+tc.inbox+"&wait=0s", http.StatusForbidden, tc.message)
		if !strings.Contains(body, `"kind":"acl"`) {
			t.Fatalf("%s: want ACL refusal, got %s", tc.inbox, body)
		}
	}
	secret, err := c.bus.Activity("admin@h", "#secret@h")
	if err != nil || len(secret) != 144 || secret[143].Refused != 1 {
		t.Fatalf("selected inbox did not receive its refusal: %+v, %v", secret, err)
	}
	readerActivity, err := c.bus.Activity("admin@h", "#reader@h")
	if err != nil || len(readerActivity) != 144 || readerActivity[143].Refused != 0 {
		t.Fatalf("caller inbox was charged for target refusal: %+v, %v", readerActivity, err)
	}
	get("/consume?inbox=missing@h&wait=0s", http.StatusNotFound, "")
}
