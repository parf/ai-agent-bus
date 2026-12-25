package runtimeserver

import (
	"fmt"
	"io"
	"net/netip"
	"os"
)

func foreign(at netip.AddrPort) error {
	return fmt.Errorf("port %d is held by another process; nothing secret was sent there", at.Port())
}

// descends says whether each of owners is child or comes from it. The server may
// have been started by a script.
func descends(owners map[int]bool, parents map[int]int, child int) bool {
	for pid := range owners {
		for seen := map[int]bool{}; pid != child; pid = parents[pid] {
			if pid <= 1 || seen[pid] {
				return false
			}
			seen[pid] = true
		}
	}
	return len(owners) > 0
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

func readUpTo(path string, most int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	text, err := io.ReadAll(io.LimitReader(f, most))
	return string(text), err
}
