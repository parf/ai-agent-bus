package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

func sendAsk(t *testing.T, b *core.Bus, ask string) {
	t.Helper()
	if _, err := b.Send(protocol.Envelope{From: "owner@h", To: "#fixture@h", Ask: ask}); err != nil {
		t.Fatal(err)
	}
}

func queuedFor(b *core.Bus, name string) int {
	rec, _ := b.Lookup("owner@h", name)
	return rec.Queued
}

// askAnswer sends an ask and waits for the one reply, ignoring receipts.
func askAnswer(t *testing.T, b *core.Bus, ask string) string {
	t.Helper()
	sendAsk(t, b, ask)
	return configurationReply(t, b).Body
}

// An entry that is refused or unconfigured and has a token answers status and
// the help asks, and takes no ordinary message: the queue keeps it.
func TestReaderlessEntryAnswersAsksAndLeavesOrdinaryMessagesQueued(t *testing.T) {
	r, b, _ := configurationFixture(t, "itself", "printf 'missing token' >&2\nexit 78\n")
	awaitConfigurationState(t, r, "unconfigured")
	if _, err := b.Send(protocol.Envelope{From: "owner@h", To: "#fixture@h", Body: "work"}); err != nil {
		t.Fatal(err)
	}
	// A self-serving agent's stderr is never quoted to its askers (J227).
	if got := askAnswer(t, b, protocol.AskStatus); got != "failed: unconfigured; see the runner journal" {
		t.Fatalf("status of an unconfigured entry: %q", got)
	}
	if got := askAnswer(t, b, protocol.AskHelp); !strings.Contains(got, "Test agent") {
		t.Fatalf("help from the manifest: %q", got)
	}
	if got := askAnswer(t, b, protocol.AskMCP); got != `{"tools":[]}` {
		t.Fatalf("mcp: %q", got)
	}
	if n := queuedFor(b, "#fixture@h"); n != 1 {
		t.Fatalf("the ordinary message must stay queued, %d queued", n)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	e, err := b.ConsumeAs(ctx, "owner@h", "#fixture@h", "", "", false, false)
	if err != nil || e.Body != "work" || e.Ask != "" {
		t.Fatalf("the queue keeps the ordinary message for its reader: %+v %v", e, err)
	}
}

func TestReaderlessEntryAnswersNoAnswer(t *testing.T) {
	r, b, _ := configurationFixture(t, "itself", "exit 78\n")
	awaitConfigurationState(t, r, "unconfigured")
	if _, err := b.Send(protocol.Envelope{From: "owner@h", To: "#fixture@h", Ask: protocol.AskMCP, Re: "earlier"}); err != nil {
		t.Fatal(err)
	}
	asked, err := b.Send(protocol.Envelope{From: "owner@h", To: "#fixture@h", Ask: protocol.AskMCP})
	if err != nil {
		t.Fatal(err)
	}
	if got := configurationReply(t, b); got.Re != asked.ID {
		t.Fatalf("the first reply is about %q, want %q", got.Re, asked.ID)
	}
}

func TestReaderlessNativeHelpOnlyRendersPackageDescription(t *testing.T) {
	r, b, script := configurationFixture(t, "itself", "printf 'missing settings' >&2\nexit 78\n")
	writeFile(t, filepath.Join(filepath.Dir(script), "agent.json"), string(mustJSON(map[string]any{
		"command": "/bin/sh " + script, "serves": "itself", "processes": 1,
		"description": "Native fixture description", "help": "native", "asks": []string{},
		"methods": map[string]any{"scoped": map[string]string{"help": "runtime-scoped-method"}},
	})))
	r.reload()
	awaitConfigurationState(t, r, "unconfigured")
	if got := askAnswer(t, b, protocol.AskHelp); !strings.Contains(got, "Native fixture description") || strings.Contains(got, "runtime-scoped-method") {
		t.Fatalf("readerless native help = %q; want the description and no runtime-scoped methods", got)
	}
	if got := askAnswer(t, b, protocol.AskHelpJSON); got != "unsupported: help-json" {
		t.Fatalf("readerless native help-only answered an extra ask: %q", got)
	}
}

// A package whose manifest cannot be read has no declared capabilities.
func TestReaderlessEntryWithABadManifestRefusesAsks(t *testing.T) {
	r, b, script := configurationFixture(t, "itself", "exit 0\n")
	marker := filepath.Join(filepath.Dir(script), "ran")
	if err := os.WriteFile(script, []byte("touch "+marker+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(script), "agent.json"), []byte(`{"description":`), 0600); err != nil {
		t.Fatal(err)
	}
	r.reload()
	end := time.Now().Add(3 * time.Second)
	for time.Now().Before(end) {
		if st := r.status(); len(st.Agents) == 1 && st.Agents[0].State == "refused" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := askAnswer(t, b, protocol.AskStatus); got != "unsupported: status" {
		t.Fatalf("status: %q", got)
	}
	if got := askAnswer(t, b, protocol.AskHelp); got != "unsupported: help" {
		t.Fatalf("help of an unreadable manifest: %q", got)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("an ask ran the script")
	}
}

// The runner's asks-only reader is an outstanding consume request, so a listing counts it in
// readers, even though it takes no ordinary message.
func TestAsksOnlyReaderCountsInReaders(t *testing.T) {
	r, b, _ := configurationFixture(t, "itself", "printf 'missing token' >&2\nexit 78\n")
	awaitConfigurationState(t, r, "unconfigured")
	deadline := time.Now().Add(5 * time.Second)
	for {
		rec, _ := b.Lookup("owner@h", "#fixture@h")
		if rec.Readers != nil && *rec.Readers == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the asks-only reader never showed in readers: %+v", rec)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A kept agent with no process answers status until its process starts; then
// the runner's reader is gone and the ask reaches the process.
func TestKeeperAnswersAsksOnlyUntilItsProcessRuns(t *testing.T) {
	r, b, script := configurationFixture(t, "itself", "exit 3\n")
	// The asks reader attaches a moment after the entry exists, and under load later than a fixed wait:
	// ask again whenever a second passes without a reply, and read until the deadline.
	var got string
	sendAsk(t, b, protocol.AskStatus)
	deadline := time.Now().Add(8 * time.Second)
	for !strings.HasPrefix(got, "failed: kept process exited") && time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		e, err := b.Consume(ctx, "owner@h", "", "", false, false)
		cancel()
		if err != nil {
			sendAsk(t, b, protocol.AskStatus)
			continue
		}
		if e.Receipt != "" {
			continue
		}
		if got = e.Body; !strings.HasPrefix(got, "failed: kept process exited") {
			sendAsk(t, b, protocol.AskStatus)
		}
	}
	if !strings.HasPrefix(got, "failed: kept process exited") {
		t.Fatalf("a keeper whose process is not running answers status: %q", got)
	}
	// An ordinary message waits through the handover and is the process's first.
	if _, err := b.Send(protocol.Envelope{From: "owner@h", To: "#fixture@h", Body: "work"}); err != nil {
		t.Fatal(err)
	}
	// Now a process that stays: the runner's reader goes, whatever the process reads.
	if err := os.WriteFile(script, []byte("sleep 30\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r.reload()
	end := time.Now().Add(5 * time.Second)
	for {
		r.mu.Lock()
		running, readers := 0, len(r.askers)
		if s := r.served["#fixture@h"]; s != nil && s.kept != nil {
			running, _ = s.kept.snapshot()
		}
		r.mu.Unlock()
		if running > 0 && readers == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the process runs (%d) and the runner's asks-only readers (%d) must be gone", running, readers)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The process is the reader: the test plays it with the agent's own token and answers.
	process, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	taken := make(chan protocol.Envelope, 2)
	go func() {
		for i := 0; i < 2; i++ {
			e, _ := b.ConsumeAs(process, "#fixture@h", "#fixture@h", "", "", false, false)
			taken <- e
		}
	}()
	time.Sleep(100 * time.Millisecond)
	sendAsk(t, b, protocol.AskStatus)
	for _, want := range []func(protocol.Envelope) bool{
		func(e protocol.Envelope) bool { return e.Body == "work" && e.Ask == "" },
		func(e protocol.Envelope) bool { return e.Ask == protocol.AskStatus },
	} {
		select {
		case e := <-taken:
			if !want(e) {
				t.Fatalf("the process takes the ordinary message first, then the ask: %+v", e)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("the process did not get what the runner's reader left it")
		}
	}
}

// The runner's asks-only read and the agent's own unfiltered reader wait on one
// inbox together: an ordinary message goes to the unfiltered reader.
func TestAsksOnlyReaderAndOrdinaryReaderCoexist(t *testing.T) {
	r, b, _ := configurationFixture(t, "itself", "exit 78\n")
	awaitConfigurationState(t, r, "unconfigured")
	for end := time.Now().Add(3 * time.Second); b.Status().Waiting == 0 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	if b.Status().Waiting == 0 {
		t.Fatal("the runner's asks-only reader never waited")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got := make(chan protocol.Envelope, 1)
	go func() {
		e, _ := b.ConsumeAs(ctx, "#fixture@h", "#fixture@h", "", "", false, false)
		got <- e
	}()
	time.Sleep(100 * time.Millisecond)
	if _, err := b.Send(protocol.Envelope{From: "owner@h", To: "#fixture@h", Body: "work"}); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-got:
		if e.Body != "work" {
			t.Fatalf("the unfiltered reader takes the ordinary message: %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the unfiltered reader was refused or starved beside the asks-only reader")
	}
}

// secondPackage installs #second@h beside the fixture with tok as its kept
// token and manifest as its agent.json.
func secondPackage(t *testing.T, r *runner, tok, manifest string) {
	t.Helper()
	dir := filepath.Join(r.agents, "second")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.host, "agents.json"), mustJSON(map[string]any{"fixture": map[string]any{"sandbox": "off"}, "second": map[string]any{"sandbox": "off"}}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.tokenFile("#second@h"), []byte(tok), 0600); err != nil {
		t.Fatal(err)
	}
	r.reload()
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		st := r.status()
		if i := slices.IndexFunc(st.Agents, func(a agentStatus) bool { return a.Name == "#second@h" }); i >= 0 && st.Agents[i].State == "refused" {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("#second@h is not refused: %+v", st.Agents)
		}
	}
}

// unanswered says no answer reaches inbox within a reader's poll and a half.
func unanswered(t *testing.T, b *core.Bus, inbox, what string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*askPoll/2)
	defer cancel()
	for {
		e, err := b.Consume(ctx, inbox, "", "", false, false)
		if err != nil {
			return
		}
		if e.Receipt == "" {
			t.Fatalf("%s: %+v", what, e)
		}
	}
}

// A refused entry whose kept token is another record's reads no asks with it:
// the runner never answers, as that entry, what was asked of the other record.
func TestAReaderlessEntryNeverReadsWithAnotherRecordsToken(t *testing.T) {
	r, b, _, tokens := configurationFixtureTokens(t, "itself", "exit 0\n", io.Discard)
	if _, err := b.Register(protocol.Record{Name: "#other@h", Kind: protocol.KindAgent, Owner: "owner@h"}); err != nil {
		t.Fatal(err)
	}
	tok, err := tokens.Issue("#other@h")
	if err != nil {
		t.Fatal(err)
	}
	// A second package, #second@h, never registered, whose kept token is #other@h's.
	secondPackage(t, r, tok, `{"description":"Second","command":"/bin/true","serves":"itself","processes":1}`)
	if _, err := b.Send(protocol.Envelope{From: "owner@h", To: "#other@h", Ask: protocol.AskStatus}); err != nil {
		t.Fatal(err)
	}
	unanswered(t, b, "owner@h", "an ask of #other@h was answered with its token kept for #second@h")
}

// A kept-token reader checks its token in its own goroutine: a daemon slow to
// answer that check holds up no status and no other reader.
func TestAKeptTokenCheckHoldsNoLock(t *testing.T) {
	r, b, _, tokens := configurationFixtureTokens(t, "itself", "exit 0\n", io.Discard)
	if _, err := b.Register(protocol.Record{Name: "#second@h", Kind: protocol.KindAgent, Owner: "owner@h"}); err != nil {
		t.Fatal(err)
	}
	tok, err := tokens.Issue("#second@h")
	if err != nil {
		t.Fatal(err)
	}
	// A daemon whose lookups of #second@h hang while held.
	var held atomic.Bool
	release := make(chan struct{})
	real, _ := url.Parse(r.bus.base)
	proxy := httputil.NewSingleHostReverseProxy(real)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if held.Load() && req.URL.Path == "/lookup" && req.URL.Query().Get("name") == "#second@h" {
			<-release
		}
		proxy.ServeHTTP(w, req)
	}))
	// Released before the server closes: cleanups run last first.
	t.Cleanup(func() { close(release); slow.Close() })
	r.mu.Lock()
	r.bus = &client{http: slow.Client(), base: slow.URL, token: r.bus.token}
	r.mu.Unlock()
	// An unreadable manifest refuses #second@h, which still answers asks.
	secondPackage(t, r, tok, `{"description":`)
	held.Store(true)
	done := make(chan struct{})
	go func() {
		r.mu.Lock()
		r.recheckAskers()
		r.syncAskersNow()
		r.mu.Unlock()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("starting a kept-token reader waits on the daemon under the runner's lock")
	}
	if st := r.status(); len(st.Agents) != 2 {
		t.Fatalf("status: %+v", st)
	}
}

// At a reload a kept-token reader is checked again: a record transferred to
// somebody else stops being read by this runner.
func TestAReloadStopsAReaderOfATransferredRecord(t *testing.T) {
	r, b, _, tokens := configurationFixtureTokens(t, "itself", "exit 0\n", io.Discard)
	if _, err := b.Register(protocol.Record{Name: "#second@h", Kind: protocol.KindAgent, Owner: "owner@h"}); err != nil {
		t.Fatal(err)
	}
	tok, err := tokens.Issue("#second@h")
	if err != nil {
		t.Fatal(err)
	}
	secondPackage(t, r, tok, `{"description":`)
	// Read and answered while it is the runner person's: any answer says a
	// reader holds it.
	var got string
	for end := time.Now().Add(8 * time.Second); got == "" && time.Now().Before(end); {
		if _, err := b.Send(protocol.Envelope{From: "owner@h", To: "#second@h", Ask: protocol.AskStatus}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		e, err := b.Consume(ctx, "owner@h", "", "", false, false)
		cancel()
		if err == nil && e.Receipt == "" {
			got = e.Body
		}
	}
	if got == "" {
		t.Fatal("#second@h is not answered before its transfer")
	}
	if _, err := b.SetUser("owner@h", protocol.User{Name: "greeter@h"}, true); err != nil {
		t.Fatal(err)
	}
	other := "greeter@h"
	if _, err := b.Manage("owner@h", core.Management{Name: "#second@h", Owner: &other}); err != nil {
		t.Fatal(err)
	}
	r.reload()
	// Drain what the old reader may have answered before the reload.
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_, err := b.Consume(ctx, "owner@h", "", "", false, false)
		cancel()
		if err != nil {
			break
		}
	}
	if _, err := b.Send(protocol.Envelope{From: other, To: "#second@h", Ask: protocol.AskStatus}); err != nil {
		t.Fatal(err)
	}
	unanswered(t, b, other, "#second@h, transferred away, was still read by this runner")
}

// A reader ended while its check waits on the daemon ends that request too,
// and a check already ended asks the daemon nothing.
func TestACancelledKeptTokenCheckEndsItsRequest(t *testing.T) {
	r, b, _, tokens := configurationFixtureTokens(t, "itself", "exit 0\n", io.Discard)
	if _, err := b.Register(protocol.Record{Name: "#second@h", Kind: protocol.KindAgent, Owner: "owner@h"}); err != nil {
		t.Fatal(err)
	}
	tok, err := tokens.Issue("#second@h")
	if err != nil {
		t.Fatal(err)
	}
	var held atomic.Bool
	var lookups atomic.Int32
	waiting, ended := make(chan struct{}, 8), make(chan struct{}, 8)
	real, _ := url.Parse(r.bus.base)
	proxy := httputil.NewSingleHostReverseProxy(real)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/lookup" && req.URL.Query().Get("name") == "#second@h" {
			lookups.Add(1)
			if held.Load() {
				waiting <- struct{}{}
				select {
				case <-req.Context().Done():
					ended <- struct{}{}
				case <-time.After(10 * time.Second):
				}
				return
			}
		}
		proxy.ServeHTTP(w, req)
	}))
	t.Cleanup(slow.Close)
	r.mu.Lock()
	r.bus = &client{http: slow.Client(), base: slow.URL, token: r.bus.token}
	r.mu.Unlock()
	secondPackage(t, r, tok, `{"description":`)
	held.Store(true)
	r.mu.Lock()
	r.recheckAskers()
	r.syncAskersNow()
	r.mu.Unlock()
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("the reader's check never asked the daemon")
	}
	r.mu.Lock()
	r.recheckAskers()
	r.mu.Unlock()
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("an ended reader's lookup is still in flight")
	}
	// Ended before it asks: no request at all.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := lookups.Load()
	if theirs, why := r.ownRecord(ctx, r.bus.as(tok), "#second@h", "#second@h"); theirs || why == "" {
		t.Fatalf("an ended check answered: %v %q", theirs, why)
	}
	if lookups.Load() != before {
		t.Fatal("an ended check still asked the daemon")
	}
}

