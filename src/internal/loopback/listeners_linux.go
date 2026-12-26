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
	all, err := asked(at.Port())
	if err != nil { // a system that does not answer it
		if all, err = listed(at.Port()); err != nil {
			return nil, err
		}
	}
	return taking(all, at.Addr()), nil
}

// socket is a listener and its address, none if that makes no sense.
type socket struct {
	address netip.Addr
	Listener
}

// A test has others.
var (
	asked, listed = ask, list
	tcp, tcp6     = "/proc/net/tcp", "/proc/net/tcp6"
)

// list reads the kernel's whole lists, with every connection of the machine.
func list(port uint16) ([]socket, error) {
	tables := ""
	for _, file := range []string{tcp, tcp6} {
		text, err := os.ReadFile(file)
		if os.IsNotExist(err) && file == tcp6 {
			continue // a machine without IPv6
		} else if err != nil {
			return nil, err
		}
		tables += string(text)
	}
	return listening(tables, port)
}

func listening(tables string, port uint16) (all []socket, err error) {
	for line := range strings.Lines(tables) {
		fields := strings.Fields(line)
		if len(fields) < 10 || fields[3] != "0A" {
			continue
		}
		address, its, _ := strings.Cut(fields[1], ":")
		if n, err := strconv.ParseUint(its, 16, 16); err != nil || uint16(n) != port {
			continue
		}
		uid, err := strconv.Atoi(fields[7])
		if err != nil {
			return nil, err
		}
		all = append(all, socket{kernelAddr(address), Listener{uid, fields[9]}})
	}
	return all, nil
}

func taking(all []socket, at netip.Addr) (exact []Listener) {
	var wild []Listener
	for _, s := range all {
		if !covers(s.address, at) {
			continue
		}
		if s.address.IsValid() && s.address.IsUnspecified() {
			wild = append(wild, s.Listener)
		} else {
			exact = append(exact, s.Listener)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return wild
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
