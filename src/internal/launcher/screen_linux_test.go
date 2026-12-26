package launcher

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// What the tests with a terminal ask of the system, each way here and on a Mac.

// terminalOf is the name of the terminal whose other end is keys, ready to open.
func terminalOf(keys int) (string, error) {
	if err := unix.IoctlSetPointerInt(keys, unix.TIOCSPTLCK, 0); err != nil {
		return "", err
	}
	n, err := unix.IoctlGetInt(keys, unix.TIOCGPTN)
	return "/dev/pts/" + strconv.Itoa(n), err
}

// bornSays has a shell say when it started, as born tells it of its pid.
const bornSays = "cut -d' ' -f22 /proc/$$/stat"

func born(pid int) string {
	stat := stateOf(pid)
	if fields := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:]); len(fields) > 19 {
		return fields[19]
	}
	return ""
}

func ofProcess(pid int, file string) string {
	text, _ := os.ReadFile(fmt.Sprintf("/proc/%d/%s", pid, file))
	return strings.TrimSpace(string(text))
}

// programOf is the name of what pid runs, commandLine all of it, "" once it is gone.
func programOf(pid int) string   { return ofProcess(pid, "comm") }
func commandLine(pid int) string { return ofProcess(pid, "cmdline") }
func stateOf(pid int) string     { return ofProcess(pid, "stat") }
