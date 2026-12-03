package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// S6: a mounted record's key-value store and locks are checked here and
// done there (Plans/R1.0-Release/federation.md#one-way-first, A5).

// remoteSays is a remote's own refusal, as the upstream hands one on.
func remoteSays(status int, kind string) error {
	return fmt.Errorf("the remote answered http %d, %s; %w", status, kind, ports.Refusal{Status: status, Kind: kind})
}

// The failure classes an operation through a mount can end in.
var mountClasses = map[string]error{
	"refused":  remoteSays(http.StatusForbidden, "acl"),
	"not sent": fmt.Errorf("the mount is offline; %w", ports.ErrNotSent),
	"unknown":  fmt.Errorf("the remote answered http 502; %w", ports.ErrOutcomeUnknown),
}

// noLocalValues fails when this daemon's store holds any value for a
// mounted record.
func noLocalValues(t *testing.T, b *Bus, after string) {
	t.Helper()
	counts, err := b.store.(ports.KVStore).KVCounts()
	if err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for id := range counts {
		if name := b.recordByID[id]; mountPrefix(name) != "" {
			t.Errorf("after %s, this daemon's store holds values for %s", after, name)
		}
	}
}

// kvOps is one of each key-value operation on #g:mail@a, as boss.
func kvOps(b *Bus) map[string]func() error {
	return map[string]func() error{
		"get": func() error {
			_, err := b.KVGet("boss", "#g:mail@a", ports.KVString, "k")
			return err
		},
		"set": func() error {
			return b.KVSet("boss", "#g:mail@a", ports.KVString, "k", ports.KVValue{Bytes: []byte("v")}, "")
		},
		"set json": func() error {
			return b.KVSet("boss", "#g:mail@a", ports.KVJSON, "j", ports.KVValue{Bytes: []byte(`{"a":1}`)}, "")
		},
		"delete": func() error {
			_, err := b.KVDelete("boss", "#g:mail@a", ports.KVString, "k")
			return err
		},
		"inc": func() error {
			_, err := b.KVIntInc("boss", "#g:mail@a", "n", 2)
			return err
		},
		"json": func() error {
			_, err := b.KVJSON("boss", "#g:mail@a", "j", []KVOp{{Op: "set", Key: "a", Value: json.RawMessage("2")}})
			return err
		},
		"list": func() error {
			_, err := b.KVList("boss", "#g:mail@a")
			return err
		},
	}
}

