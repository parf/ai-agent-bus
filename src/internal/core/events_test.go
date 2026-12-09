package core

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/store/memory"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/eventlog"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

func eventFixture(t *testing.T) *Bus {
	t.Helper()
	b := ownerFixture(t)
	known(t, b, "alice@h", "bob@h", "maint@h")
	for _, name := range []string{"#a@h", "#other@h", "#never@h"} {
		if _, err := b.Register(protocol.Record{Name: name, Kind: protocol.KindAgent, Owner: "alice@h", Allow: []string{"*"}, Maintainers: protocol.MaintainerList{"maint@h"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.EstablishDaemonAgent("node.example"); err != nil {
		t.Fatal(err)
	}
	return b
}
func TestEventAuthorityIsPrivateAndPrecedesExistence(t *testing.T) {
	b := eventFixture(t)
	if _, err := b.EventWrite("#a@h", "#a@h", "notice", "private"); err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"bob@h", "#a@h", "#other@h"} {
		for _, target := range []string{"#a@h", "#never@h"} {
			if _, err := b.EventRead(who, target, ""); eventlog.Code(err) != "forbidden" {
				t.Fatalf("%s read %s: %v", who, target, err)
			}
		}
	}
	for _, who := range []string{"alice@h", "maint@h", "owner@h"} {
		if _, err := b.EventRead(who, "#a@h", ""); err != nil {
			t.Fatalf("manager %s refused: %v", who, err)
		}
	}
	if _, err := b.EventRead("alice@h", "#never@h", ""); eventlog.Code(err) != "not_found" {
		t.Fatalf("authorized never-written %v", err)
	}
	for _, who := range []string{"alice@h", "#other@h", "maint@h"} {
		if _, err := b.EventWrite(who, "#a@h", "notice", "forged"); eventlog.Code(err) != "forbidden" {
			t.Fatalf("%s wrote another log: %v", who, err)
		}
	}
	if _, err := b.EventWrite("owner@h", "#a@h", "alert", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Manage("alice@h", Management{Name: "#a@h", Maintainers: ptr(protocol.MaintainerList{})}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.EventRead("maint@h", "#a@h", ""); eventlog.Code(err) != "forbidden" {
		t.Fatalf("revoked read: %v", err)
	}
	list, err := b.EventList("bob@h")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(list["logs"])
	if string(raw) != "[]" {
		t.Fatalf("list leaked private counts %s", raw)
	}
	if _, err := b.EventPull("bob@h", "#a@h", "", 1); eventlog.Code(err) != "forbidden" {
		t.Fatalf("private pull %v", err)
	}
	if _, err := b.EventClean("bob@h", "#a@h", "", 0); eventlog.Code(err) != "forbidden" {
		t.Fatalf("private clean %v", err)
	}
}
func TestEventReadEmptySelectedRingsAndFullClean(t *testing.T) {
	b := eventFixture(t)
	b.EventWrite("#a@h", "#a@h", "notice", "one")
	v, err := b.EventRead("alice@h", "#a@h", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range eventlog.Levels {
		if v.Rings[s] == nil {
			t.Fatalf("empty level %s missing or null", s)
		}
	}
	if _, err = b.EventPull("alice@h", "#a@h", "", 1); err != nil {
		t.Fatal(err)
	}
	v, err = b.EventRead("alice@h", "#a@h", "")
	if err != nil || v.Counts["notice"] != 0 {
		t.Fatalf("active empty: %+v %v", v, err)
	}
	if _, err = b.EventClean("alice@h", "#a@h", "", 0); err != nil {
		t.Fatal(err)
	}
	if _, err = b.EventRead("alice@h", "#a@h", ""); eventlog.Code(err) != "not_found" {
		t.Fatalf("fully cleaned %v", err)
	}
}
func TestBusEventCapacityCapDoesNotPublishAnInvalidSetup(t *testing.T) {
	b := eventFixture(t)
	before := b.Realm()
	if _, err := b.Configure(DaemonAgent, "owner@h", []byte(`{"realm":"wrong","notice_entries":251}`)); err == nil {
		t.Fatal("501 entries accepted")
	}
	if b.Realm() != before {
		t.Fatal("invalid settings published")
	}
	for _, cfg := range []string{`{"realm":"node.example"}`, `{"realm":"node.example","notice_entries":250}`} {
		if _, err := b.Configure(DaemonAgent, "owner@h", []byte(cfg)); err != nil {
			t.Fatalf("valid cap boundary refused %v", err)
		}
	}
}

func TestDeletingARecordReleasesItsLoadedEventLog(t *testing.T) {
	b := eventFixture(t)
	if _, err := b.EventWrite("#a@h", "#a@h", "notice", "old"); err != nil {
		t.Fatal(err)
	}
	if err := b.Unregister("#a@h", "alice@h"); err != nil {
		t.Fatal(err)
	}
	if n := b.events.Loaded(); n != 0 {
		t.Fatalf("deleted log retained in catalog: %d", n)
	}
	if _, err := b.Register(protocol.Record{Name: "#a@h", Kind: protocol.KindAgent, Owner: "bob@h"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.EventRead("bob@h", "#a@h", ""); eventlog.Code(err) != "not_found" {
		t.Fatalf("replacement inherited old data %v", err)
	}
}

type blockedEventStore struct {
	*memory.State
	entered, release chan struct{}
}

func (s *blockedEventStore) ReserveEventIDs(id uint32, n uint64) error {
	close(s.entered)
	<-s.release
	return s.State.ReserveEventIDs(id, n)
}
func TestEventStoreIOLeavesOrdinaryKVWritesUnblocked(t *testing.T) {
	st := &blockedEventStore{State: memory.NewState(), entered: make(chan struct{}), release: make(chan struct{})}
	b := New()
	if err := b.Persistence(st); err != nil {
		t.Fatal(err)
	}
	b.SetDaemonOwner("owner@h")
	if _, err := b.Register(protocol.Record{Name: "#a@h", Kind: protocol.KindAgent, Owner: "owner@h"}); err != nil {
		t.Fatal(err)
	}
	write := make(chan error, 1)
	go func() { _, err := b.EventWrite("#a@h", "#a@h", "notice", "slow"); write <- err }()
	select {
	case <-st.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("reservation did not enter barrier")
	}
	kv := make(chan error, 1)
	go func() {
		kv <- b.KVSet("owner@h", "#a@h", ports.KVString, "ordinary", ports.KVValue{Bytes: []byte("ok")}, KVSet)
	}()
	var problem string
	select {
	case err := <-kv:
		if err != nil {
			problem = err.Error()
		}
	case <-time.After(time.Second):
		problem = "ordinary KV write blocked behind event I/O"
	}
	close(st.release)
	select {
	case err := <-write:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("event write failed to finish after release")
	}
	if problem != "" {
		t.Fatal(problem)
	}
}

type eventLoadBarrier struct {
	saveBlock                atomic.Bool
	saveEntered, saveRelease chan struct{}
	*memory.State
	block            atomic.Bool
	entered, release chan struct{}
	mu               sync.Mutex
	alerts           map[uint32][]ports.EventEntry
	active           map[uint32]bool
}

func (s *eventLoadBarrier) EventHighWater(id uint32) (uint64, error) {
	n, err := s.State.EventHighWater(id)
	if s.block.CompareAndSwap(true, false) {
		close(s.entered)
		<-s.release
	}
	return n, err
}
func (s *eventLoadBarrier) LoadEventAlerts(id uint32) ([]ports.EventEntry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ports.EventEntry{}, s.alerts[id]...), s.active[id], nil
}
func (s *eventLoadBarrier) ReplaceEventAlerts(id uint32, v []ports.EventEntry, active bool) error {
	if s.saveBlock.CompareAndSwap(true, false) {
		close(s.saveEntered)
		<-s.saveRelease
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.alerts[id] = append([]ports.EventEntry{}, v...)
	s.active[id] = active
	return nil
}
func (s *eventLoadBarrier) ReplaceEventAlertBatch(ctx context.Context, batch []ports.EventAlertSnapshot) error {
	for _, v := range batch {
		if err := s.ReplaceEventAlerts(v.RecordID, v.Alerts, v.Active); err != nil {
			return err
		}
	}
	return nil
}
func (s *eventLoadBarrier) DropEventState(id uint32) error {
	s.mu.Lock()
	delete(s.alerts, id)
	delete(s.active, id)
	s.mu.Unlock()
	return s.State.DropEventState(id)
}
func TestEventAuthorityRecheckedAfterLoadBeforeCommit(t *testing.T) {
	for _, method := range []string{"read", "pull", "clean", "write"} {
		for _, change := range []string{"revoke", "delete"} {
			t.Run(method+"/"+change, func(t *testing.T) {
				b := eventFixture(t)
				st := &eventLoadBarrier{State: memory.NewState(), alerts: map[uint32][]ports.EventEntry{}, active: map[uint32]bool{}, entered: make(chan struct{}), release: make(chan struct{})}
				if err := b.Persistence(st); err != nil {
					t.Fatal(err)
				}
				if _, err := b.EventWrite("#a@h", "#a@h", "alert", "kept"); err != nil {
					t.Fatal(err)
				}
				old := b.records["#a@h"].ID
				b.events = nil
				st.block.Store(true)
				done := make(chan struct {
					value any
					err   error
				}, 1)
				go func() {
					var value any
					var err error
					switch method {
					case "read":
						value, err = b.EventRead("maint@h", "#a@h", "")
					case "pull":
						value, err = b.EventPull("maint@h", "#a@h", "", 1)
					case "clean":
						value, err = b.EventClean("maint@h", "#a@h", "", 0)
					case "write":
						value, err = b.EventWrite("#a@h", "#a@h", "alert", "new")
					}
					done <- struct {
						value any
						err   error
					}{value, err}
				}()
				select {
				case <-st.entered:
				case <-time.After(2 * time.Second):
					t.Fatal("load never entered barrier")
				}
				want := "forbidden"
				if change == "delete" {
					if err := b.Unregister("#a@h", "alice@h"); err != nil {
						t.Fatal(err)
					}
					want = "forbidden"
				} else if method == "write" {
					if _, err := b.SetUserState("owner@h", "alice@h", "inactive"); err != nil {
						t.Fatal(err)
					}
				} else {
					if _, err := b.Manage("alice@h", Management{Name: "#a@h", Maintainers: ptr(protocol.MaintainerList{})}); err != nil {
						t.Fatal(err)
					}
				}
				close(st.release)
				select {
				case result := <-done:
					if eventlog.Code(result.err) != want {
						t.Fatalf("%s after %s: %+v %v", method, change, result.value, result.err)
					}
					raw, _ := json.Marshal(result.value)
					if strings.Contains(string(raw), "kept") || strings.Contains(string(raw), "new") {
						t.Fatalf("refusal returned private entry: %s", raw)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("operation did not finish after release")
				}
				if change == "revoke" {
					if method == "write" {
						b.SetUserState("owner@h", "alice@h", "active")
					} else {
						b.Manage("alice@h", Management{Name: "#a@h", Maintainers: ptr(protocol.MaintainerList{"maint@h"})})
					}
					v, err := b.EventRead("alice@h", "#a@h", "")
					if err != nil || v.Counts["alert"] != 1 || v.Rings["alert"][0].Text != "kept" {
						t.Fatalf("revoked mutation changed entries: %+v %v", v, err)
					}
				} else {
					n, _ := st.State.EventHighWater(old)
					if n != 0 || len(st.alerts[old]) != 0 {
						t.Fatalf("retired state resurrected: high %d alerts %v", n, st.alerts[old])
					}
				}
			})
		}
	}
}
func TestEventUnknownAndNonAgentTargetsDoNotRevealExistence(t *testing.T) {
	b := eventFixture(t)
	for _, name := range []string{"#missing@h", "news@h"} {
		if _, err := b.EventRead("bob@h", name, ""); eventlog.Code(err) != "forbidden" {
			t.Fatalf("nonreader learned %s: %v", name, err)
		}
	}
	b.mu.Lock()
	r := b.records[DaemonAgent]
	r.Maintainers = protocol.MaintainerList{"maint@h"}
	b.records[DaemonAgent] = r
	b.unlock()
	if _, err := b.EventRead("maint@h", DaemonAgent, ""); eventlog.Code(err) != "forbidden" {
		t.Fatalf("bus Maintainer saw daemon log: %v", err)
	}
}
func TestReplacingARecordIDDropsItsLoadedLog(t *testing.T) {
	for _, how := range []string{"commit", "restore"} {
		t.Run(how, func(t *testing.T) {
			b := eventFixture(t)
			b.EventWrite("#a@h", "#a@h", "alert", "old")
			if how == "commit" {
				b.mu.Lock()
				r := b.records["#a@h"]
				b.dropRecord(r.Name)
				b.setRecord(r.Name, r)
				err := b.commit()
				b.unlock()
				if err != nil {
					t.Fatal(err)
				}
			} else {
				snap := b.Snapshot()
				for i := range snap.Records {
					if snap.Records[i].Name == "#a@h" {
						snap.Records[i].ID = snap.NextRecordID
						snap.NextRecordID++
					}
				}
				b.Restore(snap)
			}
			if n := b.events.Loaded(); n != 0 {
				t.Fatalf("old-ID log retained after %s: %d", how, n)
			}
		})
	}
}

func TestEventReadFinalRecheckHidesDataRevokedDuringExpiryCommit(t *testing.T) {
	b := eventFixture(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b.Clock(func() time.Time { return now })
	st := &eventLoadBarrier{State: memory.NewState(), alerts: map[uint32][]ports.EventEntry{}, active: map[uint32]bool{}, saveEntered: make(chan struct{}), saveRelease: make(chan struct{})}
	if err := b.Persistence(st); err != nil {
		t.Fatal(err)
	}
	b.EventWrite("#a@h", "#a@h", "alert", "expired")
	now = now.Add(24 * time.Hour)
	b.EventWrite("#a@h", "#a@h", "alert", "kept")
	now = now.Add(29*24*time.Hour + 12*time.Hour)
	st.saveBlock.Store(true)
	done := make(chan struct {
		v   eventlog.ReadResult
		err error
	}, 1)
	go func() {
		v, err := b.EventRead("maint@h", "#a@h", "")
		done <- struct {
			v   eventlog.ReadResult
			err error
		}{v, err}
	}()
	select {
	case <-st.saveEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("expiry snapshot did not reach commit barrier")
	}
	if _, err := b.Manage("alice@h", Management{Name: "#a@h", Maintainers: ptr(protocol.MaintainerList{})}); err != nil {
		t.Fatal(err)
	}
	close(st.saveRelease)
	select {
	case result := <-done:
		if eventlog.Code(result.err) != "forbidden" || len(result.v.Rings) != 0 {
			t.Fatalf("private data returned after revoke during commit: %+v %v", result.v, result.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("read did not finish after commit release")
	}
}

func TestAdmissionDropIsVisibleAndZeroIsAbsent(t *testing.T) {
	b := eventFixture(t)
	b.EventWrite("#a@h", "#a@h", "notice", "one")
	r, err := b.EventRead("alice@h", "#a@h", "")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), `"dropped"`) {
		t.Fatalf("zero drop field must be absent: %s", raw)
	}
	b.EventAdmissionDrop("#a@h", "#a@h")
	b.EventAdmissionDrop("#other@h", "#a@h")
	r, err = b.EventRead("alice@h", "#a@h", "")
	if err != nil || r.Dropped != 1 {
		t.Fatalf("drop admission count wrong: %+v %v", r, err)
	}
}

func TestEventReadPrecommitDoesNotPruneAfterAuthorityRevocation(t *testing.T) {
	b := eventFixture(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b.Clock(func() time.Time { return now })
	st := &eventLoadBarrier{State: memory.NewState(), alerts: map[uint32][]ports.EventEntry{}, active: map[uint32]bool{}, entered: make(chan struct{}), release: make(chan struct{})}
	if err := b.Persistence(st); err != nil {
		t.Fatal(err)
	}
	b.EventWrite("#a@h", "#a@h", "alert", "expired")
	now = now.Add(24 * time.Hour)
	b.EventWrite("#a@h", "#a@h", "alert", "kept")
	id := b.records["#a@h"].ID
	now = now.Add(29*24*time.Hour + 12*time.Hour)
	b.events = nil
	st.block.Store(true)
	done := make(chan error, 1)
	go func() { _, err := b.EventRead("maint@h", "#a@h", ""); done <- err }()
	select {
	case <-st.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("read did not enter load barrier")
	}
	if _, err := b.Manage("alice@h", Management{Name: "#a@h", Maintainers: ptr(protocol.MaintainerList{})}); err != nil {
		t.Fatal(err)
	}
	close(st.release)
	select {
	case err := <-done:
		if eventlog.Code(err) != "forbidden" {
			t.Fatalf("revoked read %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("read did not finish")
	}
	if len(st.alerts[id]) != 2 {
		t.Fatalf("unauthorized read pruned persistent entries: %v", st.alerts[id])
	}
}

type oneBadEventStore struct {
	*memory.State
	bad uint32
}

func (s *oneBadEventStore) EventHighWater(id uint32) (uint64, error) {
	if id == s.bad {
		return 0, ports.ErrEventStateInvalid
	}
	return s.State.EventHighWater(id)
}
func TestEventListUsesBusClockAndSkipsOnlyDamagedLogs(t *testing.T) {
	b := eventFixture(t)
	now := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	b.Clock(func() time.Time { return now })
	st := &oneBadEventStore{State: memory.NewState(), bad: b.records["#a@h"].ID}
	if err := b.Persistence(st); err != nil {
		t.Fatal(err)
	}
	if _, err := b.EventWrite("#other@h", "#other@h", "notice", "healthy"); err != nil {
		t.Fatal(err)
	}
	listed, err := b.EventList("alice@h")
	if err != nil {
		t.Fatal(err)
	}
	if listed["now"] != "2025-03-04T05:06:07.000Z" {
		t.Fatalf("list ignored bus clock: %v", listed["now"])
	}
	raw, _ := json.Marshal(listed["logs"])
	if !strings.Contains(string(raw), "#other@h") || strings.Contains(string(raw), "#a@h") {
		t.Fatalf("damaged-log isolation failed: %s", raw)
	}
	if _, err = b.EventRead("alice@h", "#a@h", ""); eventlog.Code(err) != "storage_invalid" {
		t.Fatalf("damaged log became clean: %v", err)
	}
}

// A Maintainer of only an inactive agent has no log to read, and the capability probe agrees.
func TestEventCapabilitiesIgnoreAnInactiveAgent(t *testing.T) {
	b := ownerFixture(t)
	known(t, b, "carol@h", "maint@h")
	if _, err := b.Register(protocol.Record{Name: "#only@h", Kind: protocol.KindAgent, Owner: "carol@h", Allow: []string{"*"}, Maintainers: protocol.MaintainerList{"maint@h"}}); err != nil {
		t.Fatal(err)
	}
	if err := b.EstablishDaemonAgent("node.example"); err != nil {
		t.Fatal(err)
	}
	if _, read := b.EventCapabilities("maint@h"); !read {
		t.Fatal("a Maintainer of a live agent may not read its log")
	}
	if _, err := b.SetUserState("owner@h", "carol@h", "inactive"); err != nil {
		t.Fatal(err)
	}
	if _, read := b.EventCapabilities("maint@h"); read {
		t.Fatal("a Maintainer of only an inactive User's agent is told it may read logs")
	}
}

// A record that is not live, inactive itself or through its inactive User, is the zero record to every
// log call and `sub` call: each caller's answer for it EQUALS that caller's answer for a name nobody
// registered, so a former rights-holder cannot tell "suspended" from "gone" (and a caller with no
// right still learns nothing). Nothing is listed, deleted or delivered from it meanwhile.
func TestAnInactiveAgentsLogAnswersAsAMissingNameDoesForEveryCaller(t *testing.T) {
	for _, how := range []string{"user inactive"} {
		t.Run(how, func(t *testing.T) {
			b := eventFixture(t)
			if _, err := b.Register(protocol.Record{Name: "#sink@h", Kind: protocol.KindAgent, Owner: "alice@h", Allow: []string{"*"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := b.EventWrite("#a@h", "#a@h", "alert", "kept"); err != nil {
				t.Fatal(err)
			}
			row, err := b.SubAdd("alice@h", "#a@h", "#sink@h", "", "")
			if err != nil {
				t.Fatal(err)
			}
			if how == "record inactive" {
				if _, err := b.Manage("alice@h", Management{Name: "#a@h", Status: ptr(protocol.StatusDown)}); err != nil {
					t.Fatal(err)
				}
			} else if _, err := b.SetUserState("owner@h", "alice@h", "inactive"); err != nil {
				t.Fatal(err)
			}
			answers := func(who, target string) map[string]string {
				out := map[string]string{}
				code := func(name string, err error) { out[name] = eventlog.Code(err) }
				_, err := b.EventRead(who, target, "")
				code("read", err)
				_, err = b.EventPull(who, target, "", 1)
				code("pull", err)
				_, err = b.EventClean(who, target, "", 0)
				code("clean", err)
				_, err = b.EventWrite(who, target, "notice", "x")
				code("write", err)
				_, err = b.SubAdd(who, target, "#sink@h", "", "")
				code("sub add", err)
				_, err = b.SubList(who, target)
				code("sub list", err)
				return out
			}
			for _, who := range []string{"maint@h", "owner@h", "alice@h", "bob@h", "#other@h", "#a@h"} {
				inactive, missing := answers(who, "#a@h"), answers(who, "#ghost@h")
				for name, want := range missing {
					if inactive[name] != want {
						t.Errorf("%s: %s answers %q for the inactive agent's log but %q for a missing name", who, name, inactive[name], want)
					}
				}
				list, err := b.EventList(who)
				if err != nil {
					t.Fatal(err)
				}
				if raw, _ := json.Marshal(list["logs"]); strings.Contains(string(raw), "#a@h") {
					t.Errorf("%s: list shows the inactive agent's log: %s", who, raw)
				}
				if entries, err := b.SubList(who, ""); err != nil && eventlog.Code(err) != "forbidden" || len(entries) != 0 {
					t.Errorf("%s: unscoped sub list shows the inactive agent's subscriptions: %v %v", who, entries, err)
				}
				if got, want := eventlog.Code(b.SubDelete(who, row.ID)), eventlog.Code(b.SubDelete(who, "000000000000")); got != want {
					t.Errorf("%s: sub delete answers %q for an inactive agent's subscription but %q for a missing one", who, got, want)
				}
			}
			// Nothing is delivered from an inactive source while it is suspended: every write above was refused.
			if got := drain(t, b, "#sink@h"); len(got) != 0 {
				t.Errorf("%d copies reached the subscription's target from an inactive source", len(got))
			}
		})
	}
}

// A record declared down still serves its log to whoever may read it, as an
// active one does; a caller who may not is answered as for a missing name
// (Plans/R1.2/records.md#down-and-retired).
func TestADownAgentsLogIsServedToItsReaders(t *testing.T) {
	b := eventFixture(t)
	if _, err := b.EventWrite("#a@h", "#a@h", "alert", "kept"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Manage("alice@h", Management{Name: "#a@h", Status: ptr(protocol.StatusDown)}); err != nil {
		t.Fatal(err)
	}
	if got, err := b.EventRead("maint@h", "#a@h", ""); err != nil || !strings.Contains(fmt.Sprint(got), "kept") {
		t.Errorf("the maintainer read the down agent's log as %v, %v", got, err)
	}
	_, down := b.EventRead("bob@h", "#a@h", "")
	_, missing := b.EventRead("bob@h", "#ghost@h", "")
	if eventlog.Code(down) != eventlog.Code(missing) {
		t.Errorf("a stranger tells a down agent's log (%v) from a missing one (%v)", down, missing)
	}
}
