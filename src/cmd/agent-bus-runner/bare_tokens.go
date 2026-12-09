package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// bareTokenFiles moves each token kept under its own-realm spelling to the
// bare file once the daemon names its record bare, as it does after the store
// migration (agent-busd bare-names); the runner then names that agent bare.
// It moves a token only when the token itself is the bare record and that
// record is its person's, as a kept token must be. A file the daemon answered
// for and that stays is not asked about again until the next start; one it
// could not answer for, within a few seconds, is asked at the next reload.
// The caller holds reloadMu, never r.mu.
// askTimeout bounds each question, so a slow daemon holds a reload only briefly.
const askTimeout = 5 * time.Second

func (r *runner) bareTokenFiles(ctx context.Context) {
	if !r.pairs || r.realm == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	dir := filepath.Join(r.host, "tokens")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	if r.settled == nil {
		r.settled = map[string]bool{}
	}
	suffix := "@" + strings.ToLower(r.realm)
	for _, e := range entries {
		name, err := url.PathUnescape(e.Name())
		if err != nil || !e.Type().IsRegular() || !strings.HasSuffix(name, suffix) {
			continue
		}
		b := r.bare(name)
		old, bare := filepath.Join(dir, e.Name()), filepath.Join(dir, url.PathEscape(b))
		if b == name || fileExists(bare) || r.settled[e.Name()] {
			continue
		}
		token, err := os.ReadFile(old)
		if err != nil {
			continue
		}
		as := r.bus.as(strings.TrimSpace(string(token)))
		ask, cancel := context.WithTimeout(ctx, askTimeout)
		who, err := as.whoamiIn(ask)
		var rec protocol.Record
		if err == nil {
			rec, err = as.lookupRecord(ask, name)
		}
		cancel()
		if err != nil && !errors.Is(err, errNoSuchName) {
			if ctx.Err() == nil {
				fmt.Fprintf(r.say, "%s: whether %s is bare now: %v; asked again at the next reload\n", r.name, name, err)
			}
			continue
		}
		// The token must be the bare record, and that record its person's.
		if err != nil || who != b || rec.Name != b || rec.Owner != r.person {
			r.settled[e.Name()] = true
			continue
		}
		// A link never replaces a bare file kept meanwhile; the old name goes after.
		if err := os.Link(old, bare); err != nil {
			fmt.Fprintf(r.say, "%s: %s is %s now; its token stays at %s: %v\n", r.name, name, b, old, err)
			continue
		}
		if err := os.Remove(old); err != nil {
			fmt.Fprintf(r.say, "%s: %s's token is at %s; %s is ignored and may be removed: %v\n", r.name, b, bare, old, err)
			continue
		}
		fmt.Fprintf(r.say, "%s: %s is %s now; its token moved to %s\n", r.name, name, b, bare)
	}
}
