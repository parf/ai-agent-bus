package runtimeserver

import (
	"net"
	"net/netip"
	"os"
	"testing"
)

func TestNoOwnerIsNotOurs(t *testing.T) {
	if descends(nil, nil, os.Getpid()) {
		t.Error("a listener whose owner cannot be seen is this program's")
	}
}

func TestListensAsksTheKernel(t *testing.T) {
	for _, tc := range []struct{ on, asked string }{{"127.0.0.1:0", "127.0.0.1"}, {"[::1]:0", "::1"}, {"[::]:0", "127.0.0.1"}} {
		l, err := net.Listen("tcp", tc.on)
		if err != nil {
			t.Logf("no %s here: %v", tc.on, err)
			continue
		}
		at := netip.AddrPortFrom(netip.MustParseAddr(tc.asked), uint16(l.Addr().(*net.TCPAddr).Port))
		if ours, err := listens(at, os.Getpid()); err != nil || !ours {
			t.Errorf("%s is this program's: %v, %v", tc.on, ours, err)
		}
		if ours, err := listens(at, os.Getpid()+1<<22); err == nil || ours { // no process has that number
			t.Errorf("%s is somebody else's: %v, %v", tc.on, ours, err)
		}
		l.Close()
		if ours, err := listens(at, os.Getpid()); err != nil || ours {
			t.Errorf("%s is closed: %v, %v", tc.on, ours, err)
		}
	}
}
