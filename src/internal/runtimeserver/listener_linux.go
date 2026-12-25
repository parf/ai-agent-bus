package runtimeserver

import (
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// listens asks the kernel, not whoever answers there, whether child or a process
// it started listens at that address. Nobody listening yet is no error; somebody
// else, or somebody who cannot be told, is.
func listens(at netip.AddrPort, child int) (bool, error) {
	sockets := map[string]bool{}
	for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		text, err := os.ReadFile(file)
		if os.IsNotExist(err) && file == "/proc/net/tcp6" {
			continue // a machine without IPv6
		} else if err != nil {
			return false, err
		}
		for line := range strings.Lines(string(text)) {
			fields := strings.Fields(line)
			if len(fields) < 10 || fields[3] != "0A" {
				continue
			}
			address, port, _ := strings.Cut(fields[1], ":")
			if n, err := strconv.ParseUint(port, 16, 16); err == nil && uint16(n) == at.Port() && covers(kernelAddr(address), at.Addr()) {
				sockets["socket:["+fields[9]+"]"] = true
			}
		}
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
