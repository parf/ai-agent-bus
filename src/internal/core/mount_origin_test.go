package core

import (
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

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
