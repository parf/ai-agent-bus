package loopback

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// answered asks as Listeners does. Only where such a socket is not allowed, the test
// has nothing to look at.
func answered(t *testing.T, port uint16) []socket {
	t.Helper()
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, unix.NETLINK_SOCK_DIAG)
	if errors.Is(err, unix.EAFNOSUPPORT) || errors.Is(err, unix.EPROTONOSUPPORT) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		t.Skip("NOT TESTED: this system does not let the kernel be asked:", err)
	}
	unix.Close(fd)
	said, err := ask(port)
	if err != nil {
		t.Fatal(err)
	}
	return said
}

// The direct question and the whole lists say the same of every kind of listener.
func TestTheKernelsAnswerIsWhatItsListsSay(t *testing.T) {
	defer func() { tcp = "/proc/net/tcp" }()
	for _, c := range []struct {
		network, address string
	}{{"tcp4", "127.0.0.1:0"}, {"tcp4", "0.0.0.0:0"}, {"tcp6", "[::1]:0"}, {"tcp6", "[::]:0"}, {"tcp", ":0"}} {
		l, err := net.Listen(c.network, c.address)
		if err != nil && c.network == "tcp6" {
			t.Log(err) // a machine without IPv6
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		port := uint16(l.Addr().(*net.TCPAddr).Port)
		to := l.Addr().String()
		if c.address == ":0" {
			to = net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port)))
		}
		conn, err := net.Dial("tcp", to) // it is no listener
		if err != nil && c.network == "tcp6" {
			t.Log(err) // IPv6 without ::1
			l.Close()
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		said := answered(t, port)
		var lists []socket
		for try := 0; try < 10 && len(lists) == 0; try++ { // they can miss one while others change
			if lists, err = list(port); err != nil {
				t.Fatal(err)
			}
		}
		at := netip.MustParseAddrPort(l.Addr().String()).Addr() // another program can have the port at another address
		ours := slices.IndexFunc(said, func(s socket) bool { return s.address == at })
		if ours < 0 || said[ours].UID != os.Geteuid() || !slices.Equal(said, lists) {
			t.Fatalf("%s: %v, the lists %v", c.address, said, lists)
		}
		inode := said[ours].Inode
		tcp = "/nowhere" // without an answer it would be an error
		if all, err := Listeners(netip.AddrPortFrom(at, port)); err != nil || !slices.Contains(all, said[ours].Listener) {
			t.Errorf("%s: %v, %v", c.address, all, err)
		}
		tcp = "/proc/net/tcp"
		conn.Close()
		l.Close()
		if said, err := ask(port); err != nil || slices.ContainsFunc(said, func(s socket) bool { return s.Inode == inode }) {
			t.Errorf("%s, closed: %v, %v", c.address, said, err)
		}
	}
}

func TestTheListsAreReadOnlyWithoutAnAnswer(t *testing.T) {
	defer func() { asked, listed = ask, list }()
	at := netip.MustParseAddrPort("127.0.0.1:80")
	one := func(uid int) []socket { return []socket{{at.Addr(), Listener{UID: uid}}} }
	no := errors.New("no")
	for _, c := range []struct {
		what         string
		said, lists  []socket
		noSay, noSee error
		want         int
	}{
		{"answered", one(1), one(2), nil, nil, 1},
		{"answered that there is none", nil, one(2), nil, nil, 0},
		{"not answered", one(1), one(2), no, nil, 2},
		{"neither", one(1), one(2), no, no, -1},
	} {
		asked = func(uint16) ([]socket, error) { return c.said, c.noSay }
		listed = func(uint16) ([]socket, error) { return c.lists, c.noSee }
		all, err := Listeners(at)
		got := 0
		if err != nil {
			got = -1
		}
		for _, l := range all {
			got += l.UID
		}
		if got != c.want {
			t.Errorf("%s: %v, %v", c.what, all, err)
		}
	}
}

