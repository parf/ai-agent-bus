package main

import "golang.org/x/sys/unix"

// Linux fixtures exercise the same atomic directory exchange as the Mac.
func exchangeDarwinEntries(from int, stage string, to int, home string) error {
	return unix.Renameat2(from, stage, to, home, unix.RENAME_EXCHANGE)
}
