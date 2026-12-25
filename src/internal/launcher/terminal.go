package launcher

import (
	"os"

	"golang.org/x/sys/unix"
)

// terminal is the one that the launcher and Claude share, when there is one.
type terminal struct {
	in, out int // -1: not a terminal
}

func openTerminal(in, out *os.File) terminal {
	fd := func(file *os.File) int {
		if !isTerminal(file) {
			return -1
		}
		return int(file.Fd())
	}
	return terminal{fd(in), fd(out)}
}

func isTerminal(file *os.File) bool {
	_, err := unix.IoctlGetTermios(int(file.Fd()), getMode)
	return err == nil
}

// mode is how the terminal reads now, or nil.
func (t terminal) mode() *unix.Termios {
	if t.in < 0 {
		return nil
	}
	mode, err := unix.IoctlGetTermios(t.in, getMode)
	if err != nil {
		return nil
	}
	return mode
}

// normal undoes what a full-screen program sets, each part harmless where it was
// not set: a frame that was not finished, the other screen, colours, the hidden
// cursor, mouse and focus reports, bracketed paste, and the two ways to report
// keys. With one of those on, Ctrl-C is no signal but text. 1049 and not 1047,
// which Alacritty does not know; the cursor is saved before it, or it would jump
// on a terminal that shows its normal screen.
const normal = "\x1b[?2026l\x1b7\x1b[?1049l\x1b[0m\x1b[?25h\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?1004l\x1b[?2004l\x1b[<u\x1b[>4m"

// restore gives the terminal back as it was before Claude; one that was killed
// has not done so itself, and leaves its screen too. Only in the foreground: a
// change from the background would stop the launcher, and the terminal is another
// program's then.
func (t terminal) restore(was *unix.Termios, killed bool, say func(string)) {
	if was == nil || !t.foreground() {
		return
	}
	_ = unix.IoctlSetTermios(t.in, setMode, was) // a closed terminal needs none
	if killed && t.out >= 0 {
		say(normal)
	}
}

func (t terminal) foreground() bool {
	group, err := unix.IoctlGetInt(t.in, unix.TIOCGPGRP)
	return err == nil && group == unix.Getpgrp()
}
