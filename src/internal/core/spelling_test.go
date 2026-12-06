package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// spellingFixture is a node in realm node.example holding #tg bare and
// #rt in the realm form, both Alice's (Plans/issues/2026-12/2026-12-06.md J212).
func spellingFixture(t *testing.T) *Bus {
	t.Helper()
	b, _ := busSetupFixture(t)
	for _, name := range []string{"#tg", "#rt@node.example"} {
		if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: name, Owner: "alice@h", Allow: []string{"alice@h"}}); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

func TestTheOwnRealmFormAndTheBareNameFindOneRecord(t *testing.T) {
	b := spellingFixture(t)
	for asked, held := range map[string]string{"#tg@node.example": "#tg", "#tg": "#tg", "#rt": "#rt@node.example", "#RT@Node.Example": "#rt@node.example"} {
		r, ok := b.Lookup("alice@h", asked)
		if !ok || r.Name != held {
			t.Fatalf("%s found %q %v, want %s", asked, r.Name, ok, held)
		}
	}
	for _, foreign := range []string{"#tg@other.example", "#rt@other.example"} {
		if _, ok := b.Lookup("alice@h", foreign); ok {
			t.Fatalf("a foreign realm found a record of this node: %s", foreign)
		}
	}
	b.mu.Lock()
	defer b.unlock()
	for _, mounted := range []string{"far:#tg@node.example", "far:#tg"} {
		if alt := b.otherSpelling(mounted); alt != "" {
			t.Fatalf("a mounted name has another spelling: %s -> %s", mounted, alt)
		}
	}
}

func TestEitherSpellingSendsToAndReadsTheOneInbox(t *testing.T) {
	b := spellingFixture(t)
	for _, c := range []struct{ to, read, held string }{{"#tg@node.example", "#tg", "#tg"}, {"#rt", "#rt@node.example", "#rt@node.example"}, {"#tg", "#tg@node.example", "#tg"}} {
		sent, err := b.Send(protocol.Envelope{From: "alice@h", To: c.to, Body: c.to})
		if err != nil {
			t.Fatalf("send to %s: %v", c.to, err)
		}
		if sent.To != c.held {
			t.Fatalf("send to %s addressed %s, want %s", c.to, sent.To, c.held)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		got, err := b.ConsumeAs(ctx, "alice@h", c.read, "", "", false, false)
		cancel()
		if err != nil || got.Body != c.to {
			t.Fatalf("read %s after a send to %s: %q %v", c.read, c.to, got.Body, err)
		}
	}
	if _, err := b.Send(protocol.Envelope{From: "alice@h", To: "#tg@other.example", Body: "x"}); !errors.Is(err, ErrUnknown) {
		t.Fatalf("a foreign realm took a send: %v", err)
	}
}

func TestEitherSpellingReachesTheRecordsSecretAndLocks(t *testing.T) {
	b := spellingFixture(t)
	if _, err := b.SetSecret("#tg@node.example", "alice@h", "K=v"); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Secret("#tg", "alice@h"); err != nil || got != "K=v" {
		t.Fatalf("secret set under the realm form, read bare: %q %v", got, err)
	}
	// A write through the other spelling is the record's, never a second one.
	if _, err := b.Configure("#rt", "alice@h", []byte(`{"k":1}`)); err != nil {
		t.Fatal(err)
	}
	if cfg, err := b.Config("#rt@node.example", "alice@h"); err != nil || string(cfg) != `{"k":1}` {
		t.Fatalf("configured bare, read in the realm form: %s %v", cfg, err)
	}
	for _, r := range b.List("alice@h", protocol.KindAgent) {
		if r.Name == "#rt" || r.Name == "#tg@node.example" {
			t.Fatalf("a write through the other spelling made the record %s", r.Name)
		}
	}
	var minted string
	if _, err := b.IssueFor("alice@h", "#tg@node.example", func(name string, _ ports.CredentialPair) (string, error) { minted = name; return "t", nil }); err != nil || minted != "#tg" {
		t.Fatalf("credential for the realm form minted for %q: %v", minted, err)
	}
	for asked, held := range map[string]string{"#tg@node.example": "#tg", "#rt": "#rt@node.example", "#tg@other.example": "#tg@other.example"} {
		if got := b.LockRecordOf(asked); got != held {
			t.Fatalf("lock namespace of %s is %s, want %s", asked, got, held)
		}
	}
	if live, may := b.LockAccess("alice@h", b.LockRecordOf("#rt")); !live || !may {
		t.Fatalf("the bare spelling's lock: live %v may %v", live, may)
	}
}

func TestAnAllowEntryNamesTheCallerInEitherSpelling(t *testing.T) {
	b := spellingFixture(t)
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#gate", Owner: "alice@h", Allow: []string{"#tg@node.example", "#rt"}}); err != nil {
		t.Fatal(err)
	}
	for _, from := range []string{"#tg", "#rt@node.example"} {
		if err := b.MaySend(from, "#gate"); err != nil {
			t.Fatalf("%s refused by an allow entry in its other spelling: %v", from, err)
		}
	}
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#far", Owner: "alice@h", Allow: []string{"#tg@other.example"}}); err != nil {
		t.Fatal(err)
	}
	if err := b.MaySend("#tg", "#far"); !errors.Is(err, ErrNotAllow) {
		t.Fatalf("a foreign realm's allow entry admitted this node's #tg: %v", err)
	}
}

