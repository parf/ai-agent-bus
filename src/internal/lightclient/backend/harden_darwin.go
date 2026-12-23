package backend

import "golang.org/x/sys/unix"

// harden keeps the tokens of every session out of a core dump.
func harden() error { return unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}) }
