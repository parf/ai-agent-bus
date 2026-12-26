package loopback

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"slices"
	"testing"
)

// The kernel gives a connection to the listener at the very address, so another
// account's wildcard beside ours changes nothing. Alone it could have it.
func TestAWildcardCountsOnlyAlone(t *testing.T) {
	row := func(address string, port, uid int, state string) string {
		b := netip.MustParseAddr(address).AsSlice()
		text := ""
		for i := 0; i < len(b); i += 4 {
			text += fmt.Sprintf("%08X", binary.NativeEndian.Uint32(b[i:]))
		}
		return fmt.Sprintf("  0: %s:%04X 00000000:0000 %s 00000000:00000000 00:00000000 00000000 %d 0 7%d 1\n", text, port, state, uid, uid)
	}
	at, six := netip.MustParseAddrPort("127.0.0.1:80"), netip.MustParseAddrPort("[::1]:80")
	for _, c := range []struct {
		what, tables string
		want         []int
		at           netip.AddrPort
	}{
		{"ours beside [::]", row("127.0.0.1", 80, 1, "0A") + row("::", 80, 2, "0A"), []int{1}, at},
		{"ours beside 0.0.0.0", row("0.0.0.0", 80, 2, "0A") + row("127.0.0.1", 80, 1, "0A"), []int{1}, at},
		{"[::] alone", row("::", 80, 2, "0A"), []int{2}, at},
		{"0.0.0.0 alone", row("0.0.0.0", 80, 2, "0A"), []int{2}, at},
		{"two at the address", row("127.0.0.1", 80, 1, "0A") + row("::ffff:127.0.0.1", 80, 2, "0A"), []int{1, 2}, at},
		{"others", row("127.0.0.2", 80, 2, "0A") + row("127.0.0.1", 81, 2, "0A") + row("::1", 80, 2, "0A") + row("127.0.0.1", 80, 2, "01"), nil, at},
		{"one that makes no sense", row("0.0.0.0", 80, 1, "0A") + "0: XYZ:0050 0:0 0A 0:0 0:0 0 2 0 72 1\n", []int{2}, at},
		{"[::1] beside [::]", row("::1", 80, 1, "0A") + row("::", 80, 2, "0A"), []int{1}, six},
		{"[::] alone, for [::1]", row("::", 80, 2, "0A"), []int{2}, six},
		{"IPv4's, for [::1]", row("0.0.0.0", 80, 2, "0A") + row("127.0.0.1", 80, 2, "0A"), nil, six},
	} {
		sockets, err := listening(c.tables, c.at.Port())
		all := taking(sockets, c.at.Addr())
		var got []int
		for _, l := range all {
			got = append(got, l.UID)
			if l.Inode != fmt.Sprintf("7%d", l.UID) {
				t.Errorf("%s: inode %q", c.what, l.Inode)
			}
		}
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, %v", c.what, got, err)
		}
	}
	if _, err := listening("0: 0100007F:0050 0:0 0A 0:0 0:0 0 who 0 72 1\n", 80); err == nil {
		t.Error("an account that makes no sense is taken")
	}
}
