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

func readUpTo(path string, most int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	text, err := io.ReadAll(io.LimitReader(f, most))
	return string(text), err
}
