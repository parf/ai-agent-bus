package loopback

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// Listener is one socket of the kernel's list.
type Listener struct {
	UID   int
	Inode string
}

// Listeners are those that can take a connection to that address: at the address
// itself, which the kernel prefers, and only without one there at a wildcard that
// covers it. One that cannot be read is an error.
func Listeners(at netip.AddrPort) ([]Listener, error) {
	tables := ""
	for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		text, err := os.ReadFile(file)
		if os.IsNotExist(err) && file == "/proc/net/tcp6" {
			continue // a machine without IPv6
		} else if err != nil {
			return nil, err
		}
		tables += string(text)
	}
	return listening(tables, at)
}

func listening(tables string, at netip.AddrPort) (exact []Listener, err error) {
	var wild []Listener
	for line := range strings.Lines(tables) {
		fields := strings.Fields(line)
		if len(fields) < 10 || fields[3] != "0A" {
			continue
		}
		address, port, _ := strings.Cut(fields[1], ":")
		that := kernelAddr(address)
		if n, err := strconv.ParseUint(port, 16, 16); err != nil || uint16(n) != at.Port() || !covers(that, at.Addr()) {
			continue
		}
		uid, err := strconv.Atoi(fields[7])
		if err != nil {
			return nil, err
		}
		if one := (Listener{uid, fields[9]}); that.IsValid() && that.IsUnspecified() {
			wild = append(wild, one)
		} else {
			exact = append(exact, one)
		}
	}
	if len(exact) > 0 {
		return exact, nil
	}
	return wild, nil
}

func owners(_ context.Context, at netip.AddrPort) (uids []int, err error) {
	all, err := Listeners(at)
	for _, l := range all {
		uids = append(uids, l.UID)
	}
	return uids, err
}

// covers says whether a listener at that address can take a connection meant for
// ours. An IPv6 wildcard counts for IPv4 too: whether it is for IPv6 only is not
// known here. An address that makes no sense counts.
func covers(that, ours netip.Addr) bool {
	if !that.IsValid() {
		return true
	}
	if that.Is4() && ours.Is6() {
		return false
	}
	that = that.Unmap()
	return that == ours || that.IsUnspecified()
}

// kernelAddr reads an address of /proc/net/tcp: words in the machine's own order.
func kernelAddr(text string) netip.Addr {
	b, err := hex.DecodeString(text)
	if err != nil || len(b)%4 != 0 {
		return netip.Addr{}
	}
	for i := 0; i < len(b); i += 4 {
		binary.NativeEndian.PutUint32(b[i:], binary.BigEndian.Uint32(b[i:]))
	}
	addr, _ := netip.AddrFromSlice(b)
	return addr
}
