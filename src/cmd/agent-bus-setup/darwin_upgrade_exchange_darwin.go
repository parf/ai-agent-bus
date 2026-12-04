package main

import "golang.org/x/sys/unix"

func exchangeDarwinEntries(from int, stage string, to int, home string) error {
	return unix.RenameatxNp(from, stage, to, home, unix.RENAME_SWAP)
}
