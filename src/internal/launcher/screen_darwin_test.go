package launcher

import (
	"bytes"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// What the tests with a terminal ask of the system, each way here and on Linux.

// terminalOf is the name of the terminal whose other end is keys, ready to open.
func terminalOf(keys int) (string, error) {
	var name [128]byte // as large as TIOCPTYGNAME says
	for _, c := range []struct {
		ask uintptr
		to  unsafe.Pointer
	}{{unix.TIOCPTYGRANT, nil}, {unix.TIOCPTYUNLK, nil}, {unix.TIOCPTYGNAME, unsafe.Pointer(&name)}} {
		if _, _, err := syscall.Syscall(syscall.SYS_IOCTL, uintptr(keys), c.ask, uintptr(c.to)); err != 0 {
			return "", err
		}
	}
	return string(name[:bytes.IndexByte(name[:], 0)]), nil
}

// bornSays has a shell say when it started, as born tells it of its pid.
const bornSays = "TZ=UTC LC_ALL=C /bin/ps -o lstart= -p $$"

func born(pid int) string { return ofProcess(pid, "lstart=") }

func ofProcess(pid int, what string) string {
	cmd := exec.Command("/bin/ps", "-o", what, "-p", strconv.Itoa(pid))
	cmd.Env = []string{"TZ=UTC", "LC_ALL=C"}
	text, _ := cmd.Output()
	return strings.TrimSpace(string(text))
}

// programOf is the name of what pid runs, commandLine all of it, "" once it is gone.
func programOf(pid int) string   { return ofProcess(pid, "ucomm=") }
func commandLine(pid int) string { return ofProcess(pid, "args=") }
func stateOf(pid int) string     { return ofProcess(pid, "state=") }
