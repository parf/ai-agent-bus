package main

import "golang.org/x/sys/unix"

func exchangeDarwinUpgradeHome(stage, home string) error {
	return unix.RenamexNp(stage, home, unix.RENAME_SWAP)
}
