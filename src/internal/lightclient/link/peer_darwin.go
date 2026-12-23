package link

import (
	"net"

	"golang.org/x/sys/unix"
)

// PeerUID is the account at the other end, as the kernel recorded it.
func PeerUID(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return -1, err
	}
	uid := -1
	var got error
	if err := raw.Control(func(fd uintptr) {
		var cred *unix.Xucred
		if cred, got = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED); got == nil {
			uid = int(cred.Uid)
		}
	}); err != nil {
		return -1, err
	}
	return uid, got
}