func TestOnlyAWholeAnswerIsTaken(t *testing.T) {
	message := func(kind, flags uint16, seq uint32, data []byte) []byte {
		b := make([]byte, 16, 16+len(data))
		binary.NativeEndian.PutUint32(b, uint32(16+len(data)))
		binary.NativeEndian.PutUint16(b[4:], kind)
		binary.NativeEndian.PutUint16(b[6:], flags)
		binary.NativeEndian.PutUint32(b[8:], seq)
		return append(b, data...)
	}
	row := func(state byte, port uint16) []byte {
		m := make([]byte, 72)
		m[0], m[1] = unix.AF_INET, state
		binary.BigEndian.PutUint16(m[4:], port)
		copy(m[8:], []byte{127, 0, 0, 1})
		binary.NativeEndian.PutUint32(m[64:], 7)
		binary.NativeEndian.PutUint32(m[68:], 77)
		return m
	}
	code := func(n int32) []byte { return binary.NativeEndian.AppendUint32(nil, uint32(n)) }
	const diag, multi = unix.SOCK_DIAG_BY_FAMILY, unix.NLM_F_MULTI
	good, end := message(diag, multi, 1, row(listen, 80)), message(unix.NLMSG_DONE, multi, 1, code(0))
	for _, c := range []struct {
		what string
		b    []byte
		n    int
		done bool
		bad  bool
	}{
		{"whole", slices.Concat(good, good, end), 2, true, false},
		{"more to come", good, 1, false, false},
		{"none", end, 0, true, false},
		{"nothing", nil, 0, false, true},
		{"it ends with an error", slices.Concat(good, message(unix.NLMSG_DONE, multi, 1, code(-2))), 0, false, true},
		{"it ends with no word on errors", message(unix.NLMSG_DONE, multi, 1, nil), 0, false, true},
		{"refused", message(unix.NLMSG_ERROR, 0, 1, make([]byte, 20)), 0, false, true},
		{"changed meanwhile", slices.Concat(good, message(unix.NLMSG_DONE, multi|unix.NLM_F_DUMP_INTR, 1, code(0))), 0, false, true},
		{"to another question", message(diag, multi, 2, row(listen, 80)), 0, false, true},
		{"a connection", message(diag, multi, 1, row(1, 80)), 0, false, true},
		{"another port", message(diag, multi, 1, row(listen, 81)), 0, false, true},
		{"cut short", message(diag, multi, 1, row(listen, 80)[:60]), 0, false, true},
		{"half a message", good[:40], 0, false, true},
	} {
		all, done, err := answer(c.b, 80, 1)
		if len(all) != c.n || done != c.done || (err != nil) != c.bad {
			t.Errorf("%s: %v, %v, %v", c.what, all, done, err)
		}
		for _, s := range all {
			if s != (socket{netip.MustParseAddr("127.0.0.1"), Listener{7, "77"}}) {
				t.Errorf("%s: %v", c.what, s)
			}
		}
	}
}

// Several can listen at one port, and one of IPv6 at an address of IPv4.
func TestEveryListenerAtThePortIsSaid(t *testing.T) {
	open := func(family int, address unix.Sockaddr) int {
		fd, err := unix.Socket(family, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Skip("NOT TESTED:", err)
		}
		t.Cleanup(func() { unix.Close(fd) })
		if family == unix.AF_INET6 {
			err = unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_V6ONLY, 0)
		}
		if err = errors.Join(err, unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEPORT, 1), unix.Bind(fd, address), unix.Listen(fd, 1)); err != nil {
			t.Fatal(err)
		}
		return fd
	}
	free, err := unix.Getsockname(open(unix.AF_INET6, &unix.SockaddrInet6{})) // at every address
	if err != nil {
		t.Fatal(err)
	}
	port, here := free.(*unix.SockaddrInet6).Port, [4]byte{127, 0, 0, 1}
	open(unix.AF_INET, &unix.SockaddrInet4{Port: port, Addr: here})
	open(unix.AF_INET, &unix.SockaddrInet4{Port: port, Addr: here})
	open(unix.AF_INET, &unix.SockaddrInet4{Port: port})
	open(unix.AF_INET6, &unix.SockaddrInet6{Port: port, Addr: netip.MustParseAddr("::ffff:127.0.0.1").As16()})
	order := func(all []socket) []socket {
		slices.SortFunc(all, func(a, b socket) int { return strings.Compare(a.Inode, b.Inode) })
		return all
	}
	said := answered(t, uint16(port))
	var lists []socket
	for try := 0; try < 10 && len(lists) < 5; try++ {
		if lists, err = list(uint16(port)); err != nil {
			t.Fatal(err)
		}
	}
	if len(said) != 5 || !slices.Equal(order(said), order(lists)) {
		t.Errorf("said %v, the lists %v", said, lists)
	}
	if at := taking(said, netip.MustParseAddr("127.0.0.1")); len(at) != 3 {
		t.Errorf("at the address itself: %v", at)
	}
}
