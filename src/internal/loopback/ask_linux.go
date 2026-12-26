package loopback

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

const listen = 10 // TCP_LISTEN

var errAnswer = errors.New("the kernel's answer about listeners is not whole")

// ask asks the kernel for the listeners at a port and for nothing else, so it takes
// no longer with many connections (linux/inet_diag.h; ss does the same). An answer
// that is seen not to be whole and as asked is an error. What changes between two
// parts of a long one may go unseen, as it may in the lists.
func ask(port uint16) (all []socket, err error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, unix.NETLINK_SOCK_DIAG)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 1}); err != nil {
		return nil, err
	}
	b := make([]byte, 32<<10)
	for n, family := range []byte{unix.AF_INET, unix.AF_INET6} {
		seq := uint32(n + 1)
		if err := unix.Sendto(fd, question(family, port, seq), 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
			return nil, err
		}
		for done := false; !done; {
			n, _, flags, from, err := unix.Recvmsg(fd, b, nil, 0)
			if err == unix.EINTR {
				continue
			} else if err != nil {
				return nil, err
			}
			if k, ok := from.(*unix.SockaddrNetlink); !ok || k.Pid != 0 || flags&unix.MSG_TRUNC != 0 {
				return nil, errAnswer
			}
			var some []socket
			if some, done, err = answer(b[:n], port, seq); err != nil {
				return nil, err
			}
			all = append(all, some...)
		}
	}
	return all, nil
}

// question is a nlmsghdr and an inet_diag_req_v2.
func question(family byte, port uint16, seq uint32) []byte {
	q := make([]byte, 16+56)
	binary.NativeEndian.PutUint32(q, uint32(len(q)))
	binary.NativeEndian.PutUint16(q[4:], unix.SOCK_DIAG_BY_FAMILY)
	binary.NativeEndian.PutUint16(q[6:], unix.NLM_F_REQUEST|unix.NLM_F_DUMP)
	binary.NativeEndian.PutUint32(q[8:], seq)
	q[16], q[17] = family, unix.IPPROTO_TCP
	binary.NativeEndian.PutUint32(q[20:], 1<<listen)
	binary.BigEndian.PutUint16(q[24:], port)
	return q
}

// answer reads one part of the answer, an inet_diag_msg for each listener. The last
// part says that it is, and whether anything went wrong.
func answer(b []byte, port uint16, seq uint32) (all []socket, done bool, err error) {
	parts, err := syscall.ParseNetlinkMessage(b)
	if err != nil || len(parts) == 0 {
		return nil, false, errAnswer
	}
	for _, p := range parts {
		m := p.Data
		if p.Header.Seq != seq || p.Header.Flags&unix.NLM_F_DUMP_INTR != 0 {
			return nil, false, errAnswer
		}
		if p.Header.Type == unix.NLMSG_DONE && len(m) >= 4 && binary.NativeEndian.Uint32(m) == 0 {
			return all, true, nil
		}
		if p.Header.Type != unix.SOCK_DIAG_BY_FAMILY || len(m) < 72 || m[1] != listen || binary.BigEndian.Uint16(m[4:]) != port {
			return nil, false, errAnswer
		}
		var address netip.Addr
		switch m[0] {
		case unix.AF_INET:
			address = netip.AddrFrom4([4]byte(m[8:]))
		case unix.AF_INET6:
			address = netip.AddrFrom16([16]byte(m[8:]))
		}
		all = append(all, socket{address, Listener{int(binary.NativeEndian.Uint32(m[64:])), strconv.FormatUint(uint64(binary.NativeEndian.Uint32(m[68:])), 10)}})
	}
	return all, false, nil
}
