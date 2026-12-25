package runtimeserver

import (
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/parf/ai-agent-bus/internal/loopback"
)

// listens asks the kernel, not whoever answers there, whether child or a process
// it started listens at that address. Nobody listening yet is no error; somebody
// else, or somebody who cannot be told, is.
func listens(at netip.AddrPort, child int) (bool, error) {
	listeners, err := loopback.Listeners(at)
	if err != nil {
		return false, err
	}
	sockets := map[string]bool{}
	for _, l := range listeners {
		sockets["socket:["+l.Inode+"]"] = true
	}
	if len(sockets) == 0 {
		return false, nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	owners, parents, found := map[int]bool{}, map[int]int{}, map[string]bool{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		dir := "/proc/" + entry.Name()
		stat, _ := os.ReadFile(dir + "/stat") // "" once it has ended
		if fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:])); len(fields) > 1 {
			parents[pid], _ = strconv.Atoi(fields[1])
		}
		files, _ := os.ReadDir(dir + "/fd") // another account's cannot be read
		for _, file := range files {
			if to, _ := os.Readlink(dir + "/fd/" + file.Name()); sockets[to] {
				owners[pid], found[to] = true, true
			}
		}
	}
	if len(found) != len(sockets) || !descends(owners, parents, child) {
		return false, foreign(at)
	}
	return true, nil
}
