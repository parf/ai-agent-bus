package core

import (
	"errors"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
)

const (
	// Five minutes avoids repeated provider/key/avatar work without keeping
	// changed keys or a formerly unknown login stale for long.
	directoryLookupTTL = 5 * time.Minute
	// One daemon-wide rolling allowance, shared by provider-backed realms and callers.
	// GitHub allows 60 anonymous REST requests/hour per originating IP:
	// https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api
	// The adapter has no token path. A lookup does about three fetches (keys,
	// user, avatar; not all REST), so a conservative 60/3 ceiling is ~20/h.
	// Twelve leaves headroom for other provider use. Cache hits are free.
	directoryLookupWindow = time.Hour
	directoryLookupLimit  = 12
	// Enrolment asks before any credential exists, so anybody who reaches the
	// port can spend it. It may take three quarters of the allowance; the rest
	// stays for signed-in profile work, which may use all of it (B2a).
	directoryAnonymousLimit = 9
)

var ErrDirectoryBusy = errors.New("directory lookup allowance is full")

type directoryBusy struct{ after time.Duration }

func (e *directoryBusy) Error() string             { return ErrDirectoryBusy.Error() }
func (e *directoryBusy) Unwrap() error             { return ErrDirectoryBusy }
func (e *directoryBusy) RetryAfter() time.Duration { return e.after }

type directoryLookupKey struct{ realm, login string }

// directoryFetch is one counted provider fetch and who it was for.
type directoryFetch struct {
	at        time.Time
	anonymous bool
}

type profileLookupResult struct {
	profile ports.DirectoryProfile
	err     error
	expires time.Time
}

func copyDirectoryProfile(p ports.DirectoryProfile) ports.DirectoryProfile {
	p.PhotoPNG = append([]byte(nil), p.PhotoPNG...)
	return p
}

// spendDirectoryFetch counts one uncached provider fetch against the rolling
// allowance, or says how long until one may be made. An anonymous fetch is
// held to its share as well as to the whole. Caller holds b.mu.
func (b *Bus) spendDirectoryFetch(now time.Time, anonymous bool) (time.Duration, bool) {
	first := 0
	for first < len(b.directoryFetches) && !now.Before(b.directoryFetches[first].at.Add(directoryLookupWindow)) {
		first++
	}
	b.directoryFetches = b.directoryFetches[first:]
	var after time.Duration
	if len(b.directoryFetches) >= directoryLookupLimit {
		after = b.directoryFetches[0].at.Add(directoryLookupWindow).Sub(now)
	}
	if anonymous {
		count := 0
		var oldest time.Time
		for _, f := range b.directoryFetches {
			if f.anonymous {
				if count == 0 {
					oldest = f.at
				}
				count++
			}
		}
		if count >= directoryAnonymousLimit {
			after = max(after, oldest.Add(directoryLookupWindow).Sub(now))
		}
	}
	if after > 0 {
		return after, false
	}
	b.directoryFetches = append(b.directoryFetches, directoryFetch{now, anonymous})
	return 0, true
}

// lookupProfile is the signed-in half of the same allowance: a profile read
// for a login change or an explicit refresh. The caller has already passed its
// authority check. Results, errors included, are kept for the same few
// minutes as an enrolment lookup, and an uncached read spends the one
// daemon-wide allowance. The bus lock is never held while the provider fetches.
func (b *Bus) lookupProfile(login string, provider ports.ProfileDirectory) (ports.DirectoryProfile, error) {
	b.mu.Lock()
	now := b.clock()
	for name, result := range b.profileCache {
		if !now.Before(result.expires) {
			delete(b.profileCache, name)
		}
	}
	if result, ok := b.profileCache[login]; ok {
		b.unlock()
		return copyDirectoryProfile(result.profile), result.err
	}
	if after, ok := b.spendDirectoryFetch(now, false); !ok {
		b.unlock()
		return ports.DirectoryProfile{}, &directoryBusy{after: after}
	}
	epoch := b.directoryEpoch
	b.unlock()

	profile, err := provider.Profile(login)
	profile = copyDirectoryProfile(profile)
	b.mu.Lock()
	if epoch == b.directoryEpoch {
		if b.profileCache == nil {
			b.profileCache = make(map[string]profileLookupResult)
		}
		b.profileCache[login] = profileLookupResult{profile, err, b.clock().Add(directoryLookupTTL)}
	}
	b.unlock()
	return copyDirectoryProfile(profile), err
}

type directoryLookupResult struct {
	entry   ports.DirectoryEntry
	err     error
	expires time.Time
}

func copyDirectoryEntry(entry ports.DirectoryEntry) ports.DirectoryEntry {
	entry.Keys = append([]string(nil), entry.Keys...)
	entry.Profile.PhotoPNG = append([]byte(nil), entry.Profile.PhotoPNG...)
	return entry
}

// lookupDirectory holds the bus lock only for cache/budget bookkeeping, never
// while the directory fetches. All results, including no keys and lookup errors,
// expire together. This deliberately delays real newcomers when the allowance
// is filled; that availability trade-off is accepted for 1.0 (B2).
func (b *Bus) lookupDirectory(realm, login string, directory ports.Directory) (ports.DirectoryEntry, error) {
	// Only the quota-backed provider capability opts in. A local file must
	// be read on every challenge so removing a key revokes it immediately.
	if _, quotaBacked := directory.(ports.ProfileDirectory); !quotaBacked {
		return directory.Lookup(login)
	}
	b.mu.Lock()
	now := b.clock()
	key := directoryLookupKey{realm, login}
	for name, result := range b.directoryCache {
		if !now.Before(result.expires) {
			delete(b.directoryCache, name)
		}
	}
	if result, ok := b.directoryCache[key]; ok {
		b.unlock()
		return copyDirectoryEntry(result.entry), result.err
	}
	if after, ok := b.spendDirectoryFetch(now, true); !ok {
		b.unlock()
		return ports.DirectoryEntry{}, &directoryBusy{after: after}
	}
	epoch := b.directoryEpoch
	b.unlock()

	entry, err := directory.Lookup(login)
	entry = copyDirectoryEntry(entry)
	b.mu.Lock()
	if epoch == b.directoryEpoch {
		if b.directoryCache == nil {
			b.directoryCache = make(map[directoryLookupKey]directoryLookupResult)
		}
		b.directoryCache[key] = directoryLookupResult{entry, err, b.clock().Add(directoryLookupTTL)}
	}
	b.unlock()
	return copyDirectoryEntry(entry), err
}