// Every key-value operation on a mounted record goes to its remote record
// as the mount's user, and this daemon's store never holds a value for it,
// whatever the remote answered.
func TestAMountedStoreIsNeverKeptHere(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	answers := map[string]error{"success": nil}
	for class, err := range mountClasses {
		answers[class] = err
	}
	for class, answer := range answers {
		up.kv = func(op ports.KVOp) (ports.KVReply, error) {
			if answer != nil {
				return ports.KVReply{}, answer
			}
			switch op.Op {
			case ports.KVOpGet:
				return ports.KVReply{Value: ports.KVValue{Bytes: []byte("v")}}, nil
			case ports.KVOpJSON:
				return ports.KVReply{Results: json.RawMessage(`[{"op":"set","key":"a","changed":true}]`)}, nil
			}
			return ports.KVReply{}, nil
		}
		for name, op := range kvOps(b) {
			err := op()
			if (err == nil) != (answer == nil) {
				t.Errorf("%s answered %s: %v", name, class, err)
			}
			noLocalValues(t, b, name+", "+class)
		}
	}
	for _, op := range up.carried() {
		if kv, ok := op.(ports.KVOp); ok && kv.Record != "#mail@a" {
			t.Errorf("an operation went to %q, not the remote #mail@a", kv.Record)
		}
	}
	// A value this daemon's store holds for a mounted record from before,
	// never written by a mount, is not listed either.
	store := b.store.(ports.KVStore)
	err := store.KVEdit(ports.KVString, b.records["#g:mail@a"].ID, "stale", func(ports.KVValue, bool, int) (ports.KVEdit, error) {
		return ports.KVEdit{Write: true, Value: ports.KVValue{Bytes: []byte("x")}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := b.KVStores("boss"); err != nil || len(rows) != 0 {
		t.Errorf("the listing of every store shows %v, %v", rows, err)
	}
}

// Who may reach a mounted record's store is decided here, as for any
// record: its Owner, and the Maintainers its Owner sets. A use grant opens
// calls, not the store, and nothing is sent for a caller refused here.
func TestOnlyItsOwnerAndMaintainersReachAMountedStore(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	if _, err := b.KVGet("ann", "#g:mail@a", ports.KVString, "k"); !errors.Is(err, ErrNotOwner) {
		t.Errorf("ann, granted use alone: %v", err)
	}
	if n := len(up.carried()); n != 0 {
		t.Fatalf("%d operations went to the remote for a refused caller", n)
	}
	maint := protocol.MaintainerList{"ann"}
	if _, err := b.Manage("boss", Management{Name: "#g:mail@a", Maintainers: &maint}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.KVGet("ann", "#g:mail@a", ports.KVString, "k"); err != nil {
		t.Errorf("ann, a Maintainer of #g:mail@a: %v", err)
	}
	if n := len(up.carried()); n != 1 {
		t.Errorf("%d operations went to the remote, want ann's one", n)
	}
}

// A refusal that is the operation's own answer is that answer here, under
// its own status and kind; any other, the remote refusing the mount's user
// included, is the mount's, and never reads as the local caller's own.
func TestARemoteRefusalIsSaidAsItsOwnAnswerOrTheMounts(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	cases := []struct {
		answer error
		want   error
		not    error
	}{
		{remoteSays(http.StatusNotFound, "not_found"), ErrKVAbsent, ErrUpstream},
		{remoteSays(http.StatusPreconditionFailed, "name-taken"), ErrKVPresent, ErrUpstream},
		{remoteSays(http.StatusBadRequest, "malformed"), ErrKVValue, ErrUpstream},
		{remoteSays(http.StatusRequestEntityTooLarge, "malformed"), ErrKVLimit, ErrUpstream},
		{remoteSays(http.StatusForbidden, "acl"), ErrUpstream, ErrNotOwner},
		{remoteSays(http.StatusUnauthorized, "credential"), ErrUpstream, ErrNotOwner},
		{remoteSays(http.StatusTooManyRequests, "full"), ErrUpstream, ErrFull},
		{mountClasses["not sent"], ports.ErrNotSent, ErrKVAbsent},
		{mountClasses["unknown"], ports.ErrOutcomeUnknown, ErrKVAbsent},
	}
	for _, c := range cases {
		up.kv = func(ports.KVOp) (ports.KVReply, error) { return ports.KVReply{}, c.answer }
		_, err := b.KVGet("boss", "#g:mail@a", ports.KVString, "k")
		if !errors.Is(err, c.want) || errors.Is(err, c.not) {
			t.Errorf("the remote's %v: %v", c.answer, err)
		}
		if strings.Contains(err.Error(), "#mail@a") {
			t.Errorf("the answer names the remote record: %v", err)
		}
	}
}

// A mount that cannot carry an operation fails at once and sends nothing:
// one not held, and a name its listing no longer shows.
func TestAMountedStoreOfADownMountSendsNothing(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	b.mu.Lock()
	delete(b.held, "g")
	b.mu.Unlock()
	for name, op := range kvOps(b) {
		if err := op(); !errors.Is(err, ErrUpstream) || !errors.Is(err, ports.ErrNotSent) {
			t.Errorf("%s through a mount not held: %v", name, err)
		}
	}
	if n := len(up.carried()); n != 0 {
		t.Errorf("%d operations went out through a mount not held", n)
	}
}

// Each key-value operation holds one of the mount's max_calls while it is
// on its way, and gives it back however it ends.
func TestAKVOperationHoldsASlotOnItsWay(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	if _, err := b.Configure("mount/g", "boss", json.RawMessage(`{"max_calls":1}`)); err != nil {
		t.Fatal(err)
	}
	release, entered := make(chan struct{}), make(chan struct{}, 1)
	var calls atomic.Int32
	up.kv = func(ports.KVOp) (ports.KVReply, error) {
		if calls.Add(1) == 1 {
			entered <- struct{}{}
			<-release
		}
		return ports.KVReply{}, mountClasses["unknown"]
	}
	done := make(chan error, 1)
	go func() {
		done <- b.KVSet("boss", "#g:mail@a", ports.KVString, "k", ports.KVValue{Bytes: []byte("v")}, "")
	}()
	<-entered
	if err := b.KVSet("boss", "#g:mail@a", ports.KVString, "k", ports.KVValue{Bytes: []byte("v")}, ""); !errors.Is(err, ErrFull) {
		t.Errorf("a second operation while the first is on its way: %v", err)
	}
	close(release)
	<-done
	up.kv = nil
	for i := 0; i < 5; i++ {
		if err := b.KVSet("boss", "#g:mail@a", ports.KVString, "k", ports.KVValue{Bytes: []byte("v")}, ""); err != nil {
			t.Fatalf("operation %d after the first ended: %v", i, err)
		}
	}
}

// lockOps are the lock operations the mount carried, as op names.
func lockOps(up *fakeUpstream) []string {
	var out []string
	for _, op := range up.carried() {
		if l, ok := op.(ports.LockOp); ok {
			out = append(out, l.Op)
		}
	}
	return out
}

// takeTurn takes a turn at #g:mail@a's lock L and takes the remote lock
// for a local hold of ttl.
func takeTurn(b *Bus, ttl time.Duration) error {
	return takeLock(context.Background(), b, "L", ttl)
}

// takeLock is takeTurn of lock name, waiting up to ctx for its turn.
func takeLock(ctx context.Context, b *Bus, name string, ttl time.Duration) error {
	return b.MountedLock(ctx, "#g:mail@a", name, func(t *LockTurn) error {
		return t.Take(ctx, ttl, time.Now().Add(ttl))
	})
}

// A take goes to the remote as a take of the remote record's lock, as the
// mount's user. While the mount's user still holds it for a holder before,
// the next holder's take extends that lease, so the remote sees no release
// between them; after the last holder, a give-back releases it.
func TestTheNextLocalHolderExtendsTheRemoteLease(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	if err := takeTurn(b, time.Minute); err != nil {
		t.Fatal(err)
	}
	b.GiveBack(context.Background(), "#g:mail@a", "L", func() bool { return true })
	if err := takeTurn(b, time.Minute); err != nil {
		t.Fatal(err)
	}
	b.GiveBack(context.Background(), "#g:mail@a", "L", func() bool { return false })
	if got := strings.Join(lockOps(up), " "); got != "take extend release" {
		t.Errorf("the remote saw %q, want a take, the hand-over's extend, then the release", got)
	}
	for _, op := range up.carried() {
		if l, ok := op.(ports.LockOp); ok && (l.Record != "#mail@a" || l.Name != "L") {
			t.Errorf("a lock operation on %s %s", l.Record, l.Name)
		}
	}
}

// An unknown outcome may have left the remote lock held for the holder it
// was for: until that lease could end, every local take is busy at once and
// sends nothing, and the lease is never taken for a new holder.
func TestAnUnknownTakeLeavesTheLockBusyUntilItsTTL(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	up.lock = func(context.Context, ports.LockOp) error { return mountClasses["unknown"] }
	if err := takeTurn(b, 400*time.Millisecond); !errors.Is(err, ports.ErrOutcomeUnknown) {
		t.Fatalf("a take whose outcome is unknown: %v", err)
	}
	up.lock = nil
	if err := takeTurn(b, time.Minute); !errors.Is(err, ErrBusy) {
		t.Errorf("a take after an unknown one: %v", err)
	}
	if got := lockOps(up); len(got) != 1 {
		t.Errorf("the remote saw %v, want the one take", got)
	}
	time.Sleep(500 * time.Millisecond)
	if err := takeTurn(b, time.Minute); err != nil {
		t.Errorf("a take once the unknown one's lease has ended: %v", err)
	}
	if got := strings.Join(lockOps(up), " "); got != "take take" {
		t.Errorf("the remote saw %q, want a take anew, never an extend of the unknown lease", got)
	}
}

// After a restart nothing is known of the leases before it: a remote that
// says the lock is busy, the mount's own lease of before included, is busy
// here, and the mount never tries to take that lease for its own.
func TestALeaseFromBeforeARestartIsNeverTaken(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	up.lock = func(_ context.Context, op ports.LockOp) error {
		if op.Op == ports.LockOpTake {
			return remoteSays(http.StatusConflict, "busy")
		}
		return nil
	}
	if err := takeTurn(b, time.Minute); !errors.Is(err, ErrBusy) || !errors.Is(err, ports.ErrRefused) {
		t.Errorf("a take the remote says is busy: %v", err)
	}
	if got := strings.Join(lockOps(up), " "); got != "take" {
		t.Errorf("the remote saw %q, want the take alone", got)
	}
}

// A lease the remote no longer holds for the mount is taken anew on the
// next holder's turn; one it holds for another is busy.
func TestAHandOverTheRemoteNoLongerHoldsIsTakenAnew(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	if err := takeTurn(b, time.Minute); err != nil {
		t.Fatal(err)
	}
	up.lock = func(_ context.Context, op ports.LockOp) error {
		if op.Op == ports.LockOpExtend {
			return remoteSays(http.StatusNotFound, "not_found")
		}
		return nil
	}
	if err := takeTurn(b, time.Minute); err != nil {
		t.Errorf("a hand-over the remote let go of: %v", err)
	}
	if got := strings.Join(lockOps(up), " "); got != "take extend take" {
		t.Errorf("the remote saw %q", got)
	}
	up.lock = func(_ context.Context, op ports.LockOp) error { return remoteSays(http.StatusConflict, "busy") }
	if err := takeTurn(b, time.Minute); !errors.Is(err, ErrBusy) {
		t.Errorf("a hand-over the remote holds for another: %v", err)
	}
}

// The remote leases the mount's user may hold count against its max_calls
// until they end, and once they have, operations are admitted again.
func TestRemoteLeasesCountAgainstTheMountsBound(t *testing.T) {
	b, _, _, _ := forwardBus(t)
	if _, err := b.Configure("mount/g", "boss", json.RawMessage(`{"max_calls":2}`)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"L1", "L2"} {
		if err := takeLock(context.Background(), b, name, 300*time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.KVGet("boss", "#g:mail@a", ports.KVString, "k"); !errors.Is(err, ErrFull) {
		t.Errorf("an operation while two leases fill max_calls 2: %v", err)
	}
	time.Sleep(400 * time.Millisecond)
	if _, err := b.KVGet("boss", "#g:mail@a", ports.KVString, "k"); err != nil {
		t.Errorf("an operation once the leases have ended: %v", err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if n := len(b.leases["g"]); n != 0 {
		t.Errorf("%d ended leases are still held", n)
	}
}

// A mounted name whose record is gone has no lock to take a turn at: it is
// no such record, never a record that is not mounted.
func TestAGoneMountedRecordHasNoLockTurn(t *testing.T) {
	b, _, _, _ := forwardBus(t)
	ran := false
	err := b.MountedLock(context.Background(), "#g:gone@a", "L", func(*LockTurn) error {
		ran = true
		return nil
	})
	if ran || !errors.Is(err, ErrUnknown) {
		t.Errorf("a turn at a gone mounted record's lock: ran %v, %v", ran, err)
	}
}

// Many callers at one lock, taking, extending and giving it back, some of
// them waiting less than an earlier operation takes, each hold its turn
// alone, and each turn is given back by the one that took it: every caller
// finishes, no goroutine is left behind, and nothing stays held.
func TestEveryTurnAtAMountedLockIsGivenBackOnce(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	var at atomic.Int32
	var overlapped atomic.Bool
	up.lock = func(context.Context, ports.LockOp) error {
		if at.Add(1) > 1 {
			overlapped.Store(true)
		}
		time.Sleep(20 * time.Microsecond)
		at.Add(-1)
		return nil
	}
	before := runtime.NumGoroutine()
	var gaveUp atomic.Int32
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 300 {
				wait := time.Second
				if i%3 == 0 {
					wait = time.Nanosecond
				}
				ctx, cancel := context.WithTimeout(context.Background(), wait)
				if err := takeLock(ctx, b, "L", time.Minute); errors.Is(err, ports.ErrNotSent) {
					gaveUp.Add(1)
				}
				_ = b.MountedLock(ctx, "#g:mail@a", "L", func(t *LockTurn) error {
					_, err := t.Extend(ctx, time.Minute, time.Now().Add(time.Minute))
					return err
				})
				b.GiveBack(ctx, "#g:mail@a", "L", func() bool { return false })
				cancel()
			}
			b.GiveBack(context.Background(), "#g:mail@a", "L", func() bool { return false })
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		stacks := make([]byte, 1<<20)
		t.Fatalf("callers still waiting after 30s:\n%s", stacks[:runtime.Stack(stacks, true)])
	}
	for end := time.Now().Add(5 * time.Second); runtime.NumGoroutine() > before && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Errorf("%d goroutines after the callers, %d before", n, before)
	}
	if overlapped.Load() {
		t.Error("two operations on one lock reached the remote at once")
	}
	if gaveUp.Load() == 0 {
		t.Error("no caller gave up waiting for its turn, so that path went untested")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.leases) != 0 || b.forwarding["g"] != 0 {
		t.Errorf("after the callers, leases %v and %d operations are still held", b.leases, b.forwarding["g"])
	}
}
