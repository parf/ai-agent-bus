package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

// Against a real daemon and its #bus reader: what the runner observes of an
// agent reaches that agent's own log through the real write verb, and the
// no-wait write leaves the agent's inbox empty after the daemon has completed
// it, so nothing the runner reads on the agent's behalf is ever an answer to it.
func TestRunnerEventsReachTheAgentsLogAndLeaveItsInboxEmpty(t *testing.T) {
	b := core.New()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	server := api.New(b, tokens, "owner@h")
	t.Cleanup(server.Close)
	if err := b.EstablishDaemonAgent("node.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Register(protocol.Record{Name: "#a@h", Kind: protocol.KindAgent, Owner: "owner@h", Allow: []string{"*"}}); err != nil {
		t.Fatal(err)
	}
	stop := server.ServeDaemonAgent(context.Background())
	defer stop()
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	tok, err := tokens.Issue("#a@h")
	if err != nil {
		t.Fatal(err)
	}
	agent := &client{http: httpServer.Client(), base: httpServer.URL, token: tok}

	// The runner's real event path: its sink, its real call to #bus, the
	// agent's own client.
	r := &runner{ctx: context.Background(), say: io.Discard, name: "#runner@h", served: map[string]*served{}}
	r.events = newEventSink(r)
	r.events.start()
	s := &served{name: "#a@h", bus: agent}
	r.event(s, levelNotice, "runner started serving this agent")
	w := r.stderrOf(s, []string{"API_KEY=sekret-value-123"})
	io.WriteString(w, "connecting with sekret-value-123\n")
	r.event(s, levelAlert, "process exited unexpectedly, code 3")
	closeSink(t, r.events) // drains the queue through the real call

	// The completion fence: a write that waits, on the same single #bus reader,
	// is answered only after every earlier call has been completed.
	var accepted protocol.Envelope
	fence := protocol.Envelope{To: "#bus", Topic: "fence", Tag: "f1", Body: "write #a@h notice fence", Wait: "5s"}
	if err := agent.post("/send", fence, &accepted); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	first, ok, err := agent.consume(ctx, 5*time.Second, url.Values{"wait": {"5s"}})
	if err != nil || !ok {
		t.Fatalf("no answer to the waiting write: %v %v", ok, err)
	}
	if first.Re != accepted.ID || strings.HasPrefix(first.Body, "error:") {
		t.Fatalf("the first message in the agent's inbox is %+v, want only the answer to the fence: the runner's writes answered into it", first)
	}
	if rec, found := b.Lookup("owner@h", "#a@h"); !found || rec.Queued != 0 {
		t.Fatalf("the agent's inbox holds %d messages after the runner's writes (found %v)", rec.Queued, found)
	}

	// And the observations are in the agent's own log, masked.
	log, err := b.EventRead("owner@h", "#a@h", "")
	if err != nil {
		t.Fatal(err)
	}
	var notices, warnings, alerts []string
	for _, e := range log.Rings["notice"] {
		notices = append(notices, e.Text)
	}
	for _, e := range log.Rings["warning"] {
		warnings = append(warnings, e.Text)
	}
	for _, e := range log.Rings["alert"] {
		alerts = append(alerts, e.Text)
	}
	// Counts, so a duplicated event fails: the start notice and the fence, one
	// masked warning, one alert.
	if len(notices) != 2 || !contains(notices, "runner started serving this agent") || len(warnings) != 1 || warnings[0] != "connecting with ***" || len(alerts) != 1 || alerts[0] != "process exited unexpectedly, code 3" {
		t.Fatalf("the agent's log holds notices %v, warnings %v, alerts %v", notices, warnings, alerts)
	}
	for _, text := range warnings {
		if strings.Contains(text, "sekret") {
			t.Fatalf("a secret reached the log: %q", text)
		}
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// J227: a self-serving generation's stderr never reaches its Events nor a
// subscription forwarding them; a runner-served one's still does, masked.
// The runner never read the self-serving agent's Secret, so it could not
// have masked a value the child fetched and printed.
func TestASelfServingAgentsStderrNeverReachesEventsOrSubscriptions(t *testing.T) {
	b := core.New()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	server := api.New(b, tokens, "owner@h")
	t.Cleanup(server.Close)
	if err := b.EstablishDaemonAgent("node.example"); err != nil {
		t.Fatal(err)
	}
	for _, rec := range []protocol.Record{
		{Name: "#a@h", Kind: protocol.KindAgent, Owner: "owner@h", Allow: []string{"*"}},
		{Name: "#b@h", Kind: protocol.KindAgent, Owner: "owner@h", Allow: []string{"*"}},
		{Name: "qa@h", Kind: protocol.KindQueue, Owner: "owner@h", Allow: []string{"*"}},
		{Name: "qb@h", Kind: protocol.KindQueue, Owner: "owner@h", Allow: []string{"*"}},
	} {
		if _, err := b.Register(rec); err != nil {
			t.Fatal(err)
		}
	}
	for source, target := range map[string]string{"#a@h": "qa@h", "#b@h": "qb@h"} {
		// Stderr is written as warnings; the completion fence below is a notice.
		if _, err := b.SubAdd("owner@h", source, target, "warning", ""); err != nil {
			t.Fatal(err)
		}
	}
	stop := server.ServeDaemonAgent(context.Background())
	defer stop()
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	clientOf := func(name string) *client {
		tok, err := tokens.Issue(name)
		if err != nil {
			t.Fatal(err)
		}
		return &client{http: httpServer.Client(), base: httpServer.URL, token: tok}
	}
	r := &runner{ctx: context.Background(), say: io.Discard, name: "#runner@h", served: map[string]*served{}}
	r.events = newEventSink(r)
	r.events.start()
	ca, cb := clientOf("#a@h"), clientOf("#b@h")
	runnerServed := &served{name: "#a@h", bus: ca, logKey: "a"}
	itself := &served{name: "#b@h", bus: cb, logKey: "b", servesSelf: true}
	wa := r.stderrOf(runnerServed, []string{"API_KEY=sekret-value-123"})
	io.WriteString(wa, "runner-served sekret-value-123\n")
	wb := r.stderrOf(itself, nil)
	io.WriteString(wb, "MARKER-SELF-FETCHED-SECRET\n")
	wa.flush()
	wb.flush()
	closeSink(t, r.events)
	// The completion fence, as above: on the single #bus reader, a waiting
	// write is answered only after every earlier write is completed.
	for _, c := range []*client{ca, cb} {
		var accepted protocol.Envelope
		if err := c.post("/send", protocol.Envelope{To: "#bus", Topic: "fence", Tag: "f", Body: "write " + map[*client]string{ca: "#a@h", cb: "#b@h"}[c] + " notice fence", Wait: "5s"}, &accepted); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if _, ok, err := c.consume(ctx, 5*time.Second, url.Values{"wait": {"5s"}}); err != nil || !ok {
			cancel()
			t.Fatalf("no answer to the fence: %v %v", ok, err)
		}
		cancel()
	}

	texts := func(name string) []string {
		log, err := b.EventRead("owner@h", name, "")
		if err != nil {
			return nil
		}
		var all []string
		for _, ring := range log.Rings {
			for _, e := range ring {
				all = append(all, e.Text)
			}
		}
		return all
	}
	if got := texts("#a@h"); !contains(got, "runner-served ***") {
		t.Fatalf("the runner-served agent's masked stderr is not in its Events: %v", got)
	}
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if rec, _ := b.Lookup("owner@h", "qa@h"); rec.Queued > 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the runner-served agent's subscription forwarded nothing")
		}
	}
	for _, text := range texts("#b@h") {
		if strings.Contains(text, "MARKER") {
			t.Fatalf("a self-serving agent's stderr reached its Events: %q", text)
		}
	}
	if rec, _ := b.Lookup("owner@h", "qb@h"); rec.Queued != 0 {
		t.Fatalf("a self-serving agent's subscription forwarded %d messages", rec.Queued)
	}
}

// J227: what a self-serving child prints before it exits is never quoted in
// status, neither as its last exit's reason nor as its unconfigured reason;
// status points to the runner journal instead.
func TestASelfServingAgentsStderrNeverReachesStatus(t *testing.T) {
	for _, code := range []string{"3", "78"} {
		r, _, _ := configurationFixture(t, "itself", "printf 'MARKER-BEFORE-EXIT\\n' >&2\nexit "+code+"\n")
		end := time.Now().Add(3 * time.Second)
		for {
			st := r.status()
			if len(st.Agents) == 1 && st.Agents[0].LastExit != nil {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("exit %s never recorded: %+v", code, st)
			}
			time.Sleep(5 * time.Millisecond)
		}
		raw, _ := json.Marshal(r.status())
		if strings.Contains(string(raw), "MARKER") || !strings.Contains(string(raw), "exited "+code+"; see the runner journal") {
			t.Fatalf("exit %s: status is %s", code, raw)
		}
	}
}