func TestTheSecondSpellingOfARecordIsRefusedNamingBoth(t *testing.T) {
	b := spellingFixture(t)
	for asked, held := range map[string]string{"#tg@node.example": "#tg", "#rt": "#rt@node.example"} {
		_, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: asked, Owner: "alice@h"})
		if !errors.Is(err, ErrExists) || !strings.Contains(err.Error(), asked+" is already registered as "+held) {
			t.Fatalf("register %s beside %s: %v", asked, held, err)
		}
	}
}

func TestAUsersSecondSpellingIsRefusedAndAnEditReachesIt(t *testing.T) {
	b := spellingFixture(t)
	if _, err := b.SetUser("owner@h", protocol.User{Name: "bob"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetUser("owner@h", protocol.User{Name: "bob@node.example"}, true); !errors.Is(err, ErrExists) || !strings.Contains(err.Error(), "bob@node.example is already registered as bob") {
		t.Fatalf("a user's second spelling: %v", err)
	}
	if u, err := b.SetUser("owner@h", protocol.User{Name: "bob@node.example", Status: protocol.StatusInactive}, false); err != nil || u.Name != "bob" {
		t.Fatalf("an edit through the other spelling: %q %v", u.Name, err)
	}
	if _, ok := b.records["bob@node.example"]; ok {
		t.Fatal("an edit through the other spelling made a second user")
	}
}

// Two records that already hold both spellings, as a realm change can leave
// them, are never merged: each spelling finds its own.
func TestAnExistingPairKeepsItsOwnRecords(t *testing.T) {
	b, _ := busSetupFixture(t)
	for _, name := range []string{"#p", "#p@later.example"} {
		if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: name, Owner: "alice@h", Allow: []string{"alice@h"}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Configure(DaemonAgent, "owner@h", []byte(`{"realm":"later.example"}`)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"#p", "#p@later.example"} {
		if r, ok := b.Lookup("alice@h", name); !ok || r.Name != name {
			t.Fatalf("%s found %q %v", name, r.Name, ok)
		}
		if got := b.LockRecordOf(name); got != name {
			t.Fatalf("%s locks as %s", name, got)
		}
	}
}

// A node with no realm pairs nothing.
func TestNoRealmMeansNoOtherSpelling(t *testing.T) {
	b := ownerFixture(t)
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#e", Owner: "alice@h", Allow: []string{"alice@h"}}); err != nil {
		t.Fatal(err)
	}
	if b.Realm() != "" {
		t.Fatalf("fixture has a realm: %q", b.Realm())
	}
	if _, ok := b.Lookup("alice@h", "#e@h"); ok {
		t.Fatal("a realm form found a bare record on a node with no realm")
	}
}

// A realm a directory backs is enrolled, not registered: a bare record is not
// its name in that realm, and registering a new name in it is still refused.
func TestADirectoryBackedRealmPairsNothing(t *testing.T) {
	b := spellingFixture(t)
	b.Directories(map[string]ports.Directory{"node.example": &countingDirectory{}}, nil)
	if _, ok := b.Lookup("alice@h", "#tg@node.example"); ok {
		t.Fatal("a bare record answered for a name a directory vouches for")
	}
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#new@node.example", Owner: "alice@h"}); !errors.Is(err, ErrEnrol) {
		t.Fatalf("a new name in a vouched realm registered: %v", err)
	}
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#tg@node.example", Owner: "alice@h"}); !errors.Is(err, ErrEnrol) {
		t.Fatalf("the realm form of a bare record registered in a vouched realm: %v", err)
	}
}
