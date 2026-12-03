package core

import (
	"testing"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// H3: a mounted record is bound to its mount. It is owned by the mount's
// current Owner, and it is of the remote the mount pointed at when it was
// listed: a mount deleted, or pointed at another remote, takes its records
// and their grants with it; a new pin or token is the same remote.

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
}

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
