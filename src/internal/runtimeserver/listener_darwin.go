package runtimeserver

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"strings"
	"time"
)

// listens asks the kernel, not whoever answers there, whether child or a process
// it started listens on that port. Nobody listening yet is no error; somebody
// else, on any address of the port, is.
func listens(at netip.AddrPort, child int) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	listing, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", fmt.Sprintf("-iTCP:%d", at.Port()), "-sTCP:LISTEN", "-t").Output()
	var ended *exec.ExitError
	if errors.As(err, &ended) && ended.ExitCode() == 1 && len(listing) == 0 && len(ended.Stderr) == 0 {
		return false, nil
	} else if err != nil {
		return false, foreign(at)
	}
	table, err := exec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,ppid=").Output()
	if err != nil {
		return false, foreign(at)
	}
	owners, parents := map[int]bool{}, map[int]int{}
	for line := range strings.Lines(string(listing)) {
		var pid int
		if _, err := fmt.Sscan(line, &pid); err != nil {
			return false, foreign(at)
		}
		owners[pid] = true
	}
	for line := range strings.Lines(string(table)) {
		var pid, parent int
		if _, err := fmt.Sscan(line, &pid, &parent); err == nil {
			parents[pid] = parent
		}
	}
	if !descends(owners, parents, child) {
		return false, foreign(at)
	}
	return true, nil
}
