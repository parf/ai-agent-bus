package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// S6: a mounted record's key-value store is checked here and done there (Plans/R1.0-Release/federation.md#one-way-first, A5).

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
	up.kv = func(ports.KVOp) (ports.KVReply, error) {
		entered <- struct{}{}
		<-release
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
