package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/bigfile"
	"github.com/parf/ai-agent-bus/internal/store/bigmem"
)

// bigFixture is kvFixture with a holder bound: alice owns #svc@h, carol is a
// Maintainer through @crew, bob is only admitted by its allow list.
func bigFixture(t *testing.T) *Bus {
	t.Helper()
	b, _ := kvFixture(t)
	b.SetBigStore(bigmem.New())
	return b
}

func put(b *Bus, who, name, data string) error {
	_, _, err := b.BigPut(who, "#svc@h", name, strings.NewReader(data), 0, false, "")
	return err
}

func read(t *testing.T, b *Bus, who, name string) string {
	t.Helper()
	rc, _, err := b.BigGet(who, "#svc@h", name)
	if err != nil {
		t.Fatalf("%s could not get %s: %v", who, name, err)
	}
	defer rc.Close()
	raw, _ := io.ReadAll(rc)
	return string(raw)
}

func TestBigKeysMaintainersWriteAndTheAllowListReads(t *testing.T) {
	b := bigFixture(t)
	for _, who := range []string{"alice@h", "carol@h", "#svc@h"} {
		if err := put(b, who, "k-"+who, "bytes of "+who); err != nil {
			t.Fatalf("%s could not put: %v", who, err)
		}
		if got := read(t, b, who, "k-"+who); got != "bytes of "+who {
			t.Fatalf("%s read %q", who, got)
		}
	}
	// bob is admitted by the allow list: he downloads and lists, nothing else.
	if got := read(t, b, "bob@h", "k-alice@h"); got != "bytes of alice@h" {
		t.Fatalf("an admitted caller read %q", got)
	}
	if _, keys, err := b.BigList("bob@h", "#svc@h"); err != nil || len(keys) != 3 {
		t.Fatalf("an admitted caller's list: %v %v", keys, err)
	}
	if err := put(b, "bob@h", "mine", "x"); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("an admitted non-Maintainer's put = %v, want refusal", err)
	}
	if err := put(b, "bob@h", "k-alice@h", "x"); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("an admitted non-Maintainer replaced a key: %v", err)
	}
	if _, err := b.BigDelete("bob@h", "#svc@h", "k-alice@h"); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("an admitted non-Maintainer's delete = %v, want refusal", err)
	}
	if got := read(t, b, "alice@h", "k-alice@h"); got != "bytes of alice@h" {
		t.Fatalf("a refused put or delete changed the key: %q", got)
	}
	// eve is a stranger: all four are refused.
	if _, _, err := b.BigGet("eve@h", "#svc@h", "k-alice@h"); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("a stranger's get = %v", err)
	}
	if _, _, err := b.BigList("eve@h", "#svc@h"); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("a stranger's list = %v", err)
	}
	if err := put(b, "eve@h", "n", "x"); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("a stranger's put = %v", err)
	}
	if _, err := b.BigDelete("eve@h", "#svc@h", "k-alice@h"); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("a stranger's delete = %v", err)
	}
	// A Maintainer deletes, and the answer says whether the key was there.
	if was, err := b.BigDelete("carol@h", "#svc@h", "k-alice@h"); err != nil || !was {
		t.Fatalf("delete = %v %v", was, err)
	}
	if was, err := b.BigDelete("carol@h", "#svc@h", "k-alice@h"); err != nil || was {
		t.Fatalf("a second delete = %v %v, want false", was, err)
	}
	if _, _, err := b.BigGet("alice@h", "#svc@h", "k-alice@h"); !errors.Is(err, ErrBigAbsent) {
		t.Fatalf("a deleted key = %v", err)
	}
}

func TestBigKeysAreScopedToTheirRecord(t *testing.T) {
	b := bigFixture(t)
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#other@h", Owner: "alice@h"}); err != nil {
		t.Fatal(err)
	}
	if err := put(b, "alice@h", "same", "svc"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.BigGet("alice@h", "#other@h", "same"); !errors.Is(err, ErrBigAbsent) {
		t.Fatalf("a key of #svc@h is visible on #other@h: %v", err)
	}
	if _, _, err := b.BigGet("alice@h", "#nobody@h", "same"); !errors.Is(err, ErrUnknown) {
		t.Fatalf("an unknown record = %v", err)
	}
}