// A check the daemon fails to answer is asked again, further apart: the name
// gets its reader once the daemon answers, with no reload in between.
func TestAKeptTokenCheckIsAskedAgainAfterAFailure(t *testing.T) {
	// The fixture stays unconfigured: an exit would start the readers again
	// and hide whether this one asks again on its own.
	r, b, _, tokens := configurationFixtureTokens(t, "itself", "exit 78\n", io.Discard)
	if _, err := b.Register(protocol.Record{Name: "#second@h", Kind: protocol.KindAgent, Owner: "owner@h"}); err != nil {
		t.Fatal(err)
	}
	tok, err := tokens.Issue("#second@h")
	if err != nil {
		t.Fatal(err)
	}
	var failing atomic.Int32
	real, _ := url.Parse(r.bus.base)
	proxy := httputil.NewSingleHostReverseProxy(real)
	flaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/lookup" && req.URL.Query().Get("name") == "#second@h" && failing.Add(-1) >= 0 {
			http.Error(w, `{"error":"the store is busy"}`, http.StatusServiceUnavailable)
			return
		}
		proxy.ServeHTTP(w, req)
	}))
	t.Cleanup(flaky.Close)
	r.mu.Lock()
	r.bus = &client{http: flaky.Client(), base: flaky.URL, token: r.bus.token}
	r.mu.Unlock()
	secondPackage(t, r, tok, `{"description":`)
	answered := func(within time.Duration) string {
		for end := time.Now().Add(within); time.Now().Before(end); {
			if _, err := b.Send(protocol.Envelope{From: "owner@h", To: "#second@h", Ask: protocol.AskStatus}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			e, err := b.Consume(ctx, "owner@h", "", "", false, false)
			cancel()
			if err == nil && e.Receipt == "" {
				return e.Body
			}
		}
		return ""
	}
	// Its first reader has made its check: it answers.
	if answered(8*time.Second) == "" {
		t.Fatal("#second@h has no reader before the failure")
	}
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_, err := b.Consume(ctx, "owner@h", "", "", false, false)
		cancel()
		if err != nil {
			break
		}
	}
	// Started again, its next reader's first check fails.
	failing.Store(1)
	r.mu.Lock()
	r.recheckAskers()
	r.syncAskersNow()
	r.mu.Unlock()
	got := answered(10 * time.Second)
	if got == "" || failing.Load() >= 0 {
		t.Fatalf("after one failed check, #second@h has no reader: %q, %d failures left", got, failing.Load())
	}
}
