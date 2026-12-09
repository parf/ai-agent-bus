package main

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// The ring keeps the last logLines lines, and never more than logBytes bytes,
// starting at a whole line.
func TestLogsKeepTheLastLinesWithinTheByteCap(t *testing.T) {
	var l logRing
	for i := 0; i < logLines+50; i++ {
		fmt.Fprintf(&l, "line %d\n", i)
	}
	got := strings.Split(strings.TrimSuffix(l.text(), "\n"), "\n")
	if len(got) != logLines || got[0] != "line 50" || got[len(got)-1] != fmt.Sprintf("line %d", logLines+49) {
		t.Fatalf("kept %d lines, %q to %q; want the last %d", len(got), got[0], got[len(got)-1], logLines)
	}
	var big logRing
	long := strings.Repeat("x", 1000)
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&big, "%03d %s\n", i, long)
	}
	text := big.text()
	if len(text) > logBytes || !strings.HasSuffix(text, "099 "+long+"\n") {
		t.Fatalf("kept %d bytes ending %q; want at most %d ending with the last line", len(text), text[len(text)-10:], logBytes)
	}
	if first := text[:4]; first[3] != ' ' || strings.Count(text, "\n") != strings.Count(text, " x") {
		t.Fatalf("kept text starts mid-line: %q", text[:20])
	}
}

// What `logs` answers went through the secret masker first: a secret split
// across writes is masked too.
func TestLogsAnswerTheMaskedStderr(t *testing.T) {
	r, b, _ := configurationFixture(t, "", "printf old")
	s := &served{name: "#fixture@h", in: installed{Key: "fixture"}}
	w := r.stderrOf(s, []string{"API_KEY=sekret-value-123"})
	io.WriteString(w, "connecting with sekret-")
	io.WriteString(w, "value-123 now\n")
	w.flush()
	r.handle(protocol.Envelope{From: "owner@h", Body: "logs #fixture@h", Roles: []string{"owner"}})
	got := configurationReply(t, b).Body
	if got != `{"agent":"fixture","stderr":"connecting with *** now\n"}` {
		t.Fatalf("logs answered %q, want the masked line", got)
	}
}

// A self-serving agent fetches its own Secret, which the runner never reads
// and so cannot mask: its stderr is refused, never answered.
func TestLogsRefuseASelfServingAgent(t *testing.T) {
	r, b, _ := configurationFixture(t, "itself", "printf old")
	io.WriteString(r.logOf("fixture"), "token sekret-from-the-bus\n")
	r.handle(protocol.Envelope{From: "owner@h", Body: "logs fixture", Roles: []string{"owner"}})
	if got := configurationReply(t, b).Body; got != "error: unavailable: fixture fetches its own Secret, so its stderr can't be masked" {
		t.Fatalf("a self-serving agent's logs answered %q", got)
	}
}

// Stderr that reads like a refusal is still content: the answer's shape says which.
func TestLogsContentThatLooksLikeAnErrorIsContent(t *testing.T) {
	r, b, _ := configurationFixture(t, "", "printf old")
	io.WriteString(r.logOf("fixture"), "error: not really\n")
	r.handle(protocol.Envelope{From: "owner@h", Body: "logs fixture", Roles: []string{"owner"}})
	if got := configurationReply(t, b).Body; got != `{"agent":"fixture","stderr":"error: not really\n"}` {
		t.Fatalf("logs answered %q", got)
	}
}

// Only the runner's own Owner and Maintainers read logs: no role, or a role
// carried in through a forwarding record, is refused before any log is read.
func TestLogsAreForTheRunnersManagersOnly(t *testing.T) {
	r, b, _ := configurationFixture(t, "", "printf old")
	io.WriteString(r.logOf("fixture"), "private line\n")
	for _, e := range []protocol.Envelope{
		{From: "owner@h", Body: "logs fixture"},
		{From: "owner@h", Body: "logs fixture", Roles: []string{"owner"}, OriginalTo: "#forwarder@h"},
	} {
		r.handle(e)
		if got := configurationReply(t, b).Body; !strings.HasPrefix(got, "error:") || !strings.Contains(got, "Owner and Maintainers") || strings.Contains(got, "private line") {
			t.Fatalf("logs answered a caller who does not manage the runner: %q", got)
		}
	}
	r.handle(protocol.Envelope{From: "owner@h", Body: "logs fixture", Roles: []string{"maintainer"}})
	if got := configurationReply(t, b).Body; got != `{"agent":"fixture","stderr":"private line\n"}` {
		t.Fatalf("a maintainer got %q", got)
	}
	r.handle(protocol.Envelope{From: "owner@h", Body: "logs nobody", Roles: []string{"owner"}})
	if got := configurationReply(t, b).Body; !strings.HasPrefix(got, "error: no agent nobody") {
		t.Fatalf("an unknown agent got %q", got)
	}
}