func TestBigKeyPutReportsReplaceSizeAndHash(t *testing.T) {
	b := bigFixture(t)
	info, replaced, err := b.BigPut("alice@h", "#svc@h", "k", strings.NewReader("hello"), 0, false, "")
	want := sha256.Sum256([]byte("hello"))
	if err != nil || replaced || info.Size != 5 || info.SHA256 != hex.EncodeToString(want[:]) {
		t.Fatalf("first put = %+v %v %v", info, replaced, err)
	}
	info, replaced, err = b.BigPut("carol@h", "#svc@h", "k", strings.NewReader("hello world"), 0, false, "")
	if err != nil || !replaced || info.Size != 11 {
		t.Fatalf("a Maintainer's replace = %+v %v %v, want replaced and not refused", info, replaced, err)
	}
	if got := read(t, b, "alice@h", "k"); got != "hello world" {
		t.Fatalf("replace left %q", got)
	}
	if _, _, err := b.BigPut("alice@h", "#svc@h", "k", strings.NewReader("other"), 0, false, strings.Repeat("0", 64)); !errors.Is(err, ErrBigValue) {
		t.Fatalf("a wrong SHA-256 = %v", err)
	}
	if got := read(t, b, "alice@h", "k"); got != "hello world" {
		t.Fatalf("a refused put changed the key: %q", got)
	}
}

func TestBigKeyLimits(t *testing.T) {
	b := bigFixture(t)
	if err := put(b, "alice@h", "empty", ""); !errors.Is(err, ErrBigValue) {
		t.Fatalf("an empty put = %v", err)
	}
	if err := put(b, "alice@h", "", "x"); !errors.Is(err, ErrBigValue) {
		t.Fatalf("an empty name = %v", err)
	}
	if err := put(b, "alice@h", strings.Repeat("n", BigMaxName+1), "x"); !errors.Is(err, ErrBigValue) {
		t.Fatalf("a long name = %v", err)
	}
	over := bytes.NewReader(make([]byte, BigMaxValue+1))
	if _, _, err := b.BigPut("alice@h", "#svc@h", "big", over, 0, false, ""); !errors.Is(err, ports.ErrBigTooLarge) {
		t.Fatalf("one byte over the cap = %v", err)
	}
	exact := bytes.NewReader(make([]byte, BigMaxValue))
	if _, _, err := b.BigPut("alice@h", "#svc@h", "exact", exact, 0, false, ""); err != nil {
		t.Fatalf("a value at the cap = %v", err)
	}
	for _, ttl := range []time.Duration{time.Millisecond, BigMaxTTL + time.Second} {
		if _, _, err := b.BigPut("alice@h", "#svc@h", "t", strings.NewReader("x"), ttl, false, ""); !errors.Is(err, ErrBigValue) {
			t.Fatalf("ttl %v = %v", ttl, err)
		}
	}
}

func TestBigKeyCountLimit(t *testing.T) {
	b := bigFixture(t)
	for i := 0; i < BigMaxNames; i++ {
		if err := put(b, "alice@h", fmt.Sprintf("key-%d", i), "x"); err != nil {
			t.Fatalf("key %d: %v", i, err)
		}
	}
	if err := put(b, "alice@h", "one-too-many", "x"); !errors.Is(err, ports.ErrBigFull) {
		t.Fatalf("key %d = %v", BigMaxNames+1, err)
	}
	if err := put(b, "alice@h", "key-0", "replaced"); err != nil {
		t.Fatalf("a replace at the count limit = %v", err)
	}
}

func TestBigKeysExpire(t *testing.T) {
	b := bigFixture(t)
	now := time.Now()
	b.clock = func() time.Time { return now }
	if _, _, err := b.BigPut("alice@h", "#svc@h", "short", strings.NewReader("x"), time.Minute, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.BigPut("alice@h", "#svc@h", "default", strings.NewReader("x"), 0, false, ""); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute + time.Second)
	if _, _, err := b.BigGet("alice@h", "#svc@h", "short"); !errors.Is(err, ErrBigAbsent) {
		t.Fatalf("an expired key = %v", err)
	}
	if _, keys, _ := b.BigList("alice@h", "#svc@h"); len(keys) != 1 || keys[0].Name != "default" {
		t.Fatalf("list after expiry = %+v", keys)
	}
	now = now.Add(BigDefaultTTL)
	if _, keys, _ := b.BigList("alice@h", "#svc@h"); len(keys) != 0 {
		t.Fatalf("the default lifetime did not expire: %+v", keys)
	}
}

