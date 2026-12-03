package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// H1: a mount's listing is held to its limits, each with a default its Owner
// may raise in the mount's Configuration. One over any limit is refused
// whole: nothing is created, its records show no readers, and the journal
// says so in counts, never in the remote's words.

// configureMount sets mount/g's Configuration and answers the mount held
// after it.
func configureMount(t *testing.T, b *Bus, up *fakeUpstream, cfg map[string]any) ports.Mount {
	t.Helper()
	raw, _ := json.Marshal(cfg)
	if _, err := b.Configure("mount/g", "boss", raw); err != nil {
		t.Fatal(err)
	}
	held := up.held(t)
	if len(held) != 1 {
		t.Fatalf("mount/g is not held: %+v", held)
	}
	return held[0]
}

// agents is a remote listing of n agents, #r0@a and on.
func agents(n int) []ports.Listed {
	l := make([]ports.Listed, n)
	for i := range l {
		l[i] = ports.Listed{Name: fmt.Sprintf("#r%d@a", i), Kind: protocol.KindAgent, Readers: 1}
	}
	return l
}

// mounted is every mounted record's name.
func mounted(b *Bus) []string {
	b.mu.Lock()
	defer b.unlock()
	var names []string
	for name := range b.records {
		if strings.Contains(name, ":") {
			names = append(names, name)
		}
	}
	return names
}

func TestAListingOverItsRowLimitIsRefusedWhole(t *testing.T) {
	b, up, _, j := listedBus(t)
	m := configureMount(t, b, up, map[string]any{MountMaxRowsKey: 2})
	b.MountListed(m, agents(2))
	if n, _ := readers(b, "boss", "#g:r0@a"); n != 1 {
		t.Fatalf("two rows under a limit of two: #g:r0@a shows %d readers", n)
	}
	b.MountListed(m, agents(3))
	if got := mounted(b); len(got) != 2 {
		t.Errorf("three rows over a limit of two created %v", got)
	}
	if n, _ := readers(b, "boss", "#g:r0@a"); n != 0 {
		t.Errorf("a refused listing still shows %d readers", n)
	}
	if !j.has("mount g's listing is refused: 3 records, over its max_rows 2") {
		t.Errorf("the refusal is not journalled: %q", j.lines)
	}
}

// A remote name over the name limit is hidden and counted, and the rest of
// its listing still shows: one oversize name never blanks the mount. No alias
// can name it, since an alias names a remote name the limit admits.
func TestARemoteNameOverTheLimitIsHiddenAlone(t *testing.T) {
	b, up, _, j := listedBus(t)
	m := configureMount(t, b, up, map[string]any{})
	long := "#" + strings.Repeat("y", 55) + "@realm.example" // 70 bytes
	b.MountListed(m, append(agents(1), ports.Listed{Name: long, Kind: protocol.KindAgent}))
	if got := mounted(b); len(got) != 1 || got[0] != "#g:r0@a" {
		t.Errorf("a listing with one name over the limit shows %v, want only #g:r0@a", got)
	}
	if !j.has("mount g hides 1 remote names over 64 characters with no alias") {
		t.Errorf("the hidden name is not counted: %q", j.lines)
	}
	if j.has("refused") || j.has("yyyy") {
		t.Errorf("the journal refuses the listing or repeats the remote's words: %q", j.lines)
	}
}

func TestAListingWithALongDescriptionIsRefusedWhole(t *testing.T) {
	b, up, _, j := listedBus(t)
	m := configureMount(t, b, up, map[string]any{MountMaxDescrKey: 8})
	b.MountListed(m, append(agents(1), ports.Listed{Name: "#ok@a", Kind: protocol.KindAgent, Descr: "sentinel-long"}))
	if got := mounted(b); len(got) != 0 {
		t.Errorf("the listing created %v", got)
	}
	if !j.has("mount g's listing is refused: 1 descriptions over its max_descr 8") {
		t.Errorf("not journalled: %q", j.lines)
	}
	if j.has("sentinel-long") {
		t.Errorf("the journal repeats the remote's words: %q", j.lines)
	}
	b.MountListed(m, append(agents(1), ports.Listed{Name: "#ok@a", Kind: protocol.KindAgent, Descr: "8 bytes."}))
	if got := mounted(b); len(got) != 2 {
		t.Errorf("a description at max_descr is refused: %v", got)
	}
}

// The record limit counts every record the mount has created, departed ones
// included: a listing that names others each time cannot grow it past it.
func TestMountedRecordsAreCappedCumulatively(t *testing.T) {
	b, up, _, j := listedBus(t)
	m := configureMount(t, b, up, map[string]any{MountMaxRecordsKey: 2})
	b.MountListed(m, agents(2))
	b.MountListed(m, []ports.Listed{{Name: "#new@a", Kind: protocol.KindAgent}})
	if got := mounted(b); len(got) != 2 {
		t.Errorf("past a limit of two, the mount has %v", got)
	}
	if !j.has("mount g's listing is refused: 2 mounted records and 1 new, over its max_records 2") {
		t.Errorf("the refusal is not journalled: %q", j.lines)
	}
	b.MountListed(m, agents(2))
	if n, _ := readers(b, "boss", "#g:r1@a"); n != 1 {
		t.Errorf("a listing of what it has is refused: #g:r1@a shows %d readers", n)
	}
}

