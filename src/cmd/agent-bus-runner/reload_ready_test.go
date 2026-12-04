package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

func TestReloadAnswerWaitsForReplacementReader(t *testing.T) {
	body := func(gated bool) string {
		setup := ""
		if gated {
			setup = `
open(os.environ['AGENT_BUS_WORK']+'/new-started','w').close()
while not os.path.exists(os.environ['AGENT_BUS_WORK']+'/attach'): time.sleep(.005)
`
		}
		return `exec python3 - <<'PY'
import os,time,urllib.request
` + setup + `
while True:
 request=urllib.request.Request(os.environ['AGENT_BUS_ADDR']+'/consume?wait=1s',headers={'X-Agent-Bus-Token':os.environ['AGENT_BUS_TOKEN']})
 with urllib.request.urlopen(request) as response: response.read()
PY
`
	}
	r, b, script := configurationFixture(t, "itself", body(false))
	until := func(ready func() bool) {
		t.Helper()
		end := time.Now().Add(2 * time.Second)
		for !ready() {
			if time.Now().After(end) {
				t.Fatal("fixture did not reach state")
			}
			time.Sleep(time.Millisecond)
		}
	}
	until(func() bool {
		record, _ := b.Lookup("owner@h", "#fixture@h")
		return record.Readers != nil && *record.Readers > 0
	})
	if err := os.WriteFile(script, []byte(body(true)), 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan protocol.Envelope, 1)
	dispatched := make(chan struct{})
	go func() {
		r.handle(protocol.Envelope{From: "owner@h", Body: "reload", Roles: []string{"owner"}})
		close(dispatched)
	}()
	select {
	case <-dispatched:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("reload blocks the control call loop")
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		e, _ := b.Consume(ctx, "owner@h", "", "", false, false)
		done <- e
	}()
	r.mu.Lock()
	work := r.served["#fixture@h"].work
	r.mu.Unlock()
	until(func() bool { _, err := os.Stat(filepath.Join(work, "new-started")); return err == nil })
	select {
	case <-done:
		t.Fatal("reload answered before the replacement reader attached")
	default:
	}
	statusDone := make(chan struct{})
	go func() { r.status(); r.reloadMu.Lock(); r.reloadMu.Unlock(); close(statusDone) }()
	select {
	case <-statusDone:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("reload readiness blocks status/control serialization")
	}
	if err := os.WriteFile(filepath.Join(work, "attach"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	var answer protocol.Envelope
	select {
	case answer = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("reload did not acknowledge attached replacement")
	}
	var status statusAnswer
	if err := json.Unmarshal([]byte(answer.Body), &status); err != nil {
		t.Fatal(err)
	}
	record, _ := b.Lookup("owner@h", "#fixture@h")
	if (record.Readers == nil || *record.Readers == 0) || status.Agents[0].State != "running" {
		t.Fatalf("replacement not ready: %+v", status)
	}
}

func TestReloadReportsStartingAtReadinessBound(t *testing.T) {
	r, _, script := configurationFixture(t, "itself", "exec sleep 5")
	if err := os.WriteFile(script, []byte("exec sleep 6"), 0600); err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	status := r.reloadStatus(context.Background(), 80*time.Millisecond)
	if elapsed := time.Since(begin); elapsed > 400*time.Millisecond {
		t.Fatalf("readiness exceeded bound: %s", elapsed)
	}
	if status.Agents[0].State != "starting" || status.Agents[0].Reason == "" {
		t.Fatalf("unattached reader reported ready: %+v", status)
	}
}

type reloadReaderBus struct {
	started time.Time
	readers map[string]int
	lookups map[string][]time.Duration
}

func (b *reloadReaderBus) RoundTrip(q *http.Request) (*http.Response, error) {
	name := q.URL.Query().Get("name")
	readers, exists := b.readers[name]
	if q.Method != http.MethodGet || q.URL.Path != "/lookup" || !exists {
		return nil, fmt.Errorf("unexpected readiness request: %s %s", q.Method, q.URL)
	}
	b.lookups[name] = append(b.lookups[name], time.Since(b.started))
	body := fmt.Sprintf(`{"readers":%d}`, readers)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func reloadReaderFixture(readers map[string]int) (*runner, *reloadReaderBus, map[string]bool) {
	bus := &reloadReaderBus{started: time.Now(), readers: readers, lookups: make(map[string][]time.Duration)}
	r := &runner{served: make(map[string]*served), retiring: make(map[string]chan struct{})}
	pending := make(map[string]bool)
	c := &client{http: &http.Client{Transport: bus}, base: "http://fixture"}
	for name := range readers {
		r.served[name] = &served{
			in:   installed{Key: name, Agent: agentFile{Serves: "itself"}},
			bus:  c,
			kept: &keeper{running: map[*exec.Cmd]keptProcess{new(exec.Cmd): {}}},
		}
		pending[name] = true
	}
	return r, bus, pending
}

func TestReloadReaderLookupsBackOffWithinDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const ready, slow = "#ready@h", "#slow@h"
		r, bus, pending := reloadReaderFixture(map[string]int{ready: 1, slow: 0})
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()

		r.waitForReaders(ctx, pending)

		if pending[ready] || !pending[slow] || len(pending) != 1 {
			t.Fatalf("pending after timeout = %v, want only %s", pending, slow)
		}
		if elapsed := time.Since(bus.started); elapsed != 15*time.Second {
			t.Fatalf("wait took %s in fake time, want 15s", elapsed)
		}
		if got := bus.lookups[ready]; !slices.Equal(got, []time.Duration{0}) {
			t.Fatalf("ready agent lookups = %v, want only the immediate probe", got)
		}

		got := bus.lookups[slow]
		initial := []time.Duration{0, 20 * time.Millisecond, 60 * time.Millisecond, 140 * time.Millisecond, 300 * time.Millisecond}
		if len(got) < len(initial) || !slices.Equal(got[:len(initial)], initial) {
			t.Fatalf("lookups did not start with backoff %v: got %v", initial, got[:min(len(got), len(initial))])
		}
		for i := len(initial); i < len(got); i++ {
			if gap := got[i] - got[i-1]; gap != 250*time.Millisecond {
				t.Fatalf("lookup gap after reaching cap = %s, want 250ms", gap)
			}
		}
		if len(got) != 63 {
			t.Fatalf("got %d lookups in 15s, want 63", len(got))
		}
	})
}