func TestBigKeysNeedAHolder(t *testing.T) {
	b, _ := kvFixture(t)
	if err := put(b, "alice@h", "k", "x"); !errors.Is(err, ErrBigNoStore) {
		t.Fatalf("no holder = %v", err)
	}
}

// The daemon's own record admits everyone to send to it, which must not make
// its bigfiles anyone's to read, write or list.
func TestBigKeysOfTheDaemonRecordAreNobodys(t *testing.T) {
	b := bigFixture(t)
	if err := b.EstablishDaemonAgent("node.example"); err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"alice@h", "bob@h", "admin@h"} {
		if _, _, err := b.BigGet(who, DaemonAgent, "k"); !errors.Is(err, ErrNotOwner) {
			t.Fatalf("%s get on the daemon record = %v", who, err)
		}
		if _, _, err := b.BigList(who, DaemonAgent); !errors.Is(err, ErrNotOwner) {
			t.Fatalf("%s list on the daemon record = %v", who, err)
		}
		if _, _, err := b.BigPut(who, DaemonAgent, "k", strings.NewReader("x"), 0, false, ""); !errors.Is(err, ErrNotOwner) {
			t.Fatalf("%s put on the daemon record = %v", who, err)
		}
	}
}

// #bus sends for others, so nobody reads a file on its behalf, however an allow list admits it.
func TestBigKeysAreNeverReadForTheDaemonsOwnAgent(t *testing.T) {
	b := bigFixture(t)
	if err := b.EstablishDaemonAgent("h"); err != nil {
		t.Fatal(err)
	}
	if err := put(b, "alice@h", "k", "bytes"); err != nil {
		t.Fatal(err)
	}
	for _, allow := range [][]string{{"*"}, {"@owner", "bob@h"}, {"#bus", "bob@h"}} {
		if _, err := b.Manage("alice@h", Management{Name: "#svc@h", Allow: &allow}); err != nil {
			t.Fatal(err)
		}
		for _, who := range []string{"#bus", "#BUS", " #bus ", "#bus@h", "#Bus@H"} {
			if rc, _, err := b.BigGetFor("#svc@h", who, "#svc@h", "k"); err == nil {
				rc.Close()
				t.Errorf("allow %v: a file was read for %q", allow, who)
			} else if !errors.Is(err, ErrNotOwner) {
				t.Errorf("allow %v: read for %q = %v", allow, who, err)
			}
		}
		rc, _, err := b.BigGetFor("#svc@h", "bob@h", "#svc@h", "k")
		if err != nil {
			t.Fatalf("allow %v: read for bob@h = %v", allow, err)
		}
		rc.Close()
	}
}

func bigKeysOf(t *testing.T, b *Bus, store ports.BigStore, id uint32) int {
	t.Helper()
	l, err := store.BigList(id, b.clock())
	if err != nil {
		t.Fatal(err)
	}
	return len(l)
}

func TestBigKeysGoWithTheirRecord(t *testing.T) {
	b, _ := kvFixture(t)
	store := bigmem.New()
	b.SetBigStore(store)
	id := b.records["#svc@h"].ID
	if err := put(b, "alice@h", "k", "private bytes"); err != nil {
		t.Fatal(err)
	}
	if bigKeysOf(t, b, store, id) != 1 {
		t.Fatal("the key was not stored")
	}
	if err := b.Unregister("#svc@h", "alice@h"); err != nil {
		t.Fatal(err)
	}
	if n := bigKeysOf(t, b, store, id); n != 0 {
		t.Fatalf("the removed record retains %d bigfiles and their quota", n)
	}
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#svc@h", Owner: "eve@h"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.BigGet("eve@h", "#svc@h", "k"); !errors.Is(err, ErrBigAbsent) {
		t.Fatalf("the new holder of the name read the old key: %v", err)
	}
}

