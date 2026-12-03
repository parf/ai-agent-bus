package core

import (
	"errors"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// H3: a mounted record follows its mount, in the mount's own write. It is
// owned by the mount's current Owner; a mount deleted, or pointed at another
// remote, takes its records and their grants with it, and an alias change
// the records it remaps; a new pin or token is the same remote. Nothing is
// stored on the record to say so.

// grantedListing lists remoteListing on m and grants ann #g:mail@a.
func grantedListing(t *testing.T, b *Bus, m ports.Mount) {
	t.Helper()
	b.MountListed(m, remoteListing)
	allow := []string{"ann"}
	if _, err := b.Manage("boss", Management{Name: "#g:mail@a", Allow: &allow}); err != nil {
		t.Fatal(err)
	}
}

func TestAMountedRecordIsOwnedByItsMountsOwner(t *testing.T) {
	b, up, m, _ := listedBus(t)
	grantedListing(t, b, m)
	owner := "nxt"
	if _, err := b.Manage("boss", Management{Name: "mount/g", Owner: &owner}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"#g:mail@a", "g:jobs@a"} {
		if r := b.records[name]; r.Owner != "nxt" {
			t.Errorf("%s is %s's after mount/g went to nxt", name, r.Owner)
		}
	}
	if r := b.records["#g:mail@a"]; len(r.Allow) != 1 {
		t.Errorf("the new Owner lost the grant: %v", r.Allow)
	}
	b.MountListed(up.held(t)[0], append(remoteListing, ports.Listed{Name: "#late@a", Kind: protocol.KindAgent}))
	if r := b.records["#g:late@a"]; r.Owner != "nxt" {
		t.Errorf("a record listed after the transfer is %s's", r.Owner)
	}
	// Directly, a mounted record changes no Owner.
	if _, err := b.Manage("nxt", Management{Name: "#g:mail@a", Owner: &owner}); !errors.Is(err, ErrNotOwner) || !strings.Contains(err.Error(), "its Owner is always its mount's") {
		t.Errorf("a direct transfer of #g:mail@a: %v", err)
	}
}

// A mount's record that could not be valid under the new Owner refuses the
// mount's transfer whole.
func TestAMountsTransferMovesItsRecordsAsATransferWould(t *testing.T) {
	b, _, m, _ := listedBus(t)
	b.MountListed(m, remoteListing)
	personal, allow := []string{"personal"}, []string{"#helper"}
	if _, err := b.Manage("boss", Management{Name: "g:jobs@a", Tags: &personal, Allow: &allow}); err != nil {
		t.Fatal(err)
	}
	owner := "nxt"
	if _, err := b.Manage("boss", Management{Name: "mount/g", Owner: &owner}); !errors.Is(err, ErrPersonal) {
		t.Fatalf("a transfer boss's Personal g:jobs@a cannot follow: %v", err)
	}
	for _, name := range []string{"mount/g", "#g:mail@a", "g:jobs@a"} {
		if r := b.records[name]; r.Owner != "boss" {
			t.Errorf("the refused transfer moved %s to %s", name, r.Owner)
		}
	}
	shared := []string{}
	if _, err := b.Manage("boss", Management{Name: "g:jobs@a", Tags: &shared}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Manage("boss", Management{Name: "mount/g", Owner: &owner}); err != nil {
		t.Fatal(err)
	}
}

// A transfer is checked against the cohort it leaves, whatever order the
// records sort in. Stored records that name mounted ones, which no write or
// import makes any more but a load keeps, are the case: two Personal
// records that name each other both follow, and the old Owner's Personal
// record that named one loses it.
func TestAMountsTransferChecksTheCohortItLeaves(t *testing.T) {
	b, _, m, _ := listedBus(t)
	b.MountListed(m, []ports.Listed{{Name: "#a@a", Kind: protocol.KindAgent}, {Name: "#z@a", Kind: protocol.KindAgent}})
	if _, err := b.Register(protocol.Record{Name: "#notes", Owner: "boss", Tags: []string{"personal"}}); err != nil {
		t.Fatal(err)
	}
	stored := map[string]string{"#g:a@a": "#g:z@a", "#g:z@a": "#g:a@a", "#notes": "#g:a@a"}
	b.mu.Lock()
	for name, names := range stored {
		r := b.records[name]
		r.Tags, r.Allow = []string{"personal"}, []string{names}
		b.setRecord(name, r)
	}
	if err := b.commit(); err != nil {
		b.mu.Unlock()
		t.Fatal(err)
	}
	b.mu.Unlock()
	owner := "nxt"
	if _, err := b.Manage("boss", Management{Name: "mount/g", Owner: &owner}); err != nil {
		t.Fatalf("records that name each other cannot follow together: %v", err)
	}
	for _, name := range []string{"#g:a@a", "#g:z@a"} {
		if r := b.records[name]; r.Owner != "nxt" || len(r.Allow) != 1 {
			t.Errorf("%s is %s's with allow %v", name, r.Owner, r.Allow)
		}
	}
	if r := b.records["#notes"]; len(r.Allow) != 0 {
		t.Errorf("boss's Personal #notes still admits the re-owned #g:a@a: %v", r.Allow)
	}
}

// A new address is another remote; the same one written otherwise is not.
func TestAMountPointedElsewhereLosesItsRecordsAndGrants(t *testing.T) {
	b, up, m, j := listedBus(t)
	grantedListing(t, b, m)
	// The same remote, written another way, keeps them.
	same := "https://REMOTE.example:7777/"
	if _, err := b.Manage("boss", Management{Name: "mount/g", Addr: &same}); err != nil {
		t.Fatal(err)
	}
	if got := mounted(b); len(got) != 2 {
		t.Fatalf("the same remote written another way wiped them: %v", got)
	}
	other := "https://other.example:7777"
	if _, err := b.Manage("boss", Management{Name: "mount/g", Addr: &other}); err != nil {
		t.Fatal(err)
	}
	if got := mounted(b); len(got) != 0 {
		t.Errorf("pointed at another remote, the mount keeps %v", got)
	}
	if !j.has("mount g points at another remote: removed 2 mounted records and 1 grants") {
		t.Errorf("the wipe is not journalled: %q", j.lines)
	}
	b.MountListed(up.held(t)[0], remoteListing)
	if r, ok := b.records["#g:mail@a"]; !ok || len(r.Allow) != 0 {
		t.Errorf("the new remote's #g:mail@a inherits %v (exists %v)", r.Allow, ok)
	}
}

// failingStore refuses every commit while fail is set.
type failingStore struct {
	ports.Store
	fail bool
}

func (f *failingStore) Commit(c ports.Change) error {
	if f.fail {
		return errors.New("sentinel-store-down")
	}
	return f.Store.Commit(c)
}

// A re-point the store refuses changes neither the mount nor its records:
// they are one write.
func TestARepointThatDoesNotCommitChangesNothing(t *testing.T) {
	b, up, m, j := listedBus(t)
	grantedListing(t, b, m)
	f := &failingStore{Store: b.store, fail: true}
	b.store = f
	other := "https://other.example:7777"
	if _, err := b.Manage("boss", Management{Name: "mount/g", Addr: &other}); err == nil {
		t.Fatal("the re-point committed through a store that refuses")
	}
	if r := b.records["mount/g"]; r.Addr != mountAddr {
		t.Errorf("the mount moved to %s", r.Addr)
	}
	if r, ok := b.records["#g:mail@a"]; !ok || len(r.Allow) != 1 {
		t.Errorf("its record or grant went with the refused write: %+v", r)
	}
	if got := up.held(t); len(got) != 1 || got[0] != m {
		t.Errorf("the upstream holds %+v after a write that did not commit", got)
	}
	if j.has("removed") {
		t.Errorf("a wipe that did not commit was journalled: %q", j.lines)
	}
}

// An alias edit takes each record that would now show another remote
// record, and keeps the rest.
func TestAnAliasEditTakesTheRecordsItRemaps(t *testing.T) {
	b, up, m, j := listedBus(t)
	b.MountListed(m, append(remoteListing, ports.Listed{Name: "#other@a", Kind: protocol.KindAgent}))
	allow := []string{"ann"}
	for _, name := range []string{"#g:mail@a", "#g:other@a", "g:jobs@a"} {
		if _, err := b.Manage("boss", Management{Name: name, Allow: &allow}); err != nil {
			t.Fatal(err)
		}
	}
	configureMount(t, b, up, map[string]any{MountAliasesKey: map[string]string{"#other@a": "#g:mail@a"}})
	if got := mounted(b); len(got) != 1 || got[0] != "g:jobs@a" {
		t.Errorf("after the alias, the mount keeps %v; want g:jobs@a alone", got)
	}
	if !j.has("mount g changed its aliases: removed 2 mounted records and 2 grants") {
		t.Errorf("the wipe is not journalled: %q", j.lines)
	}
}

// A mounted queue holds no configuration, so its grant edit is valid and it
// survives a restart as it was.
func TestAMountedQueueKeepsItsGrantAcrossARestart(t *testing.T) {
	b, _, m, _ := listedBus(t)
	b.MountListed(m, remoteListing)
	allow := []string{"ann"}
	if _, err := b.Manage("boss", Management{Name: "g:jobs@a", Allow: &allow}); err != nil {
		t.Fatalf("a grant on a mounted queue: %v", err)
	}
	saved, err := b.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	back := New()
	j := &reports{}
	back.Journal(j)
	if err := back.Restore(saved); err != nil {
		t.Fatal(err)
	}
	if r, ok := back.records["g:jobs@a"]; !ok || len(r.Allow) != 1 || len(r.Config) != 0 {
		t.Errorf("after a restart g:jobs@a is %+v (exists %v); ignored %v, journal %q", r, ok, back.ignored, j.lines)
	}
}

func TestANewPinOrTokenKeepsTheMountsRecords(t *testing.T) {
	b, up, m, j := listedBus(t)
	grantedListing(t, b, m)
	configureMount(t, b, up, map[string]any{MountPinKey: "sha256:ab"})
	if _, err := b.SetSecret("mount/g", "boss", "MOUNT_TOKEN=sentinel-two"); err != nil {
		t.Fatal(err)
	}
	if r, ok := b.records["#g:mail@a"]; !ok || len(r.Allow) != 1 {
		t.Errorf("a new pin and token lost #g:mail@a or its grant: %+v", r)
	}
	if j.has("removed") {
		t.Errorf("a wipe was journalled: %q", j.lines)
	}
}

// Deleting a mount deletes its records and their grants, and a mount of the
// same name created anew inherits none of them.
func TestADeletedMountTakesItsRecordsAndGrants(t *testing.T) {
	b, up, m, j := listedBus(t)
	grantedListing(t, b, m)
	if err := b.Unregister("mount/g", "boss"); err != nil {
		t.Fatal(err)
	}
	if got := mounted(b); len(got) != 0 {
		t.Errorf("a deleted mount leaves %v", got)
	}
	if !j.has("mount g is gone: removed 2 mounted records and 1 grants") {
		t.Errorf("the wipe is not journalled: %q", j.lines)
	}
	recreateMount(t, b)
	b.MountListed(up.held(t)[0], remoteListing)
	if r, ok := b.records["#g:mail@a"]; !ok || len(r.Allow) != 0 {
		t.Errorf("the new mount's #g:mail@a inherits %v (exists %v)", r.Allow, ok)
	}
}

// recreateMount registers mount/g again, as mountBus did.
func recreateMount(t *testing.T, b *Bus) {
	t.Helper()
	if _, err := b.Register(protocol.Record{Name: "mount/g", Owner: "boss", Kind: protocol.KindService, Addr: mountAddr, Proto: MountProtocol}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetSecret("mount/g", "boss", "MOUNT_TOKEN=sentinel-one"); err != nil {
		t.Fatal(err)
	}
}

// H3(c): a listing fetched for a mount, arriving after the mount is deleted
// and created anew with the same address, pin and token, is the old mount's
// and creates nothing.
func TestALateListingOfADeletedMountIsDropped(t *testing.T) {
	b, up, m, _ := listedBus(t)
	if err := b.Unregister("mount/g", "boss"); err != nil {
		t.Fatal(err)
	}
	recreateMount(t, b)
	now := up.held(t)
	if len(now) != 1 || now[0].Gen == m.Gen {
		t.Fatalf("the new mount/g is held as %+v, the old as %+v", now, m)
	}
	b.MountListed(m, remoteListing)
	if got := mounted(b); len(got) != 0 {
		t.Errorf("the deleted mount's late listing created %v", got)
	}
	b.MountListed(now[0], remoteListing)
	if got := mounted(b); len(got) != 2 {
		t.Errorf("the new mount's listing created %v", got)
	}
}
