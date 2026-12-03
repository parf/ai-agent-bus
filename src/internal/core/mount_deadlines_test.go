package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// timed checks prefix's deadline heaps, each a heap with every node indexed
// at its place, and returns how many nodes the call heap holds, failing
// unless that is one per reply topic and remote id the mount keeps.
func timed(t *testing.T, b *Bus, prefix string) int {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	for name, h := range map[string]*deadlines{"calls": b.expiry[prefix], "leases": b.leaseExpiry[prefix]} {
		if h == nil {
			continue
		}
		if len(h.at) != len(h.d) {
			t.Errorf("the %s heap: %d nodes, %d indexed", name, len(h.d), len(h.at))
		}
		for i, d := range h.d {
			if at, ok := h.at[d.deadlineKey]; !ok || at != i {
				t.Errorf("the %s heap: node %d indexed at %d (%v)", name, i, at, ok)
			}
			if i > 0 && d.until.Before(h.d[(i-1)/2].until) {
				t.Errorf("the %s heap: node %d is due before its parent", name, i)
			}
		}
	}
	keys := map[deadlineKey]bool{}
	for k := range b.forwards[prefix] {
		keys[deadlineKey{id: k}] = true
	}
	for k := range b.spent[prefix] {
		keys[deadlineKey{id: k}] = true
	}
	for k := range b.remotes[prefix] {
		keys[deadlineKey{id: k, remote: true}] = true
	}
	n := 0
	if h := b.expiry[prefix]; h != nil {
		n = len(h.d)
	}
	if n != len(keys) {
		t.Errorf("the call heap holds %d nodes for %d reply topics and remote ids", n, len(keys))
	}
	return n
}

// A mount times each reply topic and remote id it keeps once: an answer, a
// done or an ack, and the remote using an id again, each move a key's
// deadline and never add one. So the heap is as long as the keys kept,
// never past twice max_calls, round after round as deadlines pass. Each
// call waits less than the one before, so its nodes go up the heap, and the
// reused id moves to a later deadline, so its node goes down.
func TestAMountTimesEachKeyOnce(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	const most = 4
	if _, err := b.Configure("mount/g", "boss", json.RawMessage(fmt.Sprintf(`{"max_calls":%d}`, most))); err != nil {
		t.Fatal(err)
	}
	m := up.held(t)[0]
	id := ""
	up.forward = func(_ context.Context, _ ports.Mount, _ ports.Outbound, accepted func(string) error) error {
		return accepted(id)
	}
	send := func(wait string) {
		t.Helper()
		if _, err := b.Send(call(wait)); err != nil {
			t.Fatalf("a call under id %s: %v", id, err)
		}
	}
	for round := 0; round < 3; round++ {
		id = fmt.Sprintf("a%d", round)
		send("50s")
		b.MountAnswered(m, up.said(id, "pong"))
		id = fmt.Sprintf("b%d", round)
		send("40s")
		b.MountAnswered(m, ports.Answer{Re: id, Receipt: protocol.ReceiptDone})
		id = fmt.Sprintf("c%d", round)
		send("30s")
		b.MountAnswered(m, ports.Answer{Re: id, Receipt: protocol.ReceiptAck})
		// The remote takes a longer call under the waiting call's id: both
		// end, and the id is kept to the later deadline.
		if _, err := b.Send(call("60s")); !errors.Is(err, ports.ErrOutcomeUnknown) {
			t.Fatalf("a second call under id %s: %v", id, err)
		}
		if n := timed(t, b, "g"); n == 0 || n > 2*most {
			t.Errorf("round %d: the call heap holds %d nodes, want 1 to twice max_calls %d", round, n, most)
		}
		if _, err := b.Send(call("30s")); !errors.Is(err, ErrFull) {
			t.Fatalf("round %d: a call past max_calls: %v", round, err)
		}
		b.mu.Lock()
		b.pruneForwarded("g", time.Now().Add(2*time.Minute))
		b.mu.Unlock()
		if n := timed(t, b, "g"); n != 0 {
			t.Errorf("round %d: %d nodes once every deadline passed", round, n)
		}
	}
}

// A remote lease extended again and again, by each next local holder, is
// timed by one node at its latest end.
func TestALeaseIsTimedOnce(t *testing.T) {
	b, _, _, _ := forwardBus(t)
	for i := 0; i < 5; i++ {
		if err := takeTurn(b, time.Minute); err != nil {
			t.Fatal(err)
		}
		b.GiveBack(context.Background(), "#g:mail@a", "L", func() bool { return true })
	}
	timed(t, b, "g")
	b.mu.Lock()
	defer b.mu.Unlock()
	h := b.leaseExpiry["g"]
	if h == nil || len(h.d) != 1 || len(b.leases["g"]) != 1 {
		t.Fatalf("one lease extended 5 times: %d leases, heap %+v", len(b.leases["g"]), h)
	}
	for _, l := range b.leases["g"] {
		if !h.d[0].until.Equal(l.until) {
			t.Errorf("the lease is timed to %s, want its end %s", h.d[0].until, l.until)
		}
	}
}

// kept names what the bus still keeps for prefix's mount, "" for nothing.
func kept(b *Bus, prefix string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var what []string
	for name, ok := range map[string]bool{
		"waiting calls":      b.forwards[prefix] != nil,
		"calls on their way": b.forwarding[prefix] != 0,
		"spent reply topics": b.spent[prefix] != nil,
		"remote ids":         b.remotes[prefix] != nil,
		"call deadlines":     b.expiry[prefix] != nil,
		"leases":             b.leases[prefix] != nil,
		"lease deadlines":    b.leaseExpiry[prefix] != nil,
		"a held mount":       b.held[prefix] != (ports.Mount{}),
		"a listing":          b.listed[prefix] != nil || b.mountSaid[prefix] != nil,
	} {
		if ok {
			what = append(what, name)
		}
	}
	sort.Strings(what)
	return strings.Join(what, ", ")
}

// A gone mount's ids stay spent and its lease stays, each until its
// deadline, though no call through it comes again to prune them; the
// bus's minute forgets them then, and nothing of the mount is left.
func TestAGoneMountKeepsNothingPastItsDeadlines(t *testing.T) {
	b, up, m, _ := forwardBus(t)
	if _, err := b.Send(call("30s")); err != nil {
		t.Fatal(err)
	}
	b.MountAnswered(m, up.said("1", "pong"))
	if _, err := b.Send(call("30s")); err != nil {
		t.Fatal(err)
	}
	if err := takeTurn(b, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := b.Unregister("mount/g", "boss"); err != nil {
		t.Fatal(err)
	}
	b.Tick(time.Now())
	if k := kept(b, "g"); !strings.Contains(k, "spent reply topics") || !strings.Contains(k, "leases") {
		t.Fatalf("before their deadlines a gone mount keeps %q, want its spent reply topics and its lease", k)
	}
	b.Tick(time.Now().Add(2 * time.Minute))
	if k := kept(b, "g"); k != "" {
		t.Errorf("past every deadline a gone mount keeps %s", k)
	}
	timed(t, b, "g")
}
