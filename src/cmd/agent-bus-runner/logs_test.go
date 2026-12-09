package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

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
	s := &served{name: "#fixture@h", in: installed{Key: "fixture"}, logKey: "fixture"}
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

// lockedOutput is the runner's journal, read while the agent writes to it.
type lockedOutput struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (o *lockedOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *lockedOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

// A self-serving generation's stderr reaches the journal, never the ring,
// so no later generation's `logs` can hand it out.
func TestASelfServingAgentsStderrNeverEntersTheRing(t *testing.T) {
	out := &lockedOutput{}
	r, _, _ := configurationFixtureOutput(t, "itself", "echo MARKER-SELF-SERVING >&2; sleep 5", out)
	for end := time.Now().Add(3 * time.Second); !strings.Contains(out.String(), "MARKER-SELF-SERVING"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the self-serving agent wrote nothing: %q", out.String())
		}
	}
	if got := r.logOf("fixture").text(); got != "" {
		t.Fatalf("a self-serving agent's stderr entered the ring: %q", got)
	}
}

// A serving-mode change starts the ring afresh: what was kept under one mode
// is never answered after a reload to the other.
func TestAServingModeChangeClearsTheRing(t *testing.T) {
	r, b, script := configurationFixture(t, "itself", "sleep 5")
	io.WriteString(r.logOf("fixture"), "MARKER-OLD-GENERATION\n")
	dir := filepath.Dir(script)
	if err := os.WriteFile(filepath.Join(dir, "agent.json"), mustJSON(map[string]any{"description": "Test agent", "command": "/bin/sh " + script, "asks": []string{"status", "mcp"}, "processes": 1, "deadline": "100ms"}), 0600); err != nil {
		t.Fatal(err)
	}
	r.reload()
	if r.servesItself("fixture") {
		t.Fatal("the reload kept the agent self-serving")
	}
	r.handle(protocol.Envelope{From: "owner@h", Body: "logs fixture", Roles: []string{"owner"}})
	if got := configurationReply(t, b).Body; strings.Contains(got, "MARKER-OLD-GENERATION") || !strings.HasPrefix(got, `{"agent":"fixture"`) {
		t.Fatalf("after a mode change logs answered %q", got)
	}
}

// A disabled agent's serving mode can change too, while nothing serves it:
// its ring is dropped all the same, so a later start under the other mode
// never answers the old stderr.
func TestADisabledAgentsModeChangeClearsTheRing(t *testing.T) {
	r, b, script := configurationFixture(t, "", "sleep 5")
	r.handle(protocol.Envelope{From: "owner@h", Body: "disable fixture", Roles: []string{"owner"}})
	_ = configurationReply(t, b)
	io.WriteString(r.logOf("fixture"), "MARKER-BEFORE-THE-CHANGE\n")
	dir := filepath.Dir(script)
	for _, serves := range []string{"itself", ""} {
		if err := os.WriteFile(filepath.Join(dir, "agent.json"), mustJSON(map[string]any{"description": "Test agent", "command": "/bin/sh " + script, "asks": []string{"status", "mcp"}, "serves": serves, "processes": 1, "deadline": "100ms"}), 0600); err != nil {
			t.Fatal(err)
		}
		r.reload()
		if serves == "itself" {
			r.mu.Lock()
			_, running := r.served["#fixture@h"]
			r.mu.Unlock()
			if running {
				t.Fatal("the disabled agent was served again")
			}
		}
	}
	r.handle(protocol.Envelope{From: "owner@h", Body: "logs fixture", Roles: []string{"owner"}})
	if got := configurationReply(t, b).Body; strings.Contains(got, "MARKER-BEFORE-THE-CHANGE") {
		t.Fatalf("a disabled agent's mode change kept its stderr: %q", got)
	}
}

// A reload replaces a served agent's settings while its processes start: the
// stderr writer reads only what was fixed at adoption, so -race finds nothing.
func TestStderrOfReadsNothingAReloadReplaces(t *testing.T) {
	r, _, _ := configurationFixture(t, "", "sleep 5")
	r.mu.Lock()
	s := r.served["#fixture@h"]
	r.mu.Unlock()
	if s == nil || s.logKey != "fixture" || s.servesSelf {
		t.Fatalf("the adopted agent is %+v", s)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 20; i++ {
			r.reload()
		}
	}()
	for i := 0; i < 200; i++ {
		w := r.stderrOf(s, nil)
		io.WriteString(w, "line\n")
	}
	<-done
}

// The cap holds for the text answered: invalid UTF-8 becomes U+FFFD before
// the cut, so 64 KiB of raw bytes never answers 192 KiB of text.
func TestLogsCapTheValidTextAnswered(t *testing.T) {
	r, b, _ := configurationFixture(t, "", "printf old")
	ring := r.logOf("fixture")
	// Lines of 802 raw bytes, half of them invalid: the 64 KiB kept would
	// decode to about twice that.
	for i := 0; i < 2*logBytes/802; i++ {
		ring.Write(append(bytes.Repeat([]byte{0xff, 'x'}, 400), 'y', '\n'))
	}
	r.handle(protocol.Envelope{From: "owner@h", Body: "logs fixture", Roles: []string{"owner"}})
	var got struct{ Stderr string }
	if err := json.Unmarshal([]byte(configurationReply(t, b).Body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Stderr) > logBytes || !utf8.ValidString(got.Stderr) || !strings.HasSuffix(got.Stderr, "xy\n") || !strings.HasPrefix(got.Stderr, "�x") {
		t.Fatalf("answered %d bytes of text, cap %d: starts %q", len(got.Stderr), logBytes, got.Stderr[:8])
	}
}
