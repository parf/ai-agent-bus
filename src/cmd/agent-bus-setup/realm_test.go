package main

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// fakeRealmBus answers /status with the realm it holds and /ls with the
// agent records it has registered, each owned by its person.
type fakeRealmBus struct {
	realm      string
	registered []string
	foreign    []string          // records under a person's runner name that another principal owns
	owned      map[string]string // further records, name to owner
}

func (f fakeRealmBus) call(method, path string, body any) (int, []byte, error) {
	if strings.HasPrefix(path, "/ls") {
		if path != "/ls?kind=agent" {
			return http.StatusBadRequest, []byte(`{"error":"unknown query key"}`), nil
		}
		rows := []map[string]string{{"name": "#runner/bobby@other", "owner": "bobby"}}
		for _, n := range f.registered {
			owner := strings.TrimSuffix(strings.SplitN(strings.TrimPrefix(n, "#runner/"), "@", 2)[0], "-user")
			rows = append(rows, map[string]string{"name": n, "owner": owner})
		}
		for n, owner := range f.owned {
			rows = append(rows, map[string]string{"name": n, "owner": owner})
		}
		for _, n := range f.foreign {
			rows = append(rows, map[string]string{"name": n, "owner": "mallory"})
		}
		out, _ := json.Marshal(rows)
		return http.StatusOK, out, nil
	}
	out, _ := json.Marshal(map[string]string{"realm": f.realm})
	return http.StatusOK, out, nil
}

// A named system runner, here role alice owned by alice, so the fixture's
// owner-from-name rule holds.
func TestPersonRunnerNameFollowsTheRecordOrTheBusRealm(t *testing.T) {
	// none: created bare, which the bus pairs with its own realm
	p, err := namedRunner(fakeRealmBus{realm: "parf.us"}, "alice", "alice")
	if err != nil || p.name != "#runner/alice" {
		t.Fatalf("new runner = %q, %v; want it bare", p.name, err)
	}
	// one registered bare: kept bare
	if p, err = namedRunner(fakeRealmBus{realm: "parf.us", registered: []string{"#runner/alice"}}, "alice", "alice"); err != nil || p.name != "#runner/alice" {
		t.Fatalf("a bare-registered runner = %q, %v", p.name, err)
	}
	// one bare and one in a realm: two records, refused by name
	if _, err = namedRunner(fakeRealmBus{registered: []string{"#runner/alice", "#runner/alice@parf.us"}}, "alice", "alice"); err == nil || !strings.Contains(err.Error(), "#runner/alice, #runner/alice@parf.us") {
		t.Fatalf("a bare and a realm record: %v", err)
	}
	// exactly one, under any realm (host name or an older bus realm): kept
	for _, old := range []string{"node7.example", "older.test"} {
		bus := fakeRealmBus{realm: "parf.us", registered: []string{"#runner/alice@" + old, "#runner/alice-user@user.realm"}}
		if p, err = namedRunner(bus, "alice", "alice"); err != nil || p.name != "#runner/alice@"+old {
			t.Fatalf("registered runner = %q, %v; its name must not change", p.name, err)
		}
	}
	// a record another principal owns is not hers: it neither counts nor is reused
	if p, err = namedRunner(fakeRealmBus{realm: "parf.us", foreign: []string{"#runner/alice@squat.test", "#runner/alice"}}, "alice", "alice"); err != nil || p.name != "#runner/alice" {
		t.Fatalf("foreign-owned record = %q, %v", p.name, err)
	}
	// more than one: refused by name, nothing created
	two := fakeRealmBus{realm: "parf.us", registered: []string{"#runner/alice@one.test", "#runner/alice@two.test"}}
	if _, err = namedRunner(two, "alice", "alice"); err == nil || !strings.Contains(err.Error(), "#runner/alice@one.test") || !strings.Contains(err.Error(), "#runner/alice@two.test") {
		t.Fatalf("two records: %v", err)
	}
	// a bare name needs no room for a realm
	wide := strings.Repeat("r", 62)
	if p, err = namedRunner(fakeRealmBus{realm: wide}, "alice", "alice"); err != nil || p.name != "#runner/alice" {
		t.Fatalf("a 62-character realm = %q, %v", p.name, err)
	}
	// a runner already registered under a long realm keeps it
	if p, err = namedRunner(fakeRealmBus{registered: []string{"#runner/alice@" + wide}}, "alice", "alice"); err != nil || p.name != "#runner/alice@"+wide {
		t.Fatalf("registered long record = %q, %v", p.name, err)
	}
	// a bus that names no realm, and no record: bare, never the host name
	if p, err = namedRunner(fakeRealmBus{}, "alice", "alice"); err != nil || p.name != "#runner/alice" {
		t.Fatalf("realm-less bus = %q, %v", p.name, err)
	}
	// an existing record needs no realm from the bus
	if p, err = namedRunner(fakeRealmBus{registered: []string{"#runner/alice@one.test"}}, "alice", "alice"); err != nil || p.name != "#runner/alice@one.test" {
		t.Fatalf("registered runner on a realm-less bus = %q, %v", p.name, err)
	}
}

