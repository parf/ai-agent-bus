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

// A name stored inside a record — a deliver-to term — is stored as the
// record it names is registered, so a fan-out reaches that record's inbox and
// removal through either spelling finds it.
func TestADeliverToTermIsStoredAsTheRecordIsRegistered(t *testing.T) {
	b := spellingFixture(t)
	if _, err := b.Register(protocol.Record{Kind: protocol.KindPubSub, Name: "news", Owner: "alice@h", Allow: []string{"*"}}); err != nil {
		t.Fatal(err)
	}
	r, err := b.Manage("alice@h", Management{Name: "news@node.example", Subs: &[]string{"#rt", "#tg@node.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.Subs, ",") != "#rt@node.example,#tg" {
		t.Fatalf("deliver-to stored %v", r.Subs)
	}
	if _, err := b.Send(protocol.Envelope{From: "alice@h", To: "news@node.example", Body: "fan"}); err != nil {
		t.Fatal(err)
	}
	for _, read := range []string{"#rt", "#tg@node.example"} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		got, err := b.ConsumeAs(ctx, "alice@h", read, "", "", false, false)
		cancel()
		if err != nil || got.Body != "fan" {
			t.Fatalf("%s missed the fan-out: %q %v", read, got.Body, err)
		}
	}
	if r, err = b.RemoveRecipient("alice@h", "news", "#rt"); err != nil || strings.Join(r.Subs, ",") != "#tg" {
		t.Fatalf("removing #rt by its bare spelling left %v (%v)", r.Subs, err)
	}
	b.mu.Lock()
	defer b.unlock()
	for _, stray := range []string{"#rt", "#tg@node.example", "news@node.example"} {
		if _, made := b.inboxes[stray]; made {
			t.Fatalf("an inbox was made under the other spelling %s", stray)
		}
	}
}

// Users are never paired: `bob` and `bob@node.example` are two people, as
// docs/01-identity-and-authority.md#names says. Pairing them is an owner
// decision, not a side effect.
func TestAUsersTwoSpellingsStaySeparate(t *testing.T) {
	b := spellingFixture(t)
	if _, err := b.SetUser("owner@h", protocol.User{Name: "carol"}, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Lookup("owner@h", "carol@node.example"); ok {
		t.Fatal("a user's realm form found the bare user")
	}
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#door", Owner: "alice@h", Allow: []string{"carol@node.example"}}); err != nil {
		t.Fatal(err)
	}
	if err := b.MaySend("carol", "#door"); !errors.Is(err, ErrNotAllow) {
		t.Fatalf("an allow entry for carol@node.example admitted carol: %v", err)
	}
	for _, name := range []string{"bob", "bob@node.example"} {
		if _, err := b.SetUser("owner@h", protocol.User{Name: name}, true); err != nil {
			t.Fatalf("user %s: %v", name, err)
		}
		if r, ok := b.Lookup("owner@h", name); !ok || r.Name != name {
			t.Fatalf("%s found %q %v", name, r.Name, ok)
		}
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
	// An allow entry names the record that holds that exact spelling.
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#only", Owner: "alice@h", Allow: []string{"#p@later.example"}}); err != nil {
		t.Fatal(err)
	}
	if err := b.MaySend("#p@later.example", "#only"); err != nil {
		t.Fatalf("the named spelling refused: %v", err)
	}
	if err := b.MaySend("#p", "#only"); !errors.Is(err, ErrNotAllow) {
		t.Fatalf("the other record of a pair was admitted by its twin's entry: %v", err)
	}
}

// A node with no realm pairs nothing.
// An instance that itself ends in "@comfi.com" never pairs: bare, it would be
// a name in realm comfi.com, another realm's record.
// End to end: with only the other realm's record registered, a send to this
// node's name whose instance ends in "@comfi.com" reaches nobody, and the
// other record's inbox stays empty; the reverse holds too.
func TestASendToAnInstanceEndingInARealmNeverReachesTheOtherRealmsRecord(t *testing.T) {
	for _, c := range []struct{ held, asked string }{
		{"#imap/parf@comfi.com", "#imap/parf@comfi.com@node.example"},
		{"#imap/parf@comfi.com@node.example", "#imap/parf@comfi.com"},
	} {
		b := spellingFixture(t)
		if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: c.held, Owner: "alice@h", Allow: []string{"alice@h"}}); err != nil {
			t.Fatal(err)
		}
		if sent, err := b.Send(protocol.Envelope{From: "alice@h", To: c.asked, Body: "x"}); !errors.Is(err, ErrUnknown) {
			t.Fatalf("a send to %s, with only %s registered, was taken as %s: %v", c.asked, c.held, sent.To, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		got, err := b.ConsumeAs(ctx, "alice@h", c.held, "", "", false, false)
		cancel()
		if err == nil {
			t.Fatalf("%s received %q sent to %s", c.held, got.Body, c.asked)
		}
	}
}

func TestAnInstanceEndingInARealmNeverPairsWithAnotherRealmsName(t *testing.T) {
	b := spellingFixture(t)
	local, foreign := "#imap/parf@comfi.com@node.example", "#imap/parf@comfi.com"
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: local, Owner: "alice@h", Allow: []string{"alice@h"}}); err != nil {
		t.Fatal(err)
	}
	if r, ok := b.Lookup("alice@h", foreign); ok {
		t.Fatalf("%s found this node's %s", foreign, r.Name)
	}
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: foreign, Owner: "alice@h", Allow: []string{"alice@h"}}); err != nil {
		t.Fatalf("the other realm's name was refused as a second spelling: %v", err)
	}
	if r, ok := b.Lookup("alice@h", local); !ok || r.Name != local {
		t.Fatalf("%s found %q %v", local, r.Name, ok)
	}
	b.mu.Lock()
	defer b.unlock()
	for _, name := range []string{local, foreign} {
		if alt := b.otherSpelling(name); alt != "" {
			t.Fatalf("%s pairs with %s", name, alt)
		}
	}
	if alt := b.otherSpelling("#tg@node.example"); alt != "#tg" {
		t.Fatalf("an ordinary own-realm name no longer pairs: %q", alt)
	}
}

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

