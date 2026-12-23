package backend

import "golang.org/x/sys/unix"

// harden keeps the tokens of every session out of a core dump. The size limit
// alone does not stop a dump that is piped to a handler; not being dumpable does.
func harden() error {
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil {
		return err
	}
	return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0)
}
