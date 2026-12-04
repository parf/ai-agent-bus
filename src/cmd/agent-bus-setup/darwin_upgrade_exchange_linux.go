package main

import "golang.org/x/sys/unix"

// Linux fixtures exercise the same atomic directory exchange as the Mac.
func exchangeDarwinUpgradeHome(stage, home string) error {
	return unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, home, unix.RENAME_EXCHANGE)
}
