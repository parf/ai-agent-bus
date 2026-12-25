// Package loopback asks a program of this account on this machine, such as a
// session's launcher. The requests carry a credential, and a port says nothing of
// who listens on it: its program may have been killed, and another account may have
// taken the port since.
package loopback

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"time"
)

// account is this one, as the kernel numbers it.
var account = os.Geteuid // a test is another

var whose = owners // a test has others

var errForeign = errors.New("the program at that address is not certain to be this account's; nothing was sent")

// Client makes a connection for each request, by no proxy and through no redirect.
// Nothing is sent before the kernel has said that the listener is this account's.
// It has no limit of time but the request's.
func Client() *http.Client {
	return &http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true, DialContext: dial},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Certain says whether the listener at address is surely this account's, as Client
// does before it sends. It is for a program that connects by itself: the port can
// still change hands before that.
func Certain(ctx context.Context, address string) error {
	conn, err := dial(ctx, "tcp", address)
	if err == nil {
		conn.Close()
	}
	return err
}

// dial connects first and asks then. The other way round the port could change
// hands in between.
func dial(ctx context.Context, network, address string) (net.Conn, error) {
	at, err := netip.ParseAddrPort(address)
	if err != nil || !at.Addr().Unmap().IsLoopback() {
		return nil, errors.New("the address is not one of this machine alone")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	if !ours(ctx, netip.AddrPortFrom(at.Addr().Unmap(), at.Port())) {
		conn.Close()
		return nil, errForeign
	}
	return conn, nil
}

// ours says whether whoever listens at that address is of this account, and no
// other one could have the connection. The kernel's list can miss an entry while
// others change, so an empty one is read again.
func ours(ctx context.Context, at netip.AddrPort) bool {
	for try := range 3 {
		if try > 0 {
			select {
			case <-time.After(20 * time.Millisecond):
			case <-ctx.Done():
				return false
			}
		}
		owners, err := whose(ctx, at)
		if err != nil {
			return false
		}
		for _, uid := range owners {
			if uid != account() {
				return false
			}
		}
		if len(owners) > 0 {
			return true
		}
	}
	return false
}