// Unset, each limit is its default.
func TestAMountsLimitsHaveDefaults(t *testing.T) {
	b, _, m, j := listedBus(t)
	b.MountListed(m, agents(1001))
	b.MountListed(m, []ports.Listed{{Name: "#d@a", Kind: protocol.KindAgent, Descr: strings.Repeat("d", 1025)}})
	b.MountListed(m, agents(1000))
	if got := mounted(b); len(got) != 1000 {
		t.Fatalf("a listing of 1000 created %d", len(got))
	}
	b.MountListed(m, []ports.Listed{{Name: "#new@a", Kind: protocol.KindAgent}})
	for _, want := range []string{
		"mount g's listing is refused: 1001 records, over its max_rows 1000",
		"mount g's listing is refused: 1 descriptions over its max_descr 1024",
		"mount g's listing is refused: 1000 mounted records and 1 new, over its max_records 1000",
	} {
		if !j.has(want) {
			t.Errorf("not journalled: %q", want)
		}
	}
}

// A limit is a positive whole number, refused at the write otherwise; the
// byte limit is the upstream's to apply.
func TestAMountLimitIsAPositiveWholeNumber(t *testing.T) {
	b, up, _, _ := listedBus(t)
	for _, key := range []string{MountMaxRowsKey, MountMaxDescrKey, MountMaxRecordsKey, MountMaxBytesKey, MountMaxCallsKey} {
		for _, bad := range []any{0, -1, 1.5, "10", nil} {
			raw, _ := json.Marshal(map[string]any{key: bad})
			if _, err := b.Configure("mount/g", "boss", raw); !errors.Is(err, ErrConfig) {
				t.Errorf("%s %v: %v, want refused", key, bad, err)
			}
		}
	}
	if m := configureMount(t, b, up, map[string]any{MountMaxBytesKey: 4096}); m.MaxBytes != 4096 {
		t.Errorf("max_listing_bytes 4096 holds %d", m.MaxBytes)
	}
}

// QA2: each listing journals how many records it created, once.
func TestAListingJournalsHowManyRecordsItCreated(t *testing.T) {
	b, _, m, j := listedBus(t)
	b.MountListed(m, agents(2))
	b.MountListed(m, agents(2))
	b.MountListed(m, agents(3))
	n := 0
	for _, line := range j.lines {
		if strings.Contains(line, "mount g created 2 mounted records") {
			n++
		}
	}
	if n != 1 || !j.has("mount g created 1 mounted records") {
		t.Errorf("creations journalled %d times, or the third listing's not at all: %q", n, j.lines)
	}
}

// H3: an alias's local name is reserved for it. A remote name that would be
// shown there natively is refused in every listing, whether or not the
// alias's own source is listed beside it, so the record there only ever
// shows the alias's source. Two aliases for one name are refused when
// written, and a listing that names one remote record twice is refused whole.
func TestAnAliasReservesItsLocalName(t *testing.T) {
	b, up, _, j := listedBus(t)
	m := configureMount(t, b, up, map[string]any{MountAliasesKey: map[string]string{"#other@a": "#g:mail@a"}})
	b.MountListed(m, []ports.Listed{{Name: "#mail@a", Kind: protocol.KindAgent}})
	if got := mounted(b); len(got) != 0 {
		t.Fatalf("the native name took the alias's local name: %v", got)
	}
	if !j.has("mount g refuses 1 remote names its aliases reserve") {
		t.Errorf("the refusal is not journalled: %q", j.lines)
	}
	b.MountListed(m, []ports.Listed{{Name: "#other@a", Kind: protocol.KindAgent}})
	if got := mounted(b); len(got) != 1 || got[0] != "#g:mail@a" {
		t.Errorf("the alias's source is not shown at #g:mail@a: %v", got)
	}
	b.MountListed(m, []ports.Listed{{Name: "#x@a", Kind: protocol.KindAgent}, {Name: "#x@a", Kind: protocol.KindAgent}})
	if !j.has("mount g's listing is refused: 2 remote records would share local names") {
		t.Errorf("a name listed twice is not refused: %q", j.lines)
	}
	raw, _ := json.Marshal(map[string]any{MountAliasesKey: map[string]string{"#x@a": "#g:cs1", "#y@a": "#g:cs1"}})
	if _, err := b.Configure("mount/g", "boss", raw); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("two aliases for one local name: %v, want refused", err)
	}
}

// L1: a key written twice in a mount's Configuration, an alias or a limit,
// is refused when written, never resolved by whichever came last.
func TestAMountKeyWrittenTwiceIsRefused(t *testing.T) {
	b, _, _, _ := listedBus(t)
	for _, raw := range []string{
		`{"aliases":{"#x@a":"#g:x1","#x@a":"#g:x2"}}`,
		`{"max_rows":5,"max_rows":2000}`,
		`{"":1,"":2}`,
	} {
		if _, err := b.Configure("mount/g", "boss", json.RawMessage(raw)); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "twice") {
			t.Errorf("%s: %v, want refused", raw, err)
		}
	}
	if _, err := b.Configure("mount/g", "boss", json.RawMessage(`{"aliases":{"#x@a":"#g:x1","#y@a":"#g:y1"},"max_rows":5}`)); err != nil {
		t.Errorf("distinct keys are refused: %v", err)
	}
}