func TestReloadReaderLookupWaitsForOldKeeperToRetire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const name = "#retiring@h"
		r, bus, pending := reloadReaderFixture(map[string]int{name: 1})
		// The daemon sees a reader even while the old keeper is retiring.
		// A readiness probe must wait until the retirement is cleared.
		r.retiring[name] = make(chan struct{})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		time.AfterFunc(45*time.Millisecond, func() {
			r.mu.Lock()
			delete(r.retiring, name)
			r.mu.Unlock()
		})

		r.waitForReaders(ctx, pending)

		if len(pending) != 0 {
			t.Fatalf("replacement reader was never acknowledged: %v", pending)
		}
		if got := bus.lookups[name]; !slices.Equal(got, []time.Duration{60 * time.Millisecond}) {
			t.Fatalf("lookup did not wait for the old keeper to retire: got %v, want [60ms]", got)
		}
	})
}

func TestReloadReaderLookupStopsOnCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const name = "#pending@h"
		r, bus, pending := reloadReaderFixture(map[string]int{name: 0})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(45*time.Millisecond, cancel)

		r.waitForReaders(ctx, pending)

		if !pending[name] || time.Since(bus.started) != 45*time.Millisecond {
			t.Fatalf("cancellation returned at %s with pending %v", time.Since(bus.started), pending)
		}
		if got := bus.lookups[name]; !slices.Equal(got, []time.Duration{0, 20 * time.Millisecond}) {
			t.Fatalf("lookups on cancellation = %v, want [0s 20ms]", got)
		}
	})
}