func TestUserRunnerNameFollowsTheRecordOrTheBusRealm(t *testing.T) {
	fakeAccounts(t, map[string]account{"alice": {uid: 1001, gid: 1001, home: "/home/alice", shell: "/bin/bash"}})
	u, err := namedUserRunner(fakeRealmBus{realm: "parf.us"}, "alice")
	if err != nil || u.name != "#runner/alice-user" {
		t.Fatalf("new runner = %q, %v; want it bare", u.name, err)
	}
	for _, old := range []string{"node7.example", "older.test"} {
		bus := fakeRealmBus{realm: "parf.us", registered: []string{"#runner/alice-user@" + old, "#runner/alice@system.realm"}}
		if u, err = namedUserRunner(bus, "alice"); err != nil || u.name != "#runner/alice-user@"+old {
			t.Fatalf("registered runner = %q, %v; its name must not change", u.name, err)
		}
	}
	two := fakeRealmBus{realm: "parf.us", registered: []string{"#runner/alice-user@one.test", "#runner/alice-user@two.test"}}
	if _, err = namedUserRunner(two, "alice"); err == nil || !strings.Contains(err.Error(), "one.test") || !strings.Contains(err.Error(), "two.test") {
		t.Fatalf("two records: %v", err)
	}
	if u, err = namedUserRunner(fakeRealmBus{}, "alice"); err != nil || u.name != "#runner/alice-user" {
		t.Fatalf("realm-less bus = %q, %v", u.name, err)
	}
}

// The host runner is #runner, new ones bare: its realm comes from that
// record alone, never from a named runner #runner/<role>@ or a name whose
// local part only begins with runner@.
func TestHostRunnerNameIsTheBareRunner(t *testing.T) {
	bus := fakeRealmBus{realm: "parf.us", owned: map[string]string{
		"#runner/ops@named.test": "parf", "#runner/parf@old.test": "parf", "#runner@a@b.test": "parf", "#runner@squat.test": "mallory",
	}}
	p, err := namedRunner(bus, hostRunnerRole, "parf")
	if err != nil || p.name != "#runner" {
		t.Fatalf("a fresh host runner: %q, %v", p.name, err)
	}
	bus.owned["#runner@kept.test"] = "parf"
	if p, err = namedRunner(bus, hostRunnerRole, "parf"); err != nil || p.name != "#runner@kept.test" {
		t.Fatalf("the registered host runner is not kept: %q, %v", p.name, err)
	}
	if p, err = namedRunner(bus, "ops", "parf"); err != nil || p.name != "#runner/ops@named.test" {
		t.Fatalf("a named runner beside it: %q, %v", p.name, err)
	}
}

// The upgrade refresh finds a user runner registered bare or in any realm,
// one per person; a person with two is left out by name, and the others are
// still refreshed (SN1).
func TestUserRecordsFindsBothSpellings(t *testing.T) {
	people, err := userRecords(fakeRealmBus{registered: []string{"#runner/alice-user", "#runner/bob-user@parf.us", "#runner/alice@parf.us"}}, io.Discard)
	if err != nil || !slices.Equal(people, []string{"alice", "bob"}) {
		t.Fatalf("user runners = %q, %v", people, err)
	}
	var warned strings.Builder
	people, err = userRecords(fakeRealmBus{registered: []string{"#runner/alice-user", "#runner/alice-user@parf.us", "#runner/bob-user"}}, &warned)
	if err != nil || !slices.Equal(people, []string{"bob"}) {
		t.Fatalf("one person with two records: %q, %v", people, err)
	}
	if !strings.Contains(warned.String(), "alice: left out, it has more than one record (#runner/alice-user, #runner/alice-user@parf.us)") {
		t.Fatalf("the person left out is not named: %q", warned.String())
	}
}