// Maintainer lists and group membership compare the exact spelling: the
// other spelling is denied, never granted (an accepted limit, see
// docs/01-identity-and-authority.md#names).
func TestMaintainersAndMembersFailClosedOnTheOtherSpelling(t *testing.T) {
	b := spellingFixture(t)
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#kept", Owner: "alice@h", Maintainers: protocol.MaintainerList{"#rt@node.example"}}); err != nil {
		t.Fatalf("maintainer list: %v", err)
	}
	if _, err := b.Configure("#kept", "#rt@node.example", []byte(`{"k":1}`)); err != nil {
		t.Fatalf("the listed spelling may not maintain: %v", err)
	}
	if _, err := b.Configure("#kept", "#rt", []byte(`{"k":2}`)); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("the other spelling of a maintainer was granted: %v", err)
	}
	// Written in the other spelling, a member is refused, naming the record.
	if err := b.SetGroup("alice@h", "@crew", []string{"#rt"}); !errors.Is(err, ErrBadName) || !strings.Contains(err.Error(), "#rt is registered as #rt@node.example") {
		t.Fatalf("a member in its other spelling: %v", err)
	}
	if err := b.SetGroup("alice@h", "@crew", []string{"#tg"}); err != nil {
		t.Fatalf("group: %v", err)
	}
	if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: "#club", Owner: "alice@h", Allow: []string{"@crew"}}); err != nil {
		t.Fatal(err)
	}
	if err := b.MaySend("#tg", "#club"); err != nil {
		t.Fatalf("the member spelling refused: %v", err)
	}
	if err := b.MaySend("#tg@node.example", "#club"); !errors.Is(err, ErrNotAllow) {
		t.Fatalf("the other spelling of a member was granted: %v", err)
	}
}

func TestAScheduleIsHeldTargetedAndFiredUnderEitherSpelling(t *testing.T) {
	b, _, _ := schedFixture(t) // realm node.example, with a schedule store
	for _, name := range []string{"#tg", "#rt@node.example"} {
		if _, err := b.Register(protocol.Record{Kind: protocol.KindAgent, Name: name, Owner: "alice@h", Allow: []string{"alice@h"}}); err != nil {
			t.Fatal(err)
		}
	}
	// Each holder and each target is named by the spelling its record was not registered under.
	for _, c := range []struct{ holder, listed, target, held string }{
		{"#tg@node.example", "#tg", "#rt", "#rt@node.example"},
		{"#rt", "#rt@node.example", "#tg@node.example", "#tg"},
	} {
		v, _, err := b.ScheduleAdd("alice@h", c.holder, ScheduleRequest{In: "90s", Target: c.target, Body: c.target})
		if err != nil {
			t.Fatalf("schedule on %s to %s: %v", c.holder, c.target, err)
		}
		if v.Target != c.held {
			t.Fatalf("target %s was stored as %q, want %s", c.target, v.Target, c.held)
		}
		list, err := b.ScheduleList("alice@h", c.listed)
		if err != nil || len(list) != 1 || list[0].ID != v.ID {
			t.Fatalf("schedule held on %s is not listed under %s: %+v %v", c.holder, c.listed, list, err)
		}
		if o, err := b.ScheduleRun("alice@h", v.ID); err != nil || o.Outcome != "sent" {
			t.Fatalf("firing to %s: %+v %v", c.target, o, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		got, err := b.ConsumeAs(ctx, "alice@h", c.held, "", "", false, false)
		cancel()
		if err != nil || got.To != c.held || got.Body != c.target || got.Schedule == nil || got.Schedule.By != "alice@h" {
			t.Fatalf("the firing to %s was not delivered to %s: %+v %v", c.target, c.held, got, err)
		}
	}
}
