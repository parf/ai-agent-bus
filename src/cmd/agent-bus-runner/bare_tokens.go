package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// bareTokenFiles moves each token kept under its own-realm spelling to the
// bare file once the daemon names its record bare, as it does after the store
// migration (agent-busd bare-names); the runner then names that agent bare.
// It asks with the token itself, so the record is always its own to see. A
// record still held under its realm keeps its file, and one the daemon could
// not answer for is asked again at the next reload. It holds no lock.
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
	suffix := "@" + strings.ToLower(r.realm)
	for _, e := range entries {
		name, err := url.PathUnescape(e.Name())
		if err != nil || !e.Type().IsRegular() || !strings.HasSuffix(name, suffix) {
			continue
		}
		b := r.bare(name)
		old, bare := filepath.Join(dir, e.Name()), filepath.Join(dir, url.PathEscape(b))
		if b == name || fileExists(bare) {
			continue
		}
		token, err := os.ReadFile(old)
		if err != nil {
			continue
		}
		rec, err := r.bus.as(strings.TrimSpace(string(token))).lookupRecord(ctx, name)
		if err != nil {
			if !errors.Is(err, errNoSuchName) && ctx.Err() == nil {
				fmt.Fprintf(r.say, "%s: whether %s is bare now: %v; asked again at the next reload\n", r.name, name, err)
			}
			continue
		}
		if rec.Name != b {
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