// unregistering reads one byte, then removes the record, then lets the rest
// of the upload through.
type removing struct {
	b    *Bus
	done bool
	r    io.Reader
}

func (r *removing) Read(p []byte) (int, error) {
	if !r.done {
		r.done = true
		if err := r.b.Unregister("#svc@h", "alice@h"); err != nil {
			panic(err)
		}
	}
	return r.r.Read(p)
}

func TestBigKeyUploadFinishingAfterTheRecordIsRemovedLeavesNothing(t *testing.T) {
	b, _ := kvFixture(t)
	store := bigmem.New()
	b.SetBigStore(store)
	id := b.records["#svc@h"].ID
	_, _, err := b.BigPut("alice@h", "#svc@h", "k", &removing{b: b, r: strings.NewReader("late bytes")}, 0, false, "")
	if !errors.Is(err, ErrUnknown) {
		t.Fatalf("an upload finishing after the removal = %v, want the record unknown", err)
	}
	if n := bigKeysOf(t, b, store, id); n != 0 {
		t.Fatalf("the late upload left %d orphan keys", n)
	}
}

func fileBigFixture(t *testing.T) (*Bus, *bigfile.Store) {
	t.Helper()
	b, _ := kvFixture(t)
	s, err := bigfile.Open(filepath.Join(t.TempDir(), "big"), bigfile.NewMemoryIndex(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b.SetBigStore(s)
	return b, s
}

func TestBigKeysOfARecordRemovedWhileDownArePrunedAtStart(t *testing.T) {
	b, s := fileBigFixture(t)
	if _, _, err := s.BigPut(4242, "orphan", strings.NewReader("x"), "", false, time.Now().Add(time.Hour), time.Now(),
		ports.BigLimits{Value: 10, Record: 10, Total: 10, Names: 1}); err != nil {
		t.Fatal(err)
	}
	if err := put(b, "alice@h", "live", "kept"); err != nil {
		t.Fatal(err)
	}
	b.PruneBigOrphans()
	if got := records(t, s); len(got) != 1 || got[0] == 4242 {
		t.Fatalf("records after the prune = %v", got)
	}
	if got := read(t, b, "alice@h", "live"); got != "kept" {
		t.Fatalf("the prune removed a live record's key: %q", got)
	}
}

func TestBigKeysSurviveATransferOfTheirRecord(t *testing.T) {
	b, _ := fileBigFixture(t)
	if err := put(b, "alice@h", "k", "kept through a transfer"); err != nil {
		t.Fatal(err)
	}
	next := "eve@h"
	if _, err := b.Manage("alice@h", Management{Name: "#svc@h", Owner: &next}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, b, "eve@h", "k"); got != "kept through a transfer" {
		t.Fatalf("after the transfer: %q", got)
	}
}

// An import that replaces a record keeps its ID, so its bigfiles stay with the
// name and no key is orphaned by the import; keys of an ID the registry no
// longer knows, from any other cause, are pruned at start.
func TestAnImportReplaceKeepsTheRecordIDAndItsBigKeys(t *testing.T) {
	_, _, data, _, _ := transferSource(t)
	target, _, _ := transferBus(t, "owner@source")
	if _, err := target.ImportRecords("owner@source", data, ImportChoices{KeepExisting: []string{"all"}}); err != nil {
		t.Fatal(err)
	}
	store := bigmem.New()
	target.SetBigStore(store)
	oldID := target.records["#runner@source"].ID
	if _, _, err := target.BigPut("owner@source", "#runner@source", "k", strings.NewReader("bytes"), 0, false, ""); err != nil {
		t.Fatal(err)
	}
	keep := []string{"name:owner@source", "name:peer@source", "name:@administrators", "name:@team@source"}
	if _, err := target.ImportRecords("owner@source", data, ImportChoices{Replace: []string{"tag:ops"}, KeepExisting: keep}); err != nil {
		t.Fatal(err)
	}
	if got := target.records["#runner@source"].ID; got != oldID {
		t.Fatalf("an import replace gave the record a new ID (%d, was %d); its bigfiles are now orphans", got, oldID)
	}
	target.PruneBigOrphans()
	if n := bigKeysOf(t, target, store, oldID); n != 1 {
		t.Fatalf("the start prune removed a live record's key: %d left", n)
	}
}

func TestBigKeysRefusedNamingTheCauseAndRecoveredByALaterCall(t *testing.T) {
	b, _ := kvFixture(t)
	now := time.Now()
	b.clock = func() time.Time { return now }
	broken := true
	b.BigUnavailable(errors.New("planted file"), func() (ports.BigStore, error) {
		if broken {
			return nil, errors.New("still planted")
		}
		return bigmem.New(), nil
	})
	if err := put(b, "alice@h", "k", "x"); !errors.Is(err, ErrBigNoStore) || !strings.Contains(err.Error(), "planted file") {
		t.Fatalf("refusal = %v, want the unavailable error naming the cause", err)
	}
	broken = false
	if err := put(b, "alice@h", "k", "x"); !errors.Is(err, ErrBigNoStore) {
		t.Fatalf("a retry inside the minute = %v, want still refused", err)
	}
	now = now.Add(time.Minute)
	if err := put(b, "alice@h", "k", "x"); err != nil {
		t.Fatalf("after the fix and a minute = %v", err)
	}
	if got := read(t, b, "alice@h", "k"); got != "x" {
		t.Fatalf("got %q", got)
	}
}

// A holder published by the 503 recovery gets the same orphan cleanup the start
// gives one: the start-up prune saw none.
func TestBigKeyRecoveryPrunesOrphans(t *testing.T) {
	b, _ := kvFixture(t)
	now := time.Now()
	b.clock = func() time.Time { return now }
	s, err := bigfile.Open(filepath.Join(t.TempDir(), "big"), bigfile.NewMemoryIndex(), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.BigPut(4242, "orphan", strings.NewReader("x"), "", false, now.Add(time.Hour), now,
		ports.BigLimits{Value: 10, Record: 10, Total: 10, Names: 1}); err != nil {
		t.Fatal(err)
	}
	b.BigUnavailable(errors.New("planted file"), func() (ports.BigStore, error) { return s, nil })
	b.PruneBigOrphans() // the boot prune: no holder yet
	if got := records(t, s); len(got) != 1 {
		t.Fatalf("setup: records = %v", got)
	}
	now = now.Add(2 * time.Minute)
	if _, _, err := b.BigList("alice@h", "#svc@h"); err != nil {
		t.Fatalf("the recovering call = %v", err)
	}
	if got := records(t, s); len(got) != 0 {
		t.Fatalf("the recovered holder kept orphan keys: %v", got)
	}
}

// records is BigRecords for a test: an index fault fails the test.
func records(t *testing.T, s interface{ BigRecords() ([]uint32, error) }) []uint32 {
	t.Helper()
	ids, err := s.BigRecords()
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// bigRowsFail is a bigfile store whose record listing fails.
type bigRowsFail struct{ *bigfile.Store }

func (bigRowsFail) BigRecords() ([]uint32, error) { return nil, errors.New("planted index fault") }

// C2: an orphan check that cannot read the index removes nothing and says it did not run.
func TestAnOrphanCheckThatCannotReadTheIndexRemovesNothingAndSaysSo(t *testing.T) {
	b, s := fileBigFixture(t)
	j := &flushWarnings{}
	b.Journal(j)
	if _, _, err := s.BigPut(4242, "orphan", strings.NewReader("x"), "", false, time.Now().Add(time.Hour), time.Now(),
		ports.BigLimits{Value: 10, Record: 10, Total: 10, Names: 1}); err != nil {
		t.Fatal(err)
	}
	b.SetBigStore(bigRowsFail{s})
	b.PruneBigOrphans()
	if got := records(t, s); len(got) != 1 || got[0] != 4242 {
		t.Fatalf("records after a failed check = %v, want the orphan kept", got)
	}
	j.mu.Lock()
	lines := append([]string(nil), j.lines...)
	j.mu.Unlock()
	if len(lines) != 1 || !strings.Contains(lines[0], "orphan check did not run") || !strings.Contains(lines[0], "planted index fault") {
		t.Fatalf("journal = %q, want one line saying the check did not run, with the cause", lines)
	}
}
