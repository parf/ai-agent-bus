package loopback

import (
	"context"
	"errors"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// owners asks lsof, as macOS has no such list to read. It shows an account only its
// own programs, so another's listener looks like none at all, which is refused too.
// The address is asked for exactly: a listener there comes before a wildcard's.
func owners(ctx context.Context, at netip.AddrPort) (uids []int, err error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	listing, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-iTCP@"+at.String(), "-sTCP:LISTEN", "-Fu").Output()
	var ended *exec.ExitError
	if errors.As(err, &ended) && ended.ExitCode() == 1 && len(listing) == 0 {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return listed(string(listing))
}

// listed reads lsof's fields: a line for each, u the account.
func listed(listing string) (uids []int, err error) {
	for line := range strings.Lines(listing) {
		if text, ok := strings.CutPrefix(strings.TrimSpace(line), "u"); ok {
			uid, err := strconv.Atoi(text)
			if err != nil {
				return nil, err
			}
			uids = append(uids, uid)
		}
	}
	return uids, nil
}
